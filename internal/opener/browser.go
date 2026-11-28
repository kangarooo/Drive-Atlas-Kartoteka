package opener

import (
	"errors"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// OpenURL opens a web address in the user's browser. Unlike Open it waits
// to see whether the launcher failed, and on Linux tries the common
// launchers and browsers one after another. It returns an error only when
// nothing could be started.
func OpenURL(url string) error {
	var cands [][]string
	switch runtime.GOOS {
	case "darwin":
		cands = [][]string{{"open", url}}
	case "windows":
		cands = [][]string{{"rundll32", "url.dll,FileProtocolHandler", url}}
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("no graphical desktop found (DISPLAY/WAYLAND_DISPLAY are not set)")
		}
		if b := os.Getenv("BROWSER"); b != "" {
			for _, part := range strings.Split(b, ":") {
				if part != "" {
					cands = append(cands, []string{part, url})
				}
			}
		}
		cands = append(cands,
			[]string{"xdg-open", url},
			[]string{"gio", "open", url},
			[]string{"sensible-browser", url},
			[]string{"x-www-browser", url},
			[]string{"firefox", url},
			[]string{"google-chrome", url},
			[]string{"chromium", url},
			[]string{"chromium-browser", url},
			[]string{"brave-browser", url},
			[]string{"microsoft-edge", url},
		)
	}
	var lastErr error
	for _, c := range cands {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		if err := startAndCheck(c); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("no browser or xdg-open found")
	}
	return lastErr
}

// startAndCheck starts a launcher and waits up to 4 seconds: launchers like
// xdg-open exit quickly with an error code when they fail, while a browser
// started directly keeps running (which counts as success).
func startAndCheck(args []string) error {
	cmd := hidecmd.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return errors.New(args[0] + ": " + err.Error())
		}
		return nil
	case <-time.After(4 * time.Second):
		return nil
	}
}
