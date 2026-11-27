package media

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// Meta is what Drive Atlas reads from a photo without decoding it.
type Meta struct {
	Taken       time.Time
	Make, Model string
	Orientation int // EXIF orientation 1..8 (0 = unknown)
	Width       int
	Height      int
	previews    []span // embedded JPEG previews (offset, length)
}

// Camera returns "Make Model" without the duplicated maker prefix.
func (m Meta) Camera() string {
	mk := strings.TrimSpace(m.Make)
	md := strings.TrimSpace(m.Model)
	if mk != "" && strings.HasPrefix(strings.ToLower(md), strings.ToLower(strings.Fields(mk)[0])) {
		return md
	}
	return strings.TrimSpace(mk + " " + md)
}

type span struct {
	off, n int64
	w, h   int
}

// ReadMeta reads EXIF data and the location of embedded previews from a
// JPEG or TIFF-based RAW file.
func ReadMeta(path string) (Meta, error) {
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Meta{}, err
	}
	return readMeta(f, st.Size())
}

func readMeta(r io.ReaderAt, size int64) (Meta, error) {
	var head [12]byte
	if _, err := r.ReadAt(head[:], 0); err != nil {
		return Meta{}, err
	}
	switch {
	case head[0] == 0xFF && head[1] == 0xD8:
		return readJPEGMeta(r, size)
	case string(head[:4]) == "II*\x00" || string(head[:4]) == "MM\x00*" ||
		string(head[:4]) == "IIRO" || string(head[:4]) == "IIU\x00": // ORF / RW2 variants
		var m Meta
		err := parseTIFF(r, 0, size, &m)
		return m, err
	}
	return Meta{}, errors.New("no EXIF container")
}

// readJPEGMeta finds the APP1 "Exif" segment of a JPEG.
func readJPEGMeta(r io.ReaderAt, size int64) (Meta, error) {
	var m Meta
	off := int64(2)
	var hdr [4]byte
	for i := 0; i < 64 && off+4 <= size; i++ {
		if _, err := r.ReadAt(hdr[:], off); err != nil {
			return m, err
		}
		if hdr[0] != 0xFF {
			return m, errors.New("bad JPEG marker")
		}
		marker := hdr[1]
		if marker == 0xDA || marker == 0xD9 { // start of scan / end
			break
		}
		segLen := int64(binary.BigEndian.Uint16(hdr[2:]))
		if marker == 0xE1 && segLen > 8 {
			var id [6]byte
			if _, err := r.ReadAt(id[:], off+4); err == nil && string(id[:]) == "Exif\x00\x00" {
				base := off + 10
				_ = parseTIFF(r, base, size, &m)
			}
		}
		if (marker == 0xC0 || marker == 0xC1 || marker == 0xC2) && segLen >= 7 {
			var sof [5]byte
			if _, err := r.ReadAt(sof[:], off+4); err == nil {
				m.Height = int(binary.BigEndian.Uint16(sof[1:3]))
				m.Width = int(binary.BigEndian.Uint16(sof[3:5]))
			}
		}
		off += 2 + segLen
	}
	return m, nil
}

type tiffReader struct {
	r    io.ReaderAt
	base int64
	size int64
	bo   binary.ByteOrder
}

func (t *tiffReader) u16(off int64) (uint16, error) {
	var b [2]byte
	if _, err := t.r.ReadAt(b[:], t.base+off); err != nil {
		return 0, err
	}
	return t.bo.Uint16(b[:]), nil
}

func (t *tiffReader) u32(off int64) (uint32, error) {
	var b [4]byte
	if _, err := t.r.ReadAt(b[:], t.base+off); err != nil {
		return 0, err
	}
	return t.bo.Uint32(b[:]), nil
}

type ifdEntry struct {
	tag, typ uint16
	count    uint32
	valOff   int64 // offset of the 4-byte value field (relative to base)
}

func (t *tiffReader) value(e ifdEntry) int64 {
	// Values that fit in 4 bytes are stored inline.
	switch e.typ {
	case 3: // SHORT
		if e.count <= 2 {
			v, _ := t.u16(e.valOff)
			return int64(v)
		}
	case 4, 13: // LONG, IFD
		if e.count <= 1 {
			v, _ := t.u32(e.valOff)
			return int64(v)
		}
	}
	v, _ := t.u32(e.valOff)
	return int64(v)
}

