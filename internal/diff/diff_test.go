package diff

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkzip(t *testing.T, p string, files map[string]string) {
	t.Helper()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for name, body := range files {
		fw, _ := w.Create(name)
		fw.Write([]byte(body))
	}
	w.Close()
	f.Close()
}

func docx(t *testing.T, p string, paras ...string) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, s := range paras {
		fmt.Fprintf(&b, `<w:p><w:r><w:t>%s</w:t></w:r></w:p>`, s)
	}
	b.WriteString(`</w:body></w:document>`)
	mkzip(t, p, map[string]string{"word/document.xml": b.String()})
}

func xlsx(t *testing.T, p string, b2 string) {
	mkzip(t, p, map[string]string{
		"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Budget" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst><si><t>Item</t></si><si><t>Paper</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1"><v>10</v></c></row>` +
			`<row r="2"><c r="A2" t="s"><v>1</v></c><c r="B2"><v>` + b2 + `</v></c></row></sheetData></worksheet>`,
	})
}

func pdf(t *testing.T, p string, lines ...string) {
	var content bytes.Buffer
	content.WriteString("BT /F1 12 Tf 72 720 Td ")
	for _, l := range lines {
		fmt.Fprintf(&content, "(%s) Tj 0 -14 Td ", l)
	}
	content.WriteString("ET")
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write(content.Bytes())
	zw.Close()
	var b bytes.Buffer
	fmt.Fprintf(&b, "%%PDF-1.4\n4 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", z.Len())
	b.Write(z.Bytes())
	b.WriteString("\nendstream\nendobj\n%%EOF\n")
	os.WriteFile(p, b.Bytes(), 0o644)
}

func picture(t *testing.T, p string, box bool) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y * 2), 120, 255})
			if box && x > 20 && x < 60 && y > 20 && y < 60 {
				img.Set(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
	}
	f, _ := os.Create(p)
	png.Encode(f, img)
	f.Close()
}

func TestTextLines(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "a.txt"), filepath.Join(d, "b.txt")
	os.WriteFile(a, []byte("one\ntwo\nthree\nfour\n"), 0o644)
	os.WriteFile(b, []byte("one\n2\nthree\nfour\nfive\n"), 0o644)
	r, err := Files(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "text" || r.Added != 2 || r.Removed != 1 {
		t.Fatalf("%+v", r)
	}
	var got []string
	for _, l := range r.Lines {
		got = append(got, string(l.Op)+l.Text)
	}
	want := " one|-two|+2| three| four|+five"
	if strings.Join(got, "|") != want {
		t.Fatalf("lines = %q", strings.Join(got, "|"))
	}
}

func TestIdentical(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "a.bin"), filepath.Join(d, "b.bin")
	os.WriteFile(a, []byte{1, 2, 3}, 0o644)
	os.WriteFile(b, []byte{1, 2, 3}, 0o644)
	if r, _ := Files(a, b); !r.Same {
		t.Fatalf("%+v", r)
	}
}

