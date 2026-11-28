package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
)

// windowAppPath finds the window app (drive-atlas-window), installed next
// to this program or on the PATH.
func windowAppPath() string {
	name := "drive-atlas-window"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		for _, p := range []string{filepath.Join(filepath.Dir(exe), name), "/usr/lib/drive-atlas/" + name} {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

// startWindowApp starts the window app and reports whether it is running.
// On a system without the needed web view (an old Linux without WebKitGTK
// 6.0) it exits at once, and the caller falls back to the browser.
func startWindowApp() bool {
	if os.Getenv("DRIVE_ATLAS_BROWSER") != "" {
		return false
	}
	p := windowAppPath()
	if p == "" {
		return false
	}
	c := hidecmd.Command(p)
	c.Env = os.Environ()
	if err := c.Start(); err != nil {
		return false
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		// Ended within two seconds: either it handed over to an open window
		// (exit 0) or it could not start.
		return err == nil
	case <-time.After(2 * time.Second):
		return true
	}
}
