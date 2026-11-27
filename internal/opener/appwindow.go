package opener

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// appBrowsers lists Chromium-based browsers that can show a page as an
// app window of its own (no tabs, no address bar), per system.
func appBrowsers() []string {
	switch runtime.GOOS {
	case "windows":
		var out []string
		for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
			if base == "" {
				continue
			}
			out = append(out,
				filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(base, `Google\Chrome\Application\chrome.exe`),
				filepath.Join(base, `BraveSoftware\Brave-Browser\Application\brave.exe`),
				filepath.Join(base, `Chromium\Application\chrome.exe`))
		}
		return out
	case "darwin":
		var out []string
		for _, app := range []string{"Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium", "Vivaldi"} {
			out = append(out, "/Applications/"+app+".app/Contents/MacOS/"+app)
			if home, err := os.UserHomeDir(); err == nil {
				out = append(out, filepath.Join(home, "Applications", app+".app", "Contents", "MacOS", app))
			}
		}
		return out
	}
	return []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "brave-browser", "microsoft-edge", "microsoft-edge-stable", "vivaldi"}
}

// FindAppBrowser returns a browser that can open an app window, or "".
func FindAppBrowser() string {
	if os.Getenv("DRIVE_ATLAS_BROWSER") == "default" {
		return ""
	}
	for _, b := range appBrowsers() {
		if filepath.IsAbs(b) {
			if st, err := os.Stat(b); err == nil && !st.IsDir() {
				return b
			}
			continue
		}
		if p, err := exec.LookPath(b); err == nil {
			return p
		}
	}
	return ""
}

// OpenAppWindow shows a page in a window of its own, like a desktop app,
// using a Chromium-based browser in app mode with a separate profile (so it
// opens as its own window and doesn't touch your browser's tabs). When no
// such browser is installed, the page opens in the default browser.
func OpenAppWindow(url string) error {
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return OpenURL(url) // reports the missing desktop
	}
	b := FindAppBrowser()
	if b == "" {
		return OpenURL(url)
	}
	profile := filepath.Join(os.TempDir(), "drive-atlas-window")
	if dir, err := os.UserCacheDir(); err == nil {
		profile = filepath.Join(dir, "drive-atlas", "window")
	}
	_ = os.MkdirAll(profile, 0o700)
	args := []string{b, "--app=" + url, "--user-data-dir=" + profile, "--window-size=1400,900",
		"--no-first-run", "--no-default-browser-check", "--disable-features=Translate"}
	if err := startAndCheck(args); err != nil {
		return OpenURL(url)
	}
	return nil
}
