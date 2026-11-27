package diff

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/csv"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

var textExtractors = map[string]func(string) (string, error){
	"docx": func(p string) (string, error) {
		return zipXMLText(p, matchExact("word/document.xml"), "p", "t", "tab", "br")
	},
	"docm": func(p string) (string, error) {
		return zipXMLText(p, matchExact("word/document.xml"), "p", "t", "tab", "br")
	},
	"odt": func(p string) (string, error) {
		return zipXMLText(p, matchExact("content.xml"), "p|h", "*", "tab", "line-break")
	},
	"odp": func(p string) (string, error) {
		return zipXMLText(p, matchExact("content.xml"), "p|h", "*", "tab", "line-break")
	},
	"pptx": func(p string) (string, error) { return zipXMLText(p, matchSlides, "p", "t", "", "br") },
	"epub": func(p string) (string, error) { return zipHTMLText(p) },
	"pdf":  pdfText,
	"html": htmlFile,
	"htm":  htmlFile,
	"rtf":  rtfText,
}

// Text returns the readable text of a file, if this file type has any.
func Text(p string) (string, bool) {
	e := ext(p)
	if fn, ok := textExtractors[e]; ok {
		s, err := fn(p)
		return s, err == nil
	}
	b, err := readLimited(p)
	if err != nil {
		return "", false
	}
	if plainText(e) || looksText(b) {
		return string(b), true
	}
	return "", false
}

func readLimited(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, MaxText))
}

func matchExact(name string) func(string) bool { return func(n string) bool { return n == name } }

var slideRe = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

func matchSlides(n string) bool { return slideRe.MatchString(n) }

// zipFiles returns the members matching want, slides in slide order.
func zipFiles(r *zip.ReadCloser, want func(string) bool) []*zip.File {
	var fs []*zip.File
	for _, f := range r.File {
		if want(f.Name) {
			fs = append(fs, f)
		}
	}
	num := func(n string) int {
		m := slideRe.FindStringSubmatch(n)
		if m == nil {
			return 0
		}
		i, _ := strconv.Atoi(m[1])
		return i
	}
	sort.Slice(fs, func(i, j int) bool {
		if a, b := num(fs[i].Name), num(fs[j].Name); a != b {
			return a < b
		}
		return fs[i].Name < fs[j].Name
	})
	return fs
}

// zipXMLText pulls text out of XML documents inside a zip: paraTags end a
// line, textTag elements ("*" = any) hold text, tabTag and brTag are a tab
// and a line break.
func zipXMLText(p string, want func(string) bool, paraTags, textTag, tabTag, brTag string) (string, error) {
	r, err := zip.OpenReader(p)
	if err != nil {
		return "", err
	}
	defer r.Close()
	paras := map[string]bool{}
	for _, t := range strings.Split(paraTags, "|") {
		paras[t] = true
	}
	var sb strings.Builder
	for _, f := range zipFiles(r, want) {
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		dec := xml.NewDecoder(io.LimitReader(rc, 64<<20))
		inText := 0
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch {
				case t.Name.Local == tabTag && tabTag != "":
					sb.WriteByte('\t')
				case t.Name.Local == brTag:
					sb.WriteByte('\n')
				case textTag == "*" || t.Name.Local == textTag:
					inText++
				}
			case xml.EndElement:
				if textTag == "*" || t.Name.Local == textTag {
					if inText > 0 {
						inText--
					}
				}
				if paras[t.Name.Local] {
					sb.WriteByte('\n')
				}
			case xml.CharData:
				if inText > 0 {
					sb.Write(t)
				}
			}
			if sb.Len() > MaxText {
				break
			}
		}
		rc.Close()
	}
	return sb.String(), nil
}

func zipHTMLText(p string) (string, error) {
	r, err := zip.OpenReader(p)
	if err != nil {
		return "", err
	}
	defer r.Close()
	var sb strings.Builder
	for _, f := range zipFiles(r, func(n string) bool {
		n = strings.ToLower(n)
		return strings.HasSuffix(n, ".xhtml") || strings.HasSuffix(n, ".html") || strings.HasSuffix(n, ".htm")
	}) {
		rc, err := f.Open()
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(rc, MaxText))
		rc.Close()
		sb.WriteString(htmlText(string(b)))
		sb.WriteByte('\n')
	}
	return sb.String(), nil
}

var (
	reScript = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	reBlock  = regexp.MustCompile(`(?i)<(br|/p|/div|/h[1-6]|/li|/tr|/title)[^>]*>`)
	reTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	reBlank  = regexp.MustCompile(`[ \t]+`)
)

