package main

import (
	"fmt"
	"os"
	"strings"
)

// WebKitGTK runs its web content in a bubblewrap sandbox, which needs
// unprivileged user namespaces. Ubuntu 24.04 and newer (Kubuntu too) only
// allow those to programs with an AppArmor profile – the .deb installs one
// (/etc/apparmor.d/drive-atlas-window). Without it the window would crash at
// start, so the sandbox is switched off instead: the window only ever shows
// Drive Atlas's own built-in pages (web links open in the normal browser).
func init() {
	if os.Getenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS") != "" {
		return
	}
	b, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	if err != nil || strings.TrimSpace(string(b)) != "1" {
		return // user namespaces are allowed: the sandbox works
	}
	if label, err := os.ReadFile("/proc/self/attr/current"); err == nil && strings.HasPrefix(string(label), "drive-atlas-window") {
		return // running under our AppArmor profile, which allows them
	}
	os.Setenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS", "1")
	fmt.Fprintln(os.Stderr, "Drive Atlas: no AppArmor profile for the window (install the .deb to add one) – WebKit's sandbox is off; the window shows only Drive Atlas's own pages.")
}
