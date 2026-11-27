//go:build !windows

package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandsAndHooks(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "plugins"), 0o755)
	os.WriteFile(filepath.Join(home, "plugins", "drive-atlas-plugin-hello"), []byte("#!/bin/sh\necho hi \"$DRIVE_ATLAS_HOME\" \"$@\"\n"), 0o755)
	os.WriteFile(filepath.Join(home, "plugins", "drive-atlas-plugin-notexec"), []byte("x"), 0o644)
	path := os.Getenv("PATH")
	t.Setenv("PATH", "/nonexistent") // only the catalog's plugins folder
	ps := List(home)
	if len(ps) != 1 || ps[0].Name != "hello" {
		t.Fatalf("%+v", ps)
	}
	if _, ok := Find(home, "../hello"); ok {
		t.Fatal("paths are not plugin names")
	}
	t.Setenv("PATH", path) // hooks use normal tools
	out := filepath.Join(home, "got.json")
	hook := filepath.Join(home, "hooks", "scan-done")
	os.MkdirAll(hook, 0o755)
	os.WriteFile(filepath.Join(hook, "10-save"), []byte("#!/bin/sh\ncat > "+out+"\necho saved\n"), 0o755)
	os.WriteFile(filepath.Join(hook, "20-fail"), []byte("#!/bin/sh\necho broken >&2\nexit 3\n"), 0o755)
	rs := Fire(home, "1.0", "scan-done", map[string]any{"drive": "Weddings"})
	if len(rs) != 2 || !rs[0].OK || rs[0].Output != "saved" || rs[1].OK || rs[1].Output != "broken" {
		t.Fatalf("%+v", rs)
	}
	b, _ := os.ReadFile(out)
	if !strings.Contains(string(b), `"event":"scan-done"`) || !strings.Contains(string(b), `"drive":"Weddings"`) {
		t.Fatalf("payload %s", b)
	}
	if log, _ := os.ReadFile(filepath.Join(home, "hooks.log")); !strings.Contains(string(log), "20-fail FAILED") {
		t.Fatal("hook failures are logged")
	}
	if Fire(home, "1.0", "offload-done", nil) != nil {
		t.Fatal("no hooks, no results")
	}
}
