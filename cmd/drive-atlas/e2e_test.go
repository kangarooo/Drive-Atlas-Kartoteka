package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// capture runs a drive-atlas command in-process and returns what it printed.
func capture(t *testing.T, args ...string) string {
	t.Helper()
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		var b bytes.Buffer
		io.Copy(&b, r)
		done <- b.String()
	}()
	err := run(args)
	w.Close()
	os.Stdout = old
	out := <-done
	if err != nil {
		t.Fatalf("drive-atlas %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func put(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setHome(t *testing.T, dir string) {
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir) // Windows
}

// TestEndToEnd runs the real commands on this operating system: a home
// folder with the app-data places of this OS, the reinstall check, backups
// in three formats, the backup explorer and restores.
func TestEndToEnd(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	other := filepath.Join(root, "other") // a second "home" holding the backup drive
	t.Setenv("DRIVE_ATLAS_HOME", filepath.Join(root, "catalog"))
	t.Setenv("DRIVE_ATLAS_BACKUP_PASSWORD", "end to end password")
	t.Setenv("NO_COLOR", "1")

	put(t, filepath.Join(home, "Documents", "thesis.txt"), "my thesis")
	put(t, filepath.Join(home, ".ssh", "id_ed25519"), "key")
	var appFile, cacheFile string
	switch runtime.GOOS {
	case "windows":
		appFile = filepath.Join(home, "AppData", "Roaming", "obs-studio", "basic", "scenes", "Main.json")
		put(t, filepath.Join(home, "AppData", "Local", "Google", "Chrome", "User Data", "Default", "Bookmarks"), "{}")
		cacheFile = filepath.Join(home, "AppData", "Local", "Google", "Chrome", "User Data", "Default", "Cache", "Cache_Data", "f_000001")
		put(t, filepath.Join(home, "AppData", "Local", "Packages", "Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe", "LocalState", "plum.sqlite"), "notes")
		put(t, filepath.Join(home, "Documents", "Adobe", "Premiere Pro", "24.0", "Profile-x", "Win", "keys.kys"), "k")
	case "darwin":
		appFile = filepath.Join(home, "Library", "Application Support", "obs-studio", "basic", "scenes", "Main.json")
		put(t, filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "Default", "Bookmarks"), "{}")
		cacheFile = filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "Default", "Cache", "Cache_Data", "f_000001")
	default:
		appFile = filepath.Join(home, ".config", "obs-studio", "basic", "scenes", "Main.json")
		put(t, filepath.Join(home, ".mozilla", "firefox", "ab.default", "places.sqlite"), "bm")
		cacheFile = filepath.Join(home, ".mozilla", "firefox", "ab.default", "cache2", "entry")
	}
	put(t, appFile, `{"scenes":[]}`)
	put(t, cacheFile, strings.Repeat("c", 4096))

	// The backup drive: a folder of "another" home, so it isn't inside this one.
	setHome(t, other)
	if err := os.MkdirAll(filepath.Join(other, "BackupDrive"), 0o755); err != nil {
		t.Fatal(err)
	}
	capture(t, "add", filepath.Join(other, "BackupDrive"), "--label", "Backup Drive", "--no-scan")

	setHome(t, home)
	capture(t, "add", "~", "--thumbs", "none")
	check := capture(t, "reinstall", "check", "--all")
	for _, want := range []string{"OBS Studio scenes", "SSH keys", "System folders", "Clonezilla"} {
		if !strings.Contains(check, want) {
			t.Errorf("reinstall check doesn't mention %q:\n%s", want, check)
		}
	}
	if runtime.GOOS == "windows" {
		for _, want := range []string{"Sticky Notes", "Adobe Premiere Pro", "Google Chrome profile", "AppData/Roaming"} {
			if !strings.Contains(check, want) {
				t.Errorf("windows check doesn't mention %q", want)
			}
		}
	}

	for _, format := range []string{"folder", "tar.gz", "encrypted"} {
		capture(t, "reinstall", "backup", "--all", "--to", "Backup Drive:R-"+format, "--format", format)
		matches, _ := filepath.Glob(filepath.Join(other, "BackupDrive", "R-"+format, "*"))
		var backup string
		for _, m := range matches {
			if !strings.HasPrefix(filepath.Base(m), "README") {
				backup = m
			}
		}
		if backup == "" {
			t.Fatalf("%s: no backup made: %v", format, matches)
		}
		ls := capture(t, "backup", "ls", backup)
		if !strings.Contains(ls, "Documents") {
			t.Errorf("%s: explorer doesn't show Documents:\n%s", format, ls)
		}
		dst := filepath.Join(root, "restored-"+format)
		capture(t, "reinstall", "restore", backup, "--to", dst)
		rel, _ := filepath.Rel(home, appFile)
		if b, err := os.ReadFile(filepath.Join(dst, rel)); err != nil || string(b) != `{"scenes":[]}` {
			t.Errorf("%s: app data not restored to the same place (%s): %v", format, rel, err)
		}
		crel, _ := filepath.Rel(home, cacheFile)
		if _, err := os.Stat(filepath.Join(dst, crel)); err == nil {
			t.Errorf("%s: a browser cache was backed up", format)
		}
		if b, _ := os.ReadFile(filepath.Join(dst, "Documents", "thesis.txt")); string(b) != "my thesis" {
			t.Errorf("%s: document not restored", format)
		}
	}

	// Online backup with a real rclone, when CI installed it.
	if _, err := exec.LookPath("rclone"); err == nil && os.Getenv("CI") != "" {
		cloud := filepath.Join(root, "cloud")
		capture(t, "reinstall", "backup", "--all", "--rclone", ":local:"+filepath.ToSlash(cloud))
		got, _ := filepath.Glob(filepath.Join(cloud, "*.drive-atlas-backup"))
		if len(got) != 1 {
			t.Fatalf("rclone upload: %v", got)
		}
		dst := filepath.Join(root, "restored-cloud")
		capture(t, "reinstall", "restore", got[0], "--to", dst)
		if b, _ := os.ReadFile(filepath.Join(dst, "Documents", "thesis.txt")); string(b) != "my thesis" {
			t.Error("restore from the rclone upload failed")
		}
		t.Log("real rclone upload and restore ok")
	}
}
