// Package lrcat reads Adobe Lightroom Classic catalogs (.lrcat files) to
// learn which folders Lightroom manages, so Drive Atlas can warn before a
// change would make Lightroom lose track of photos. A catalog is an SQLite
// database; this package has a small read-only SQLite reader of its own
// (tables only, including the -wal file of recent changes) and never
// writes to the catalog.
package lrcat

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"strings"
)

// db is an SQLite database opened read-only, with WAL pages applied.
type db struct {
	data     []byte
	pageSize int
	usable   int
	wal      map[uint32][]byte // page number -> newest committed copy from the -wal file
}

func openDB(path string) (*db, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 100 || string(data[:16]) != "SQLite format 3\x00" {
		return nil, errors.New("not an SQLite database")
	}
	ps := int(binary.BigEndian.Uint16(data[16:]))
	if ps == 1 {
		ps = 65536
	}
	if ps < 512 || ps&(ps-1) != 0 {
		return nil, errors.New("bad page size")
	}
	if enc := binary.BigEndian.Uint32(data[56:]); enc > 1 {
		return nil, errors.New("only UTF-8 databases are supported")
	}
	d := &db{data: data, pageSize: ps, usable: ps - int(data[20])}
	if w, err := os.ReadFile(path + "-wal"); err == nil {
		d.wal = readWAL(w, ps)
	}
	return d, nil
}

// readWAL returns the newest committed copy of each page in a WAL file.
func readWAL(w []byte, pageSize int) map[uint32][]byte {
	if len(w) < 32 {
		return nil
	}
	magic := binary.BigEndian.Uint32(w)
	if magic != 0x377f0682 && magic != 0x377f0683 {
		return nil
	}
	if int(binary.BigEndian.Uint32(w[8:])) != pageSize {
		return nil
	}
	salt1, salt2 := binary.BigEndian.Uint32(w[16:]), binary.BigEndian.Uint32(w[20:])
	committed := map[uint32][]byte{}
	pending := map[uint32][]byte{}
	for off := 32; off+24+pageSize <= len(w); off += 24 + pageSize {
		h := w[off : off+24]
		if binary.BigEndian.Uint32(h[8:]) != salt1 || binary.BigEndian.Uint32(h[12:]) != salt2 {
			break // frames from an older WAL generation
		}
		pg := binary.BigEndian.Uint32(h)
		pending[pg] = w[off+24 : off+24+pageSize]
		if binary.BigEndian.Uint32(h[4:]) != 0 { // commit frame
			for k, v := range pending {
				committed[k] = v
			}
			pending = map[uint32][]byte{}
		}
	}
	return committed
}

func (d *db) page(n uint32) ([]byte, error) {
	if p, ok := d.wal[n]; ok {
		return p, nil
	}
	off := int(n-1) * d.pageSize
	if n == 0 || off+d.pageSize > len(d.data) {
		return nil, fmt.Errorf("page %d out of range", n)
	}
	return d.data[off : off+d.pageSize], nil
}

func varint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < 9 && i < len(b); i++ {
		if i == 8 {
			return v<<8 | uint64(b[i]), 9
		}
		v = v<<7 | uint64(b[i]&0x7f)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return v, len(b)
}

// row is one table row: rowid and column values (nil, int64, float64, string, []byte).
type row struct {
	id   int64
	cols []any
}

// scan walks a table b-tree and calls fn for every row.
func (d *db) scan(root uint32, fn func(row) error) error {
	seen := map[uint32]bool{}
	var walk func(n uint32) error
	walk = func(n uint32) error {
		if seen[n] {
			return errors.New("loop in the database")
		}
		seen[n] = true
		p, err := d.page(n)
		if err != nil {
			return err
		}
		h := 0
		if n == 1 {
			h = 100
		}
		typ := p[h]
		cells := int(binary.BigEndian.Uint16(p[h+3:]))
		switch typ {
		case 0x05: // interior table page
			ptrs := h + 12
			for i := 0; i < cells; i++ {
				c := int(binary.BigEndian.Uint16(p[ptrs+2*i:]))
				if err := walk(binary.BigEndian.Uint32(p[c:])); err != nil {
					return err
				}
			}
			return walk(binary.BigEndian.Uint32(p[h+8:]))
		case 0x0d: // leaf table page
			ptrs := h + 8
			for i := 0; i < cells; i++ {
				c := int(binary.BigEndian.Uint16(p[ptrs+2*i:]))
				size, k := varint(p[c:])
				id, k2 := varint(p[c+k:])
				payload, err := d.payload(p, c+k+k2, int(size))
				if err != nil {
					return err
				}
				cols, err := record(payload)
				if err != nil {
					return err
				}
				if err := fn(row{id: int64(id), cols: cols}); err != nil {
					return err
				}
			}
			return nil
		}
		return fmt.Errorf("unexpected page type %d", typ)
	}
	return walk(root)
}

