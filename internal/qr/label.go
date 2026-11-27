package qr

import (
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
)

// LabelText is what a drive's QR code says – readable by any phone camera.
func LabelText(d catalog.Drive) string {
	parts := []string{"Drive Atlas drive", "Label: " + d.Label, "ID: " + d.ID}
	if d.Location != "" {
		parts = append(parts, "Kept at: "+d.Location)
	}
	if d.Capacity > 0 {
		parts = append(parts, "Size: "+format.USize(d.Capacity))
	}
	s := strings.Join(parts, "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// LabelsHTML is a printable page of labels (about 6 × 3.5 cm each) for
// sticking on drives: QR code, label, ID, size, where it is kept.
func LabelsHTML(ds []catalog.Drive) (string, error) {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><title>Drive labels – Drive Atlas</title><style>
body{font:12px system-ui,-apple-system,"Segoe UI",sans-serif;margin:10mm;color:#000}
.hint{color:#555;margin-bottom:6mm}@media print{.hint{display:none}body{margin:5mm}}
.sheet{display:flex;flex-wrap:wrap;gap:4mm}
.lab{width:60mm;height:34mm;border:1px dashed #999;border-radius:2mm;padding:2mm;box-sizing:border-box;display:flex;gap:2mm;align-items:center;page-break-inside:avoid}
.lab svg{width:28mm;height:28mm;flex:none}.t{font-weight:700;font-size:13px;line-height:1.15;word-break:break-word}
.s{font-size:9px;color:#333;margin-top:1mm;line-height:1.3}
</style></head><body><div class="hint">Print this page and cut the labels out (dashed lines). A phone camera reading the code shows which drive it is and where it belongs.</div><div class="sheet">`)
	for _, d := range ds {
		c, err := Encode(LabelText(d))
		if err != nil {
			return "", fmt.Errorf("%s: %w", d.Label, err)
		}
		fmt.Fprintf(&b, `<div class="lab">%s<div><div class="t">%s</div><div class="s">ID %s`, c.SVG(106), html.EscapeString(d.Label), html.EscapeString(d.ID))
		if d.Capacity > 0 {
			fmt.Fprintf(&b, ` · %s`, format.USize(d.Capacity))
		}
		if d.Location != "" {
			fmt.Fprintf(&b, `<br>Kept at: %s`, html.EscapeString(d.Location))
		}
		fmt.Fprintf(&b, `<br>Drive Atlas · %s</div></div></div>`, time.Now().Format("2006-01-02"))
	}
	b.WriteString(`</div></body></html>`)
	return b.String(), nil
}
