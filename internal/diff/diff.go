// Package diff shows what changed between two versions of a file: lines of
// text (also inside Word, OpenDocument, PowerPoint, PDF, HTML and RTF files),
// cells of spreadsheets (xlsx, ods, csv) and pixels of pictures, each with a
// one-line summary.
package diff

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// Line is one line of a text diff.
type Line struct {
	Op   byte   `json:"op"` // ' ' same, '-' only in A, '+' only in B, '~' skipped context
	Text string `json:"text"`
	A    int    `json:"a,omitempty"` // line number in A (1-based, 0 = none)
	B    int    `json:"b,omitempty"`
}

// Cell is a changed spreadsheet cell.
type Cell struct {
	Sheet string `json:"sheet"`
	Ref   string `json:"ref"` // e.g. "B7"
	Old   string `json:"old"`
	New   string `json:"new"`
}

// Result describes the differences between two files.
type Result struct {
	Kind    string  `json:"kind"` // "text", "sheet", "image", "binary"
	Same    bool    `json:"same"`
	Summary string  `json:"summary"`
	Lines   []Line  `json:"lines,omitempty"`
	Cells   []Cell  `json:"cells,omitempty"`
	Changed float64 `json:"changed,omitempty"` // share of pixels that differ (images)
	Image   []byte  `json:"image,omitempty"`   // PNG: changed pixels in red over B
	SizeA   int64   `json:"sizeA"`
	SizeB   int64   `json:"sizeB"`
	Added   int     `json:"added,omitempty"`
	Removed int     `json:"removed,omitempty"`
}

// MaxText limits how much text is compared (characters per file).
const MaxText = 8 << 20

// Files compares two files.
func Files(a, b string) (Result, error) {
	sa, err := os.Stat(a)
	if err != nil {
		return Result{}, err
	}
	sb, err := os.Stat(b)
	if err != nil {
		return Result{}, err
	}
	if sa.IsDir() || sb.IsDir() {
		return Result{}, errors.New("folders can't be compared here; use `drive-atlas folders`")
	}
	r := Result{SizeA: sa.Size(), SizeB: sb.Size()}
	if sa.Size() == sb.Size() {
		ha, err1 := hashFile(a)
		hb, err2 := hashFile(b)
		if err1 == nil && err2 == nil && ha == hb {
			r.Same, r.Kind, r.Summary = true, kindOf(a), "Identical files"
			return r, nil
		}
	}
	ea, eb := ext(a), ext(b)
	switch {
	case isSheet(ea) && isSheet(eb):
		return sheets(a, b, r)
	case media.IsPhoto(ea) && media.IsPhoto(eb):
		return images(a, b, r)
	}
	ta, okA := Text(a)
	tb, okB := Text(b)
	if okA && okB {
		return texts(ta, tb, r), nil
	}
	r.Kind = "binary"
	r.Summary = fmt.Sprintf("Different content (%s → %s); this file type can't be shown line by line", size(r.SizeA), size(r.SizeB))
	return r, nil
}

func kindOf(p string) string {
	e := ext(p)
	switch {
	case isSheet(e):
		return "sheet"
	case media.IsPhoto(e):
		return "image"
	}
	if _, ok := textExtractors[e]; ok || plainText(e) {
		return "text"
	}
	return "binary"
}

func ext(p string) string { return strings.ToLower(strings.TrimPrefix(filepath.Ext(p), ".")) }

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// ---------- text ----------

func texts(a, b string, r Result) Result {
	r.Kind = "text"
	la, lb := splitLines(a), splitLines(b)
	ops := Lines(la, lb)
	for _, l := range ops {
		switch l.Op {
		case '+':
			r.Added++
		case '-':
			r.Removed++
		}
	}
	r.Lines = Context(ops, 3)
	switch {
	case r.Added == 0 && r.Removed == 0:
		r.Same = true
		r.Summary = "Same text (only formatting or hidden data differ)"
	default:
		r.Summary = fmt.Sprintf("%d lines added, %d removed (%d → %d lines)", r.Added, r.Removed, len(la), len(lb))
		if r.Removed == 0 {
			r.Summary = fmt.Sprintf("%d lines added (%d → %d lines)", r.Added, len(la), len(lb))
		} else if r.Added == 0 {
			r.Summary = fmt.Sprintf("%d lines removed (%d → %d lines)", r.Removed, len(la), len(lb))
		}
	}
	return r
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// Lines diffs two lists of lines (Myers' algorithm). Very different inputs
// fall back to "all removed, all added" to keep time and memory bounded.
func Lines(a, b []string) []Line {
	// Common prefix and suffix first: cheap and very common.
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var out []Line
	for i := 0; i < pre; i++ {
		out = append(out, Line{Op: ' ', Text: a[i], A: i + 1, B: i + 1})
	}
	out = append(out, myers(a[pre:len(a)-suf], b[pre:len(b)-suf], pre, pre)...)
	for i := 0; i < suf; i++ {
		ia, ib := len(a)-suf+i, len(b)-suf+i
		out = append(out, Line{Op: ' ', Text: a[ia], A: ia + 1, B: ib + 1})
	}
	return out
}

// maxEdits bounds the work (and memory, about maxEdits² numbers) of a diff.
const maxEdits = 2000

// frontier is the furthest x reached on each diagonal k in -d..d.
type frontier struct {
	d int
	v []int // v[k+d+1] for k in -d-1..d+1
}

func (f frontier) at(k int) int { return f.v[k+f.d+1] }

func myers(a, b []string, offA, offB int) []Line {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	max := n + m
	v := make([]int, 2*max+3)
	at := func(k int) int { return v[k+max+1] }
	var trace []frontier
	found := false
	for d := 0; d <= max && d <= maxEdits && !found; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && at(k-1) < at(k+1)) {
				x = at(k + 1)
			} else {
				x = at(k-1) + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[k+max+1] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
		lo, hi := -d-1+max+1, d+1+max+1
		trace = append(trace, frontier{d: d, v: append([]int(nil), v[lo:hi+1]...)})
	}
	if found {
		return backtrack(trace, a, b, offA, offB)
	}
	// Too different: everything removed, then everything added.
	var out []Line
	for i, s := range a {
		out = append(out, Line{Op: '-', Text: s, A: offA + i + 1})
	}
	for i, s := range b {
		out = append(out, Line{Op: '+', Text: s, B: offB + i + 1})
	}
	return out
}

