// Package xmp reads and writes XMP sidecar files (IMG_0001.xmp next to
// IMG_0001.CR2): star ratings, rejects, colour labels and keywords, the way
// Lightroom, Capture One, darktable, digiKam and Bridge store them. The
// photos themselves are never changed. When a sidecar exists, only these
// fields are updated and everything else in it is kept.
package xmp

import (
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Meta is what Drive Atlas reads and writes.
type Meta struct {
	Rating   int      // 0 none, 1–5 stars, -1 rejected
	Label    string   // colour label: Red, Yellow, Green, Blue, Purple
	Keywords []string // dc:subject
}

// Labels in the order the keys 6–9 (and 0 for none) choose them, like Lightroom.
var Labels = []string{"Red", "Yellow", "Green", "Blue", "Purple"}

// SidecarPath returns the sidecar for a photo: IMG_1.CR2 -> IMG_1.xmp. An
// existing "IMG_1.CR2.xmp" (darktable style) is used if there is one.
func SidecarPath(photo string) string {
	if _, err := os.Stat(photo + ".xmp"); err == nil {
		return photo + ".xmp"
	}
	for _, ext := range []string{".xmp", ".XMP"} {
		p := strings.TrimSuffix(photo, filepath.Ext(photo)) + ext
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return strings.TrimSuffix(photo, filepath.Ext(photo)) + ".xmp"
}

var (
	reRatingAttr = regexp.MustCompile(`xmp:Rating\s*=\s*"(-?\d+)"`)
	reRatingElem = regexp.MustCompile(`<xmp:Rating>\s*(-?\d+)\s*</xmp:Rating>`)
	reLabelAttr  = regexp.MustCompile(`xmp:Label\s*=\s*"([^"]*)"`)
	reLabelElem  = regexp.MustCompile(`<xmp:Label>([^<]*)</xmp:Label>`)
	reSubject    = regexp.MustCompile(`(?s)<dc:subject>\s*<rdf:Bag>(.*?)</rdf:Bag>\s*</dc:subject>`)
	reSubjectE   = regexp.MustCompile(`(?s)<dc:subject>\s*<rdf:Bag\s*/>\s*</dc:subject>`)
	reLi         = regexp.MustCompile(`(?s)<rdf:li>(.*?)</rdf:li>`)
	reDescOpen   = regexp.MustCompile(`(?s)<rdf:Description\b([^>]*?)(/?)>`)
)

// Parse reads the fields from XMP text.
func Parse(s string) Meta {
	var m Meta
	if r := firstMatch(s, reRatingAttr, reRatingElem); r != "" {
		m.Rating, _ = strconv.Atoi(r)
	}
	m.Label = html.UnescapeString(firstMatch(s, reLabelAttr, reLabelElem))
	if sm := reSubject.FindStringSubmatch(s); sm != nil {
		for _, li := range reLi.FindAllStringSubmatch(sm[1], -1) {
			if k := strings.TrimSpace(html.UnescapeString(li[1])); k != "" {
				m.Keywords = append(m.Keywords, k)
			}
		}
	}
	return m
}

func firstMatch(s string, res ...*regexp.Regexp) string {
	for _, re := range res {
		if m := re.FindStringSubmatch(s); m != nil {
			return m[1]
		}
	}
	return ""
}

// Read reads a photo's sidecar; a missing sidecar gives an empty Meta.
func Read(photo string) (Meta, error) {
	b, err := os.ReadFile(SidecarPath(photo))
	if errors.Is(err, os.ErrNotExist) {
		return Meta{}, nil
	}
	if err != nil {
		return Meta{}, err
	}
	return Parse(string(b)), nil
}

var template = strings.Replace(rawTemplate, "BOM", "\uFEFF", 1)

const rawTemplate = `<?xpacket begin="BOM" id="W5M0MpCehiHzreSzNTczkc9d"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/" x:xmptk="Drive Atlas">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about=""
    xmlns:xmp="http://ns.adobe.com/xap/1.0/"
    xmlns:dc="http://purl.org/dc/elements/1.1/">
  </rdf:Description>
 </rdf:RDF>
</x:xmpmeta>
<?xpacket end="w"?>
`

// Update sets the fields in XMP text, keeping everything else. Rating 0
// and an empty label remove them; keywords nil leaves dc:subject alone.
func Update(s string, m Meta) (string, error) {
	if strings.TrimSpace(s) == "" {
		s = template
	}
	loc := reDescOpen.FindStringSubmatchIndex(s)
	if loc == nil {
		return "", errors.New("the sidecar has no rdf:Description; not changing it")
	}
	// Remove the old values (attribute or element form).
	s = reRatingAttr.ReplaceAllString(s, "")
	s = reRatingElem.ReplaceAllString(s, "")
	s = reLabelAttr.ReplaceAllString(s, "")
	s = reLabelElem.ReplaceAllString(s, "")
	loc = reDescOpen.FindStringSubmatchIndex(s)
	attrs := s[loc[2]:loc[3]]
	if !strings.Contains(attrs, "xmlns:xmp=") {
		attrs += "\n    xmlns:xmp=\"http://ns.adobe.com/xap/1.0/\""
	}
	if m.Keywords != nil && !strings.Contains(attrs, "xmlns:dc=") && !strings.Contains(s, "xmlns:dc=") {
		attrs += "\n    xmlns:dc=\"http://purl.org/dc/elements/1.1/\""
	}
	if m.Rating != 0 {
		attrs += fmt.Sprintf("\n    xmp:Rating=\"%d\"", m.Rating)
	}
	if m.Label != "" {
		attrs += fmt.Sprintf("\n    xmp:Label=\"%s\"", html.EscapeString(m.Label))
	}
	attrs = tidyAttrs(attrs)
	selfClosing := s[loc[4]:loc[5]] == "/"
	open := "<rdf:Description" + attrs + ">"
	rest := s[loc[1]:]
	if selfClosing {
		rest = "\n  </rdf:Description>" + rest
	}
	s = s[:loc[0]] + open + rest
	if m.Keywords != nil {
		var bag strings.Builder
		bag.WriteString("<dc:subject>\n    <rdf:Bag>\n")
		for _, k := range m.Keywords {
			fmt.Fprintf(&bag, "     <rdf:li>%s</rdf:li>\n", html.EscapeString(k))
		}
		bag.WriteString("    </rdf:Bag>\n   </dc:subject>")
		switch {
		case reSubject.MatchString(s):
			s = reSubject.ReplaceAllLiteralString(s, bag.String())
		case reSubjectE.MatchString(s):
			s = reSubjectE.ReplaceAllLiteralString(s, bag.String())
		default:
			i := strings.Index(s, open) + len(open)
			s = s[:i] + "\n   " + bag.String() + s[i:]
		}
	}
	return s, nil
}

var reSpaces = regexp.MustCompile(`[ \t]+\n`)

func tidyAttrs(a string) string {
	a = reSpaces.ReplaceAllString(a, "\n")
	for strings.Contains(a, "\n\n") {
		a = strings.ReplaceAll(a, "\n\n", "\n")
	}
	return strings.TrimRight(a, " \n")
}

// Write updates (or creates) a photo's sidecar and returns its previous
// content ("" if there was none), for undo.
func Write(photo string, m Meta) (string, string, error) {
	p := SidecarPath(photo)
	old, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return p, "", err
	}
	s, err := Update(string(old), m)
	if err != nil {
		return p, string(old), err
	}
	tmp := p + ".drive-atlas-part"
	if err := os.WriteFile(tmp, []byte(s), 0o644); err != nil {
		return p, string(old), err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return p, string(old), err
	}
	return p, string(old), nil
}
