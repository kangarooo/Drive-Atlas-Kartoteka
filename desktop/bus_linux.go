package main

import (
	"fmt"
	"os"
	"strings"
)

// sessionBusAvailable reports whether the desktop's D-Bus session bus can be
// reached (needed for "only one window" on Linux).
func sessionBusAvailable() bool {
	if a := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" {
		if p, ok := strings.CutPrefix(a, "unix:path="); ok {
			p, _, _ = strings.Cut(p, ",")
			_, err := os.Stat(p)
			return err == nil
		}
		return true
	}
	_, err := os.Stat(fmt.Sprintf("/run/user/%d/bus", os.Getuid()))
	return err == nil
}