func (t *tiffReader) longs(e ifdEntry) []int64 {
	if e.count == 0 || e.count > 64 {
		return nil
	}
	var out []int64
	if (e.typ == 4 || e.typ == 13) && e.count == 1 {
		return []int64{t.value(e)}
	}
	if e.typ == 3 && e.count <= 2 {
		for i := uint32(0); i < e.count; i++ {
			v, _ := t.u16(e.valOff + int64(i)*2)
			out = append(out, int64(v))
		}
		return out
	}
	ptr, err := t.u32(e.valOff)
	if err != nil {
		return nil
	}
	for i := uint32(0); i < e.count; i++ {
		if e.typ == 3 {
			v, err := t.u16(int64(ptr) + int64(i)*2)
			if err != nil {
				break
			}
			out = append(out, int64(v))
		} else {
			v, err := t.u32(int64(ptr) + int64(i)*4)
			if err != nil {
				break
			}
			out = append(out, int64(v))
		}
	}
	return out
}

func (t *tiffReader) ascii(e ifdEntry) string {
	if e.typ != 2 || e.count == 0 || e.count > 256 {
		return ""
	}
	buf := make([]byte, e.count)
	off := e.valOff
	if e.count > 4 {
		p, err := t.u32(e.valOff)
		if err != nil {
			return ""
		}
		off = int64(p)
	}
	if _, err := t.r.ReadAt(buf, t.base+off); err != nil {
		return ""
	}
	return strings.TrimRight(string(buf), "\x00 ")
}

func parseTIFF(r io.ReaderAt, base, size int64, m *Meta) error {
	var hdr [8]byte
	if _, err := r.ReadAt(hdr[:], base); err != nil {
		return err
	}
	t := &tiffReader{r: r, base: base, size: size}
	switch string(hdr[:2]) {
	case "II":
		t.bo = binary.LittleEndian
	case "MM":
		t.bo = binary.BigEndian
	default:
		return errors.New("not TIFF")
	}
	first := int64(t.bo.Uint32(hdr[4:]))
	visited := map[int64]bool{}
	var walk func(off int64, depth int, isMain bool)
	walk = func(off int64, depth int, isMain bool) {
		for hops := 0; off > 0 && off < size && hops < 8 && depth < 4; hops++ {
			if visited[off] {
				return
			}
			visited[off] = true
			n, err := t.u16(off)
			if err != nil || n == 0 || n > 1000 {
				return
			}
			var (
				jpegOff, jpegLen   int64
				compression        int64
				strips, stripCount []int64
				w, h               int
				subs               []int64
			)
			for i := int64(0); i < int64(n); i++ {
				eo := off + 2 + i*12
				tag, err1 := t.u16(eo)
				typ, err2 := t.u16(eo + 2)
				cnt, err3 := t.u32(eo + 4)
				if err1 != nil || err2 != nil || err3 != nil {
					return
				}
				e := ifdEntry{tag: tag, typ: typ, count: cnt, valOff: eo + 8}
				switch tag {
				case 0x010F:
					if m.Make == "" {
						m.Make = t.ascii(e)
					}
				case 0x0110:
					if m.Model == "" {
						m.Model = t.ascii(e)
					}
				case 0x0112:
					if m.Orientation == 0 && isMain {
						m.Orientation = int(t.value(e))
					}
				case 0x0132:
					if m.Taken.IsZero() {
						m.Taken = parseExifTime(t.ascii(e))
					}
				case 0x9003: // DateTimeOriginal (in EXIF IFD)
					if tm := parseExifTime(t.ascii(e)); !tm.IsZero() {
						m.Taken = tm
					}
				case 0x8769: // EXIF IFD
					subs = append(subs, t.value(e))
				case 0x014A: // SubIFDs
					subs = append(subs, t.longs(e)...)
				case 0x0201:
					jpegOff = t.value(e)
				case 0x0202:
					jpegLen = t.value(e)
				case 0x0103:
					compression = t.value(e)
				case 0x0111:
					strips = t.longs(e)
				case 0x0117:
					stripCount = t.longs(e)
				case 0x0100:
					w = int(t.value(e))
				case 0x0101:
					h = int(t.value(e))
				}
			}
			if jpegOff > 0 && jpegLen > 0 && base+jpegOff+jpegLen <= size {
				m.previews = append(m.previews, span{off: base + jpegOff, n: jpegLen, w: w, h: h})
			}
			if (compression == 6 || compression == 7) && len(strips) == 1 && len(stripCount) == 1 &&
				base+strips[0]+stripCount[0] <= size {
				m.previews = append(m.previews, span{off: base + strips[0], n: stripCount[0], w: w, h: h})
			}
			if isMain && m.Width == 0 && w > 0 {
				m.Width, m.Height = w, h
			}
			for _, s := range subs {
				walk(s, depth+1, false)
			}
			next, err := t.u32(off + 2 + int64(n)*12)
			if err != nil {
				return
			}
			off = int64(next)
			isMain = false
		}
	}
	walk(first, 0, true)
	return nil
}

func parseExifTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if len(s) < 19 {
		return time.Time{}
	}
	t, err := time.ParseInLocation("2006:01:02 15:04:05", s[:19], time.Local)
	if err != nil || t.Year() < 1900 {
		return time.Time{}
	}
	return t
}
