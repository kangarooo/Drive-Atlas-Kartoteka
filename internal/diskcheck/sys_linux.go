package diskcheck

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
)

func systemChecks(v drives.Volume) []Item {
	var out []Item
	if b, err := os.ReadFile("/proc/mounts"); err == nil {
		if it, ok := ReadOnlyFromMounts(string(b), v.MountPoint, v.FSType); ok {
			out = append(out, it)
		}
	}
	if v.Device == "" {
		return out
	}
	name := filepath.Base(wholeDisk(v.Device))
	if it, ok := usbLink(name); ok {
		out = append(out, it)
	}
	if it, ok := kernelErrors(name); ok {
		out = append(out, it)
	}
	return out
}

// ReadOnlyFromMounts finds the mount in /proc/mounts and warns when the
// system mounted it read-only – usually because it found errors.
func ReadOnlyFromMounts(mounts, mountPoint, fsType string) (Item, bool) {
	for _, l := range strings.Split(mounts, "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || strings.ReplaceAll(f[1], `\040`, " ") != mountPoint {
			continue
		}
		for _, o := range strings.Split(f[3], ",") {
			if o == "ro" {
				fix := "check it with fsck (or GNOME Disks → Repair)"
				if strings.Contains(f[2], "ntfs") || strings.Contains(strings.ToLower(fsType), "ntfs") {
					fix = "it was not ejected on Windows, or has errors: on Windows run  chkdsk /f  on it"
				} else if strings.Contains(f[2], "fat") {
					fix = "check it with fsck.vfat / fsck.exfat, or on Windows with chkdsk"
				}
				return Item{ID: "mount", Name: "Mounted", Level: Warn, Text: "read-only – usually the system found errors on it; " + fix}, true
			}
		}
		return Item{ID: "mount", Name: "Mounted", Level: OK, Text: "read and write (" + f[2] + ")"}, true
	}
	return Item{}, false
}

// usbLink says how fast the drive's connection is, and whether it spins.
func usbLink(disk string) (Item, bool) {
	sys, err := filepath.EvalSymlinks(filepath.Join("/sys/block", disk))
	if err != nil {
		return Item{}, false
	}
	kind := ""
	if b, err := os.ReadFile(filepath.Join(sys, "queue/rotational")); err == nil {
		if strings.TrimSpace(string(b)) == "1" {
			kind = "spinning hard drive"
		} else {
			kind = "SSD or flash"
		}
	}
	for dir := sys; dir != "/" && dir != "."; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "idVendor")); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "speed"))
		if err != nil {
			break
		}
		mbit, _ := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
		return USBItem(mbit, kind), true
	}
	if kind != "" {
		return Item{ID: "link", Name: "Connection", Level: OK, Text: kind + ", connected inside or over Thunderbolt/SATA/NVMe"}, true
	}
	return Item{}, false
}

// USBItem explains a USB link speed in Mbit/s.
func USBItem(mbit float64, kind string) Item {
	it := Item{ID: "link", Name: "Connection", Level: OK}
	name := map[float64]string{1.5: "USB 1 (1.5 Mbit/s)", 12: "USB 1 (12 Mbit/s)", 480: "USB 2 (480 Mbit/s)", 5000: "USB 3 (5 Gbit/s)",
		10000: "USB 3.1/3.2 (10 Gbit/s)", 20000: "USB 3.2 2×2 (20 Gbit/s)", 40000: "USB4 / Thunderbolt (40 Gbit/s)"}[mbit]
	if name == "" {
		name = fmt.Sprintf("USB at %.0f Mbit/s", mbit)
	}
	it.Text = name
	if kind != "" {
		it.Text = kind + " over " + name
	}
	if mbit <= 480 {
		it.Level = Info
		it.Text += " – at most about 40 MB/s: a USB 3 port (often blue) and a USB 3 cable can be up to 10× faster"
	}
	return it
}

// kernelErrors counts disk errors the system logged for this disk in the
// last week (needs permission to read the journal; skipped otherwise).
func kernelErrors(disk string) (Item, bool) {
	out, err := run(15*time.Second, "journalctl", "-k", "-q", "--no-pager", "-o", "cat", "--since", "-7d")
	if err != nil || len(out) == 0 {
		return Item{}, false
	}
	return KernelErrorItem(string(out), disk), true
}

// KernelErrorItem counts I/O errors and resets for one disk in kernel log text.
func KernelErrorItem(log, disk string) Item {
	ioErr, resets := 0, 0
	for _, l := range strings.Split(log, "\n") {
		if !strings.Contains(l, disk) && !strings.Contains(l, "dev "+disk) {
			continue
		}
		low := strings.ToLower(l)
		switch {
		case strings.Contains(low, "i/o error") || strings.Contains(low, "medium error") || strings.Contains(low, "unrecovered read error") ||
			strings.Contains(low, "failed command") || strings.Contains(low, "uncorrectable"):
			ioErr++
		case strings.Contains(low, "reset") && strings.Contains(low, "usb"):
			resets++
		}
	}
	switch {
	case ioErr > 0:
		return Item{ID: "kernel", Name: "System error log", Level: Warn, Text: fmt.Sprintf("%d read/write errors for %s in the last 7 days – back it up and check the cable", ioErr, disk)}
	case resets > 3:
		return Item{ID: "kernel", Name: "System error log", Level: Info, Text: fmt.Sprintf("the USB connection was reset %d times this week – a loose cable, a weak port or not enough power", resets)}
	}
	return Item{ID: "kernel", Name: "System error log", Level: OK, Text: "no disk errors logged in the last 7 days"}
}