func htmlText(s string) string {
	s = reScript.ReplaceAllString(s, "")
	s = reBlock.ReplaceAllString(s, "\n")
	s = reTag.ReplaceAllString(s, "")
	r := strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'")
	s = r.Replace(s)
	var out []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(reBlank.ReplaceAllString(l, " "))
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func htmlFile(p string) (string, error) {
	b, err := readLimited(p)
	if err != nil {
		return "", err
	}
	return htmlText(string(b)), nil
}

var (
	reRTFGroup = regexp.MustCompile(`\{\\\*[^{}]*\}|\{\\(fonttbl|colortbl|stylesheet|info)[^{}]*(\{[^{}]*\}[^{}]*)*\}`)
	reRTFPar   = regexp.MustCompile(`\\(par|line)\b ?`)
	reRTFCtrl  = regexp.MustCompile(`\\[a-zA-Z]+-?\d* ?|\\'[0-9a-fA-F]{2}|[{}]`)
)

func rtfText(p string) (string, error) {
	b, err := readLimited(p)
	if err != nil {
		return "", err
	}
	s := reRTFGroup.ReplaceAllString(string(b), "")
	s = reRTFPar.ReplaceAllString(s, "\n")
	s = reRTFCtrl.ReplaceAllString(s, "")
	return strings.TrimSpace(s), nil
}

// ---------- PDF ----------

var (
	reStream = regexp.MustCompile(`(?s)<<(.*?)>>\s*stream\r?\n`)
	reTj     = regexp.MustCompile(`(?s)\((?:\\.|[^\\)])*\)\s*Tj|\[(?:[^\]]*)\]\s*TJ|T\*|(?:-?[\d.]+\s+){2}T[dD]|ET`)
	reStr    = regexp.MustCompile(`\((?:\\.|[^\\)])*\)`)
)

// pdfText is a small PDF text reader: it inflates content streams and reads
// the strings shown with Tj/TJ. Good enough to see what changed in most
// text-based PDFs; scanned pages have no text.
func pdfText(p string) (string, error) {
	b, err := readLimited(p)
	if err != nil {
		return "", err
	}
	if !bytes.HasPrefix(b, []byte("%PDF")) {
		return "", fmt.Errorf("not a PDF")
	}
	var sb strings.Builder
	for _, loc := range reStream.FindAllSubmatchIndex(b, -1) {
		dict := string(b[loc[2]:loc[3]])
		start := loc[1]
		end := bytes.Index(b[start:], []byte("endstream"))
		if end < 0 {
			break
		}
		data := b[start : start+end]
		if strings.Contains(dict, "/Image") || strings.Contains(dict, "/XObject") && !strings.Contains(dict, "/Form") {
			continue
		}
		if strings.Contains(dict, "FlateDecode") {
			zr, err := zlib.NewReader(bytes.NewReader(data))
			if err != nil {
				continue
			}
			data, _ = io.ReadAll(io.LimitReader(zr, 32<<20))
			zr.Close()
		} else if strings.Contains(dict, "/Filter") {
			continue // other encodings aren't read
		}
		if !bytes.Contains(data, []byte("BT")) {
			continue
		}
		line := false
		for _, m := range reTj.FindAll(data, -1) {
			ms := string(m)
			switch {
			case ms == "ET" || ms == "T*" || strings.HasSuffix(ms, "Td") || strings.HasSuffix(ms, "TD"):
				if line {
					sb.WriteByte('\n')
					line = false
				}
			default:
				for _, s := range reStr.FindAllString(ms, -1) {
					sb.WriteString(pdfString(s[1 : len(s)-1]))
					line = true
				}
			}
		}
		if line {
			sb.WriteByte('\n')
		}
		if sb.Len() > MaxText {
			break
		}
	}
	out := sb.String()
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("no readable text in this PDF")
	}
	return out, nil
}

func pdfString(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r', 'b', 'f':
		case '(', ')', '\\':
			b.WriteByte(s[i])
		default:
			if s[i] >= '0' && s[i] <= '7' {
				j := i
				for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
					j++
				}
				n, _ := strconv.ParseUint(s[i:j], 8, 8)
				b.WriteByte(byte(n))
				i = j - 1
			}
		}
	}
	out := b.String()
	if !utf8.ValidString(out) {
		out = strings.ToValidUTF8(latin1(out), "?")
	}
	return out
}