func TestWord(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "contract.docx"), filepath.Join(d, "contract v2.docx")
	docx(t, a, "Contract", "Price: 100 EUR", "Signed")
	docx(t, b, "Contract", "Price: 120 EUR", "Signed")
	r, err := Files(a, b)
	if err != nil || r.Added != 1 || r.Removed != 1 || !strings.Contains(r.Summary, "1 lines added, 1 removed") {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSpreadsheetCells(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "budget.xlsx"), filepath.Join(d, "budget2.xlsx")
	xlsx(t, a, "5")
	xlsx(t, b, "7")
	r, err := Files(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "sheet" || len(r.Cells) != 1 || r.Cells[0] != (Cell{"Budget", "B2", "5", "7"}) {
		t.Fatalf("%+v", r)
	}
	ca, cb := filepath.Join(d, "a.csv"), filepath.Join(d, "b.csv")
	os.WriteFile(ca, []byte("name;sum\nAnna;5\n"), 0o644)
	os.WriteFile(cb, []byte("name;sum\nAnna;6\nJanis;1\n"), 0o644)
	r, _ = Files(ca, cb)
	if len(r.Cells) != 3 || r.Added != 2 || r.Cells[0].Ref != "B2" {
		t.Fatalf("csv %+v", r)
	}
}

func TestODS(t *testing.T) {
	d := t.TempDir()
	mk := func(p, v string) {
		mkzip(t, p, map[string]string{"content.xml": `<office:document-content xmlns:office="o" xmlns:table="t" xmlns:text="x"><office:body><office:spreadsheet>` +
			`<table:table table:name="S1"><table:table-row><table:table-cell><text:p>Name</text:p></table:table-cell><table:table-cell table:number-columns-repeated="2"><text:p>` + v + `</text:p></table:table-cell></table:table-row></table:table>` +
			`</office:spreadsheet></office:body></office:document-content>`})
	}
	a, b := filepath.Join(d, "a.ods"), filepath.Join(d, "b.ods")
	mk(a, "x")
	mk(b, "y")
	r, err := Files(a, b)
	if err != nil || len(r.Cells) != 2 || r.Cells[0].Ref != "B1" || r.Cells[1].Ref != "C1" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestPDF(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "a.pdf"), filepath.Join(d, "b.pdf")
	pdf(t, a, "Invoice 12", "Total 100")
	pdf(t, b, "Invoice 12", "Total 150")
	ta, ok := Text(a)
	if !ok || !strings.Contains(ta, "Total 100") {
		t.Fatalf("pdf text = %q", ta)
	}
	r, _ := Files(a, b)
	if r.Added != 1 || r.Removed != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestImages(t *testing.T) {
	d := t.TempDir()
	a, b := filepath.Join(d, "a.png"), filepath.Join(d, "b.png")
	picture(t, a, false)
	picture(t, b, true)
	r, err := Files(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "image" || r.Changed < 0.03 || r.Changed > 0.15 || len(r.Image) == 0 || !strings.Contains(r.Summary, "edited") {
		t.Fatalf("%+v", r.Summary)
	}
}

func TestLargeInputsBounded(t *testing.T) {
	var a, b []string
	for i := 0; i < 20000; i++ {
		a = append(a, fmt.Sprint("a", i))
		b = append(b, fmt.Sprint("b", i))
	}
	ls := Lines(a, b)
	if len(ls) != 40000 {
		t.Fatalf("%d", len(ls))
	}
}

func TestLinesRandomAgainstLCS(t *testing.T) {
	// Compare edit counts with a plain LCS on many small random inputs.
	seed := uint32(7)
	rnd := func(n int) int { seed = seed*1664525 + 1013904223; return int(seed>>16) % n }
	for it := 0; it < 300; it++ {
		var a, b []string
		for i := rnd(12); i > 0; i-- {
			a = append(a, fmt.Sprint(rnd(4)))
		}
		for i := rnd(12); i > 0; i-- {
			b = append(b, fmt.Sprint(rnd(4)))
		}
		ls := Lines(a, b)
		var ra, rb []string
		edits := 0
		for _, l := range ls {
			switch l.Op {
			case ' ':
				ra, rb = append(ra, l.Text), append(rb, l.Text)
			case '-':
				ra = append(ra, l.Text)
				edits++
			case '+':
				rb = append(rb, l.Text)
				edits++
			}
		}
		if strings.Join(ra, ",") != strings.Join(a, ",") || strings.Join(rb, ",") != strings.Join(b, ",") {
			t.Fatalf("diff doesn't rebuild inputs: %v %v -> %+v", a, b, ls)
		}
		if want := len(a) + len(b) - 2*lcs(a, b); edits != want {
			t.Fatalf("not minimal: %d edits, want %d for %v %v", edits, want, a, b)
		}
	}
}

func lcs(a, b []string) int {
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] > dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	return dp[0][0]
}
