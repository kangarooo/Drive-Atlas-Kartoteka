package hidecmd

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

var getConsoleWindow = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow")

// hasConsole reports whether Drive Atlas runs in a console (the terminal
// version); then child programs share it and nothing needs hiding.
func hasConsole() bool {
	if getConsoleWindow.Find() != nil {
		return false
	}
	h, _, _ := getConsoleWindow.Call()
	return h != 0
}

func hide(c *exec.Cmd) {
	if hasConsole() {
		return
	}
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.HideWindow = true
	c.SysProcAttr.CreationFlags |= createNoWindow
}
