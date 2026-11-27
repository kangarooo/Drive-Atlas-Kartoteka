//go:build linux

package opener

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAppWindowStartsChromiumInAppMode(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args.txt")
	fake := filepath.Join(dir, "chromium")
	os.WriteFile(fake, []byte("#!/bin/sh\necho \"$@\" > "+log+"\n"), 0o755)
	t.Setenv("PATH", dir)
	t.Setenv("DISPLAY", ":99")
	t.Setenv("DRIVE_ATLAS_BROWSER", "")
	if got := FindAppBrowser(); got != fake {
		t.Fatalf("found %q", got)
	}
	if err := OpenAppWindow("http://127.0.0.1:1234/?t=x"); err != nil {
		t.Fatal(err)
	}
	var args string
	for i := 0; i < 50 && args == ""; i++ {
		b, _ := os.ReadFile(log)
		args = string(b)
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(args, "--app=http://127.0.0.1:1234/?t=x") || !strings.Contains(args, "--user-data-dir=") {
		t.Fatalf("args: %q", args)
	}
	t.Setenv("DRIVE_ATLAS_BROWSER", "default")
	if FindAppBrowser() != "" {
		t.Fatal("DRIVE_ATLAS_BROWSER=default must use the normal browser")
	}
}
