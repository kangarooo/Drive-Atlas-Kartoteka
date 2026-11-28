// Package hidecmd starts other programs (PowerShell, chkntfs, smartctl, reg,
// rclone…) without flashing a console window on Windows when Drive Atlas
// itself runs as a window app. In a terminal nothing changes.
package hidecmd

import (
	"context"
	"os/exec"
)

// Command is exec.Command that never pops up a console window.
func Command(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	hide(c)
	return c
}

// CommandContext is exec.CommandContext that never pops up a console window.
func CommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	hide(c)
	return c
}
