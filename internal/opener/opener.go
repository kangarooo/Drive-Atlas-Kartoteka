// Package opener opens files and folders in the user's usual applications.
package opener

import (
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"os/exec"
	"runtime"
)

// Open opens path with the default application for its type.
func Open(path string) error {
	return command(path).Start()
}

// Reveal opens the folder containing path in the system file manager
// (selecting the file where the OS supports it).
func Reveal(path, dir string) error {
	switch runtime.GOOS {
	case "darwin":
		return hidecmd.Command("open", "-R", path).Start()
	case "windows":
		return hidecmd.Command("explorer", "/select,", path).Start()
	default:
		return command(dir).Start()
	}
}

// OpenWith opens path with a specific application (e.g. "darktable",
// "Adobe Lightroom Classic").
func OpenWith(app, path string) error {
	switch runtime.GOOS {
	case "darwin":
		return hidecmd.Command("open", "-a", app, path).Start()
	default:
		return hidecmd.Command(app, path).Start()
	}
}

func command(path string) *exec.Cmd {
	switch runtime.GOOS {
	case "darwin":
		return hidecmd.Command("open", path)
	case "windows":
		// rundll32 opens files and links without flashing a console window.
		return hidecmd.Command("rundll32", "url.dll,FileProtocolHandler", path)
	default:
		return hidecmd.Command("xdg-open", path)
	}
}