func latin1(s string) string {
	r := make([]rune, len(s))
	for i := 0; i < len(s); i++ {
		r[i] = rune(s[i])
	}
	return string(r)
}

// ---------- spreadsheets ----------

func isSheet(e string) bool {
	return e == "xlsx" || e == "xlsm" || e == "ods" || e == "csv" || e == "tsv"
}

// Sheet is a spreadsheet as sheet name -> cell reference -> value.
type Sheet map[string]map[string]string

// ReadSheet reads the cell values of a spreadsheet.
func ReadSheet(p string) (Sheet, []string, error) {
	switch ext(p) {
	case "xlsx", "xlsm":
		return readXLSX(p)
	case "ods":
		return readODS(p)
	}
	return readCSV(p)
}

func sheets(a, b string, r Result) (Result, error) {
	r.Kind = "sheet"
	sa, orderA, err := ReadSheet(a)
	if err != nil {
		return r, err
	}
	sb, orderB, err := ReadSheet(b)
	if err != nil {
		return r, err
	}
	order := append([]string(nil), orderA...)
	seen := map[string]bool{}
	for _, n := range orderA {
		seen[n] = true
	}
	for _, n := range orderB {
		if !seen[n] {
			order = append(order, n)
		}
	}
	addedSheets, removedSheets := 0, 0
	for _, name := range order {
		ca, okA := sa[name]
		cb, okB := sb[name]
		if !okA {
			addedSheets++
		}
		if !okB {
			removedSheets++
		}
		refs := map[string]bool{}
		for k := range ca {
			refs[k] = true
		}
		for k := range cb {
			refs[k] = true
		}
		keys := make([]string, 0, len(refs))
		for k := range refs {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return cellLess(keys[i], keys[j]) })
		for _, k := range keys {
			if ca[k] != cb[k] {
				r.Cells = append(r.Cells, Cell{Sheet: name, Ref: k, Old: ca[k], New: cb[k]})
				switch {
				case ca[k] == "":
					r.Added++
				case cb[k] == "":
					r.Removed++
				}
			}
		}
	}
	n := len(r.Cells)
	if n == 0 && addedSheets == 0 && removedSheets == 0 {
		r.Same = true
		r.Summary = "Same values in every cell (formatting may differ)"
		return r, nil
	}
	changed := n - r.Added - r.Removed
	parts := []string{}
	if changed > 0 {
		parts = append(parts, fmt.Sprintf("%d cells changed", changed))
	}
	if r.Added > 0 {
		parts = append(parts, fmt.Sprintf("%d filled in", r.Added))
	}
	if r.Removed > 0 {
		parts = append(parts, fmt.Sprintf("%d emptied", r.Removed))
	}
	if addedSheets > 0 {
		parts = append(parts, fmt.Sprintf("%d sheets added", addedSheets))
	}
	if removedSheets > 0 {
		parts = append(parts, fmt.Sprintf("%d sheets removed", removedSheets))
	}
	r.Summary = strings.Join(parts, ", ")
	if len(r.Cells) > 5000 {
		r.Cells = r.Cells[:5000]
	}
	return r, nil
}

var reRef = regexp.MustCompile(`^([A-Z]+)(\d+)$`)

func splitRef(ref string) (int, int) {
	m := reRef.FindStringSubmatch(ref)
	if m == nil {
		return 0, 0
	}
	col := 0
	for _, c := range m[1] {
		col = col*26 + int(c-'A'+1)
	}
	row, _ := strconv.Atoi(m[2])
	return row, col
}

func cellLess(a, b string) bool {
	ra, ca := splitRef(a)
	rb, cb := splitRef(b)
	if ra != rb {
		return ra < rb
	}
	return ca < cb
}

// ColName turns a 1-based column number into letters (1 = A, 27 = AA).
func ColName(n int) string {
	s := ""
	for n > 0 {
		n--
		s = string(rune('A'+n%26)) + s
		n /= 26
	}
	return s
}

func readCSV(p string) (Sheet, []string, error) {
	b, err := readLimited(p)
	if err != nil {
		return nil, nil, err
	}
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if ext(p) == "tsv" {
		r.Comma = '\t'
	} else if first, _, _ := bytes.Cut(b, []byte("\n")); bytes.Count(first, []byte(";")) > bytes.Count(first, []byte(",")) {
		r.Comma = ';' // common in Europe
	}
	cells := map[string]string{}
	for row := 1; ; row++ {
		rec, err := r.Read()
		if err != nil {
			break
		}
		for c, v := range rec {
			if v != "" {
				cells[ColName(c+1)+strconv.Itoa(row)] = v
			}
		}
	}
	return Sheet{"Sheet": cells}, []string{"Sheet"}, nil
}

