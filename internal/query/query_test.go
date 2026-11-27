package query

import (
	"testing"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func TestParseSize(t *testing.T) {
	cases := map[string]int64{"10": 10, "1k": 1024, "10mb": 10 << 20, "1.5G": 3 << 29, "2tb": 2 << 40}
	for in, want := range cases {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := ParseSize("abc"); err == nil {
		t.Error("expected error for abc")
	}
}

func TestMatch(t *testing.T) {
	taken := time.Date(2024, 6, 14, 15, 0, 0, 0, time.Local).Unix()
	photo := catalog.Entry{Path: "Clients/Smith/Wedding/IMG_0001.CR2", Size: 30 << 20, Taken: taken, Camera: "Canon EOS R5"}
	doc := catalog.Entry{Path: "Docs/contract final.docx", Size: 20 << 10, ModTime: taken}
	dir := catalog.Entry{Path: "Clients/Smith", IsDir: true}

	cases := []struct {
		q    string
		e    catalog.Entry
		want bool
	}{
		{"smith wedding", photo, true},
		{"smith -wedding", photo, false},
		{"ext:cr2,nef", photo, true},
		{"ext:jpg", photo, false},
		{"type:raw", photo, true},
		{"type:photo", photo, true},
		{"type:doc", doc, true},
		{"type:doc", photo, false},
		{"size>10mb", photo, true},
		{"size>10mb", doc, false},
		{"size<1mb", doc, true},
		{"date:2024-06", photo, true},
		{"date:2023", photo, false},
		{"after:2024-06-14 before:2024-06-15", photo, true},
		{"camera:r5", photo, true},
		{"camera:nikon", photo, false},
		{`"contract final"`, doc, true},
		{"dir smith", dir, true},
		{"file smith", dir, false},
		{"SMITH", photo, true},
	}
	for _, c := range cases {
		q, err := Parse(c.q)
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.q, err)
		}
		if got := q.MatchEntry(c.e); got != c.want {
			t.Errorf("%q on %s = %v, want %v", c.q, c.e.Path, got, c.want)
		}
	}
}

func TestMatchDrive(t *testing.T) {
	d := catalog.Drive{ID: "abcdef0123456789", Label: "Weddings 2024 SSD"}
	for q, want := range map[string][2]bool{ // [online, offline]
		"online":         {true, false},
		"offline":        {false, true},
		"drive:wed":      {true, true},
		"drive:2024":     {true, true},
		"drive:archive":  {false, false},
		"drive:abcdef01": {true, true},
	} {
		p, _ := Parse(q)
		if got := p.MatchDrive(d, true); got != want[0] {
			t.Errorf("%q online = %v", q, got)
		}
		if got := p.MatchDrive(d, false); got != want[1] {
			t.Errorf("%q offline = %v", q, got)
		}
	}
}
