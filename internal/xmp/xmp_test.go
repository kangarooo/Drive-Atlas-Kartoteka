package xmp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const lightroom = `<x:xmpmeta xmlns:x="adobe:ns:meta/" x:xmptk="Adobe XMP Core 7.0">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about=""
    xmlns:xmp="http://ns.adobe.com/xap/1.0/"
    xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/"
    xmlns:dc="http://purl.org/dc/elements/1.1/"
   xmp:Rating="2"
   xmp:Label="Red"
   crs:Exposure2012="+0.35"
   crs:WhiteBalance="As Shot">
   <dc:subject>
    <rdf:Bag>
     <rdf:li>wedding</rdf:li>
     <rdf:li>Smith &amp; Co</rdf:li>
    </rdf:Bag>
   </dc:subject>
   <crs:ToneCurvePV2012><rdf:Seq><rdf:li>0, 0</rdf:li></rdf:Seq></crs:ToneCurvePV2012>
  </rdf:Description>
 </rdf:RDF>
</x:xmpmeta>`

func TestParseAndUpdateKeepsEdits(t *testing.T) {
	m := Parse(lightroom)
	if m.Rating != 2 || m.Label != "Red" || len(m.Keywords) != 2 || m.Keywords[1] != "Smith & Co" {
		t.Fatalf("%+v", m)
	}
	out, err := Update(lightroom, Meta{Rating: 5, Label: "Green", Keywords: []string{"wedding", "cake"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{`crs:Exposure2012="+0.35"`, `crs:WhiteBalance="As Shot"`, "<crs:ToneCurvePV2012>"} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q", keep)
		}
	}
	m2 := Parse(out)
	if m2.Rating != 5 || m2.Label != "Green" || strings.Join(m2.Keywords, ",") != "wedding,cake" {
		t.Fatalf("%+v\n%s", m2, out)
	}
	if strings.Count(out, "xmp:Rating") != 1 || strings.Count(out, "<dc:subject>") != 1 {
		t.Fatalf("duplicated fields:\n%s", out)
	}
	// Removing the rating and label.
	m3 := Parse(mustUpdate(t, out, Meta{}))
	if m3.Rating != 0 || m3.Label != "" || len(m3.Keywords) != 2 {
		t.Fatalf("%+v", m3)
	}
}

func mustUpdate(t *testing.T, s string, m Meta) string {
	out, err := Update(s, m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestElementFormAndNewSidecar(t *testing.T) {
	elem := `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
<rdf:Description rdf:about="" xmlns:xmp="http://ns.adobe.com/xap/1.0/"><xmp:Rating>4</xmp:Rating></rdf:Description></rdf:RDF></x:xmpmeta>`
	if Parse(elem).Rating != 4 {
		t.Fatal("element form not read")
	}
	if r := Parse(mustUpdate(t, elem, Meta{Rating: -1})).Rating; r != -1 {
		t.Fatalf("reject = %d", r)
	}
	self := `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description rdf:about="" xmlns:tiff="t" tiff:Make="Canon"/></rdf:RDF></x:xmpmeta>`
	out := mustUpdate(t, self, Meta{Rating: 3, Keywords: []string{"a"}})
	if m := Parse(out); m.Rating != 3 || len(m.Keywords) != 1 || !strings.Contains(out, `tiff:Make="Canon"`) {
		t.Fatalf("%+v\n%s", m, out)
	}

	dir := t.TempDir()
	photo := filepath.Join(dir, "IMG_1.CR2")
	os.WriteFile(photo, []byte("raw"), 0o644)
	p, old, err := Write(photo, Meta{Rating: 4, Label: "Blue"})
	if err != nil || old != "" || filepath.Base(p) != "IMG_1.xmp" {
		t.Fatalf("%s %q %v", p, old, err)
	}
	m, _ := Read(photo)
	if m.Rating != 4 || m.Label != "Blue" {
		t.Fatalf("%+v", m)
	}
	if b, _ := os.ReadFile(photo); string(b) != "raw" {
		t.Fatal("the photo was changed")
	}
	// darktable-style sidecar is used when present.
	os.WriteFile(filepath.Join(dir, "IMG_2.NEF"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "IMG_2.NEF.xmp"), []byte(elem), 0o644)
	if m, _ := Read(filepath.Join(dir, "IMG_2.NEF")); m.Rating != 4 {
		t.Fatal("IMG_2.NEF.xmp not read")
	}
}