func readXLSX(p string) (Sheet, []string, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, nil, err
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	readXML := func(name string, v any) error {
		f, ok := files[name]
		if !ok {
			return fmt.Errorf("%s missing", name)
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		return xml.NewDecoder(io.LimitReader(rc, 256<<20)).Decode(v)
	}
	var sst struct {
		SI []struct {
			T string `xml:"t"`
			R []struct {
				T string `xml:"t"`
			} `xml:"r"`
		} `xml:"si"`
	}
	_ = readXML("xl/sharedStrings.xml", &sst)
	shared := make([]string, len(sst.SI))
	for i, si := range sst.SI {
		s := si.T
		for _, r := range si.R {
			s += r.T
		}
		shared[i] = s
	}
	var wb struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := readXML("xl/workbook.xml", &wb); err != nil {
		return nil, nil, err
	}
	var rels struct {
		Rel []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	_ = readXML("xl/_rels/workbook.xml.rels", &rels)
	target := map[string]string{}
	for _, r := range rels.Rel {
		t := strings.TrimPrefix(r.Target, "/")
		if !strings.HasPrefix(t, "xl/") {
			t = "xl/" + t
		}
		target[r.ID] = t
	}
	out := Sheet{}
	var order []string
	for i, s := range wb.Sheets {
		name := target[s.RID]
		if name == "" {
			name = fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1)
		}
		var ws struct {
			Rows []struct {
				C []struct {
					R  string `xml:"r,attr"`
					T  string `xml:"t,attr"`
					V  string `xml:"v"`
					F  string `xml:"f"`
					IS struct {
						T string `xml:"t"`
					} `xml:"is"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := readXML(name, &ws); err != nil {
			continue
		}
		cells := map[string]string{}
		for _, row := range ws.Rows {
			for _, c := range row.C {
				v := c.V
				switch c.T {
				case "s":
					if i, err := strconv.Atoi(c.V); err == nil && i >= 0 && i < len(shared) {
						v = shared[i]
					}
				case "inlineStr":
					v = c.IS.T
				}
				if c.F != "" {
					v += "  [=" + c.F + "]"
				}
				if v != "" {
					cells[c.R] = v
				}
			}
		}
		out[s.Name] = cells
		order = append(order, s.Name)
	}
	return out, order, nil
}

func readODS(p string) (Sheet, []string, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, nil, err
	}
	defer zr.Close()
	var content *zip.File
	for _, f := range zr.File {
		if f.Name == "content.xml" {
			content = f
		}
	}
	if content == nil {
		return nil, nil, fmt.Errorf("content.xml missing")
	}
	rc, err := content.Open()
	if err != nil {
		return nil, nil, err
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, 256<<20))
	out := Sheet{}
	var order []string
	var cells map[string]string
	row, col := 0, 0
	inCell, inP := false, false
	repeat := 1
	var val strings.Builder
	attr := func(t xml.StartElement, name string) string {
		for _, a := range t.Attr {
			if a.Name.Local == name {
				return a.Value
			}
		}
		return ""
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "table":
				name := attr(t, "name")
				cells = map[string]string{}
				out[name] = cells
				order = append(order, name)
				row = 0
			case "table-row":
				n, _ := strconv.Atoi(attr(t, "number-rows-repeated"))
				if n > 1 && n < 10000 {
					row += n - 1 // empty repeated rows
				}
				row++
				col = 0
			case "table-cell", "covered-table-cell":
				repeat, _ = strconv.Atoi(attr(t, "number-columns-repeated"))
				if repeat < 1 || repeat > 1000 {
					repeat = 1
				}
				inCell = true
				val.Reset()
				if v := attr(t, "value"); v != "" {
					val.WriteString(v)
					inCell = false // numeric value given as attribute
				} else if v := attr(t, "date-value"); v != "" {
					val.WriteString(v)
					inCell = false
				}
			case "p":
				if inCell && val.Len() > 0 {
					val.WriteByte('\n')
				}
				inP = true
			}
		case xml.CharData:
			if inCell && inP {
				val.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "p":
				inP = false
			case "table-cell", "covered-table-cell":
				v := val.String()
				for i := 0; i < repeat; i++ {
					col++
					if v != "" && cells != nil {
						cells[ColName(col)+strconv.Itoa(row)] = v
					}
				}
				inCell = false
				val.Reset()
			}
		}
	}
	return out, order, nil
}
