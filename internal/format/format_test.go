package format

import "testing"

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KB", 1536: "1.5 KB",
		5 << 20: "5.0 MB", 250 << 30: "250 GB"} {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestFitAndInt(t *testing.T) {
	if got := Fit("Kartotēka", 5); got != "Kart…" {
		t.Errorf("Fit = %q", got)
	}
	if got := Fit("ab", 4); got != "ab  " {
		t.Errorf("Fit pad = %q", got)
	}
	if got := FitLeft("a/b/c/long.jpg", 8); got != "…ong.jpg" {
		t.Errorf("FitLeft = %q", got)
	}
	if got := Int(1234567); got != "1 234 567" {
		t.Errorf("Int = %q", got)
	}
}