func backtrack(trace []frontier, a, b []string, offA, offB int) []Line {
	x, y := len(a), len(b)
	var rev []Line
	for d := len(trace) - 1; d > 0; d-- {
		prev := trace[d-1]
		k := x - y
		var pk int
		if k == -d || (k != d && prev.at(k-1) < prev.at(k+1)) {
			pk = k + 1
		} else {
			pk = k - 1
		}
		px := prev.at(pk)
		py := px - pk
		for x > px && y > py {
			x--
			y--
			rev = append(rev, Line{Op: ' ', Text: a[x], A: offA + x + 1, B: offB + y + 1})
		}
		if x == px {
			y--
			rev = append(rev, Line{Op: '+', Text: b[y], B: offB + y + 1})
		} else {
			x--
			rev = append(rev, Line{Op: '-', Text: a[x], A: offA + x + 1})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, Line{Op: ' ', Text: a[x], A: offA + x + 1, B: offB + y + 1})
	}
	out := make([]Line, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}

// Context keeps n unchanged lines around each change and replaces longer
// unchanged stretches with one '~' line saying how many were skipped.
func Context(ls []Line, n int) []Line {
	keep := make([]bool, len(ls))
	for i, l := range ls {
		if l.Op != ' ' {
			for j := i - n; j <= i+n; j++ {
				if j >= 0 && j < len(ls) {
					keep[j] = true
				}
			}
		}
	}
	var out []Line
	skipped := 0
	for i, l := range ls {
		if keep[i] {
			if skipped > 0 {
				out = append(out, Line{Op: '~', Text: fmt.Sprintf("… %d unchanged lines …", skipped)})
				skipped = 0
			}
			out = append(out, l)
		} else {
			skipped++
		}
	}
	if skipped > 0 && len(out) > 0 {
		out = append(out, Line{Op: '~', Text: fmt.Sprintf("… %d unchanged lines …", skipped)})
	}
	return out
}

// ---------- images ----------

func images(a, b string, r Result) (Result, error) {
	r.Kind = "image"
	ia, _, err := media.Preview(a, ext(a), 512)
	if err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Base(a), err)
	}
	ib, _, err := media.Preview(b, ext(b), 512)
	if err != nil {
		return r, fmt.Errorf("%s: %w", filepath.Base(b), err)
	}
	ba, bb := ia.Bounds(), ib.Bounds()
	w, h := bb.Dx(), bb.Dy()
	ra := media.ResizeTo(ia, w, h) // compare at B's shape
	changed := 0
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			ca, cb := ra.RGBAAt(x, y), ib.RGBAAt(x, y)
			g := uint8((299*int(cb.R) + 587*int(cb.G) + 114*int(cb.B)) / 1000)
			if absd(ca.R, cb.R) > 40 || absd(ca.G, cb.G) > 40 || absd(ca.B, cb.B) > 40 {
				changed++
				out.SetRGBA(x, y, color.RGBA{255, g / 3, g / 3, 255})
			} else {
				out.SetRGBA(x, y, color.RGBA{g / 2, g / 2, g / 2, 255})
			}
		}
	}
	r.Changed = float64(changed) / float64(w*h)
	var buf bytes.Buffer
	_ = png.Encode(&buf, out)
	r.Image = buf.Bytes()
	aspectA := float64(ba.Dx()) / float64(ba.Dy())
	aspectB := float64(w) / float64(h)
	fp := media.Distance(media.Fingerprint(ia), media.Fingerprint(ib))
	switch {
	case aspectA/aspectB > 1.05 || aspectB/aspectA > 1.05:
		r.Summary = fmt.Sprintf("Cropped or different shape; %.0f%% of the picture differs", r.Changed*100)
	case r.Changed < 0.005:
		r.Summary = "Looks the same (different file: size, quality or metadata)"
	case fp <= 10:
		r.Summary = fmt.Sprintf("Same photo, edited: %.0f%% of the picture changed", r.Changed*100)
	default:
		r.Summary = fmt.Sprintf("Different pictures: %.0f%% differs", r.Changed*100)
	}
	return r, nil
}

func absd(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

// ---------- helpers ----------

func plainText(e string) bool {
	switch e {
	case "txt", "md", "markdown", "csv", "tsv", "json", "xml", "yaml", "yml", "ini", "cfg", "conf", "log",
		"tex", "srt", "vtt", "go", "py", "js", "ts", "css", "sh", "bat", "ps1", "c", "h", "cpp", "java", "rs",
		"php", "rb", "sql", "toml", "xmp":
		return true
	}
	return false
}

// looksText reports whether data is mostly readable UTF-8 text.
func looksText(b []byte) bool {
	if len(b) > 8192 {
		b = b[:8192]
		// Don't fail on a character cut at the edge.
		for i := 0; i < 3 && len(b) > 0 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	return bytes.IndexByte(b, 0) < 0 && utf8.Valid(b)
}
