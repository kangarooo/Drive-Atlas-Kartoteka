package protect

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/apps"
)

// SysFile is a system setting outside the home folder that a reinstall
// replaces: software sources, mounts, services, config files you changed.
type SysFile struct {
	Path     string `json:"path"`
	Why      string `json:"why"`
	Size     int64  `json:"size"`
	Readable bool   `json:"readable"`          // false: copy it with sudo
	Changed  bool   `json:"changed,omitempty"` // a package's config file edited since it was installed
}

// systemPlaces are Linux settings worth keeping, as globs.
var systemPlaces = []struct{ glob, why string }{
	{"/etc/apt/sources.list", "software sources"},
	{"/etc/apt/sources.list.d/*", "added software sources (PPAs, Docker, Chrome, VS Code…)"},
	{"/etc/apt/keyrings/*", "keys of added software sources"},
	{"/etc/apt/trusted.gpg.d/*", "keys of added software sources"},
	{"/etc/apt/preferences.d/*", "package pinning"},
	{"/etc/yum.repos.d/*", "software sources"},
	{"/etc/pacman.conf", "software sources"},
	{"/etc/fstab", "drives mounted at start-up"},
	{"/etc/crypttab", "encrypted drives"},
	{"/etc/hosts", "names of computers on your network"},
	{"/etc/hostname", "this computer's name"},
	{"/etc/environment", "system-wide settings"},
	{"/etc/default/grub", "start-up menu settings"},
	{"/etc/docker/daemon.json", "Docker engine settings"},
	{"/etc/containers/registries.conf", "Podman registries"},
	{"/etc/rancher/k3s/config.yaml", "k3s settings"},
	{"/etc/systemd/system/*.service", "services you added"},
	{"/etc/systemd/system/*.timer", "timers you added"},
	{"/etc/NetworkManager/system-connections/*", "Wi-Fi and VPN connections (passwords)"},
	{"/etc/wireguard/*", "WireGuard VPN"},
	{"/etc/samba/smb.conf", "shared folders"},
	{"/etc/exports", "NFS shares"},
	{"/etc/ssh/sshd_config", "SSH server"},
	{"/etc/sudoers.d/*", "sudo rules"},
	{"/etc/X11/xorg.conf.d/*", "display and input settings"},
	{"/etc/udev/rules.d/*", "device rules you added"},
	{"/etc/modprobe.d/*", "driver options"},
	{"/etc/sysctl.d/*", "kernel settings"},
	{"/var/spool/cron/crontabs/*", "scheduled tasks"},
}

// SystemConfig lists the system settings on this computer (Linux only),
// with the config files of installed packages that have been changed.
func SystemConfig(goos string) []SysFile {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "linux" || runtime.GOOS != "linux" {
		return nil
	}
	seen := map[string]bool{}
	var out []SysFile
	add := func(p, why string, changed bool) {
		if seen[p] {
			return
		}
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return
		}
		seen[p] = true
		f := SysFile{Path: p, Why: why, Size: fi.Size(), Changed: changed}
		if r, err := os.Open(p); err == nil {
			f.Readable = true
			r.Close()
		}
		out = append(out, f)
	}
	for _, sp := range systemPlaces {
		ms, _ := filepath.Glob(sp.glob)
		for _, m := range ms {
			add(m, sp.why, false)
		}
	}
	for _, p := range changedConffiles() {
		add(p, "a program's settings you changed", true)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// changedConffiles finds the config files of Debian/Ubuntu packages whose
// content differs from the one the package installed.
func changedConffiles() []string {
	if _, err := exec.LookPath("dpkg-query"); err != nil {
		return nil
	}
	out, err := hidecmd.Command("dpkg-query", "-W", "-f", "${Conffiles}\n").Output()
	if err != nil {
		return nil
	}
	return ParseConffiles(out, func(p string) (string, bool) {
		f, err := os.Open(p)
		if err != nil {
			return "", false
		}
		defer f.Close()
		h := md5.New()
		if _, err := io.Copy(h, f); err != nil {
			return "", false
		}
		return hex.EncodeToString(h.Sum(nil)), true
	})
}

// ParseConffiles reads dpkg's " /etc/x md5 [obsolete]" lines and returns the
// files whose sum differs; sum gives a file's md5 (false when unreadable).
func ParseConffiles(out []byte, sum func(string) (string, bool)) []string {
	var changed []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || !strings.HasPrefix(f[0], "/") || len(f) > 2 && f[2] == "obsolete" || f[1] == "newconffile" {
			continue
		}
		if got, ok := sum(f[0]); ok && got != f[1] {
			changed = append(changed, f[0])
		}
	}
	return changed
}

// writeSystemFiles copies the readable system settings into
// <base>/system-config and writes the scripts next to the backup.
func writeSystemFiles(base string, u Unique) []string {
	var errs []string
	for _, f := range u.System {
		if !f.Readable {
			continue
		}
		if err := copyPlain(f.Path, filepath.Join(base, "system-config", filepath.FromSlash(strings.TrimPrefix(f.Path, "/")))); err != nil {
			errs = append(errs, f.Path+": "+err.Error())
		}
	}
	if s := sudoCopyScript(u.System); s != "" {
		_ = os.WriteFile(filepath.Join(base, "copy-system-settings-with-sudo.sh"), []byte(s), 0o755)
	}
	before, after := apps.Scripts(u.Apps)
	if before != "" {
		_ = os.WriteFile(filepath.Join(base, "save-before-reinstall.sh"), []byte(before), 0o755)
	}
	if after != "" {
		_ = os.WriteFile(filepath.Join(base, "reinstall-apps.sh"), []byte(after), 0o755)
	}
	return errs
}

func copyPlain(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// sudoCopyScript copies the settings only root can read (Wi-Fi passwords,
// crontabs) next to the script.
func sudoCopyScript(fs []SysFile) string {
	var b strings.Builder
	for _, f := range fs {
		if !f.Readable {
			rel := "system-config" + f.Path
			b.WriteString("sudo install -D -m 600 " + shq(f.Path) + " " + shq(rel) + " && sudo chown \"$(id -u):$(id -g)\" " + shq(rel) + "   # " + f.Why + "\n")
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "#!/bin/sh\n# Made by Drive Atlas on " + time.Now().Format("2006-01-02") + ".\n" +
		"# Run in this backup folder BEFORE reinstalling: copies the system settings only root can read.\ncd \"$(dirname \"$0\")\" || exit 1\n" + b.String()
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// SystemText lists the system settings for the checklist.
func SystemText(fs []SysFile) string {
	if len(fs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("System settings outside the home folder (in system-config/):\n")
	for _, f := range fs {
		mark := "✓"
		if !f.Readable {
			mark = "!"
		}
		ch := ""
		if f.Changed {
			ch = " (changed by you)"
		}
		b.WriteString("  " + mark + " " + f.Path + " – " + f.Why + ch + "\n")
	}
	b.WriteString("  ! = only root can read it: run copy-system-settings-with-sudo.sh in the backup folder.\n")
	b.WriteString("  Don't copy these back blindly onto the new system: compare and take over what you need.\n")
	return b.String()
}
