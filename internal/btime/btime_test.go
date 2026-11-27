package btime

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestGet(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.txt")
	before := time.Now().Add(-2 * time.Second)
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Changing the modified time must not change the creation time. (Use a
	// later time: macOS moves the creation time back when a modified time
	// before it is set.)
	later := time.Now().Add(48 * time.Hour)
	_ = os.Chtimes(p, later, later)
	fi, _ := os.Lstat(p)
	bt, ok := Get(p, fi)
	if !ok {
		if runtime.GOOS == "linux" {
			t.Skip("file system here does not record creation time")
		}
		t.Fatalf("no creation time on %s", runtime.GOOS)
	}
	if bt.Before(before) || bt.After(time.Now().Add(2*time.Second)) {
		t.Fatalf("creation time %v, want about now", bt)
	}
}
