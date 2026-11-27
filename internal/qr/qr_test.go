package qr

import (
	"strings"
	"testing"
)

// The "HELLO WORLD" 1-M example from the QR code tutorial at thonky.com:
// its data codewords and the error correction codewords they give.
func TestReedSolomonKnownVector(t *testing.T) {
	data := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	want := []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}
	got := rsRemainder(data, 10)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ec = %v, want %v", got, want)
		}
	}
}

func TestStructure(t *testing.T) {
	for _, tc := range []struct {
		text    string
		version int
	}{{"hi", 1}, {strings.Repeat("x", 30), 3}, {strings.Repeat("y", 150), 8}, {strings.Repeat("z", 210), 10}} {
		c, err := Encode(tc.text)
		if err != nil {
			t.Fatal(err)
		}
		if c.Version != tc.version || c.Size != 17+4*tc.version {
			t.Fatalf("%d chars: version %d size %d", len(tc.text), c.Version, c.Size)
		}
		// Finder pattern corners and the always-dark module.
		for _, p := range [][2]int{{0, 0}, {6, 0}, {0, 6}, {c.Size - 1, 0}, {0, c.Size - 1}} {
			if !c.Modules[p[1]][p[0]] {
				t.Fatalf("finder corner %v light", p)
			}
		}
		if !c.Modules[c.Size-8][8] {
			t.Fatal("dark module missing")
		}
		// Timing pattern alternates.
		for i := 8; i < c.Size-8; i++ {
			if c.Modules[6][i] != (i%2 == 0) {
				t.Fatalf("timing pattern broken at %d", i)
			}
		}
	}
	if _, err := Encode(strings.Repeat("x", 300)); err == nil {
		t.Fatal("too long must fail")
	}
	c, _ := Encode("Drive Atlas")
	if s := c.SVG(200); !strings.HasPrefix(s, "<svg") || !strings.Contains(s, "h1v1h-1z") {
		t.Fatal("svg")
	}
}