// payload assembles a cell's payload, following overflow pages.
func (d *db) payload(p []byte, at, size int) ([]byte, error) {
	u := d.usable
	x := u - 35
	local := size
	if size > x {
		m := (u-12)*32/255 - 23
		k := m + (size-m)%(u-4)
		if k <= x {
			local = k
		} else {
			local = m
		}
	}
	if at+local > len(p) {
		return nil, errors.New("cell out of page")
	}
	out := make([]byte, 0, size)
	out = append(out, p[at:at+local]...)
	if local == size {
		return out, nil
	}
	next := binary.BigEndian.Uint32(p[at+local:])
	for len(out) < size && next != 0 {
		op, err := d.page(next)
		if err != nil {
			return nil, err
		}
		next = binary.BigEndian.Uint32(op)
		take := size - len(out)
		if take > u-4 {
			take = u - 4
		}
		out = append(out, op[4:4+take]...)
	}
	if len(out) != size {
		return nil, errors.New("short overflow chain")
	}
	return out, nil
}

// record decodes an SQLite record into column values.
func record(b []byte) ([]any, error) {
	hs, n := varint(b)
	if int(hs) > len(b) {
		return nil, errors.New("bad record")
	}
	var types []uint64
	for i := n; i < int(hs); {
		t, k := varint(b[i:])
		types = append(types, t)
		i += k
	}
	pos := int(hs)
	cols := make([]any, len(types))
	for i, t := range types {
		var sz int
		switch {
		case t == 0, t == 8, t == 9:
			sz = 0
		case t >= 1 && t <= 4:
			sz = int(t)
		case t == 5:
			sz = 6
		case t == 6, t == 7:
			sz = 8
		case t >= 12:
			sz = int(t-12) / 2
		default:
			return nil, errors.New("bad serial type")
		}
		if pos+sz > len(b) {
			return nil, errors.New("record overruns")
		}
		v := b[pos : pos+sz]
		switch {
		case t == 0:
			cols[i] = nil
		case t == 8:
			cols[i] = int64(0)
		case t == 9:
			cols[i] = int64(1)
		case t >= 1 && t <= 6:
			var x int64
			for _, c := range v {
				x = x<<8 | int64(c)
			}
			shift := 64 - 8*uint(sz)
			cols[i] = x << shift >> shift // sign-extend
		case t == 7:
			cols[i] = math.Float64frombits(binary.BigEndian.Uint64(v))
		case t%2 == 0:
			cols[i] = append([]byte(nil), v...)
		default:
			cols[i] = string(v)
		}
		pos += sz
	}
	return cols, nil
}

// table describes a table: root page and column names in order.
type table struct {
	root  uint32
	cols  []string
	rowid int // index of an INTEGER PRIMARY KEY column (stored as NULL; it is the rowid), or -1
}

var reCreate = regexp.MustCompile(`(?is)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?[^(]*\((.*)\)\s*(WITHOUT\s+ROWID)?\s*$`)

func (d *db) table(name string) (table, error) {
	var t table
	found := false
	err := d.scan(1, func(r row) error {
		if len(r.cols) < 5 {
			return nil
		}
		typ, _ := r.cols[0].(string)
		n, _ := r.cols[1].(string)
		if typ != "table" || !strings.EqualFold(n, name) {
			return nil
		}
		root, _ := r.cols[3].(int64)
		sql, _ := r.cols[4].(string)
		m := reCreate.FindStringSubmatch(sql)
		if m == nil || m[2] != "" {
			return fmt.Errorf("can't read table %s", name)
		}
		t = table{root: uint32(root), rowid: -1}
		for _, def := range splitTop(m[1]) {
			fields := strings.Fields(def)
			if len(fields) == 0 {
				continue
			}
			up := strings.ToUpper(fields[0])
			if up == "PRIMARY" || up == "UNIQUE" || up == "CHECK" || up == "FOREIGN" || up == "CONSTRAINT" {
				continue
			}
			col := strings.Trim(fields[0], "\"`[]")
			t.cols = append(t.cols, col)
			u := strings.ToUpper(def)
			if strings.Contains(u, "INTEGER") && strings.Contains(u, "PRIMARY KEY") {
				t.rowid = len(t.cols) - 1
			}
		}
		found = true
		return errStop
	})
	if err != nil && err != errStop {
		return t, err
	}
	if !found {
		return t, fmt.Errorf("no table %s (is this a Lightroom catalog?)", name)
	}
	return t, nil
}

var errStop = errors.New("stop")

// splitTop splits column definitions at commas outside parentheses.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// rows reads a table as maps of column name to value.
func (d *db) rows(name string) ([]map[string]any, error) {
	t, err := d.table(name)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	err = d.scan(t.root, func(r row) error {
		m := map[string]any{}
		for i, c := range t.cols {
			if i == t.rowid {
				m[c] = r.id
				continue
			}
			if i < len(r.cols) {
				m[c] = r.cols[i]
			}
		}
		out = append(out, m)
		return nil
	})
	return out, err
}
