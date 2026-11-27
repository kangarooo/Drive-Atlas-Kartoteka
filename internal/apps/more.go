package apps

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// extraBin are places with programs that are often not on the PATH of a
// program started from the desktop.
func extraBin() []string {
	home, _ := os.UserHomeDir()
	return []string{"/home/linuxbrew/.linuxbrew/bin", filepath.Join(home, ".linuxbrew/bin"), "/opt/homebrew/bin", "/usr/local/bin",
		filepath.Join(home, ".local/bin"), filepath.Join(home, ".cargo/bin"), filepath.Join(home, ".nix-profile/bin"),
		"/nix/var/nix/profiles/default/bin", "/snap/bin", "/usr/sbin"}
}

func isExec(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0)
}

// jsonLines reads output that is either one JSON array or one JSON object
// per line (docker and podman write either, depending on version).
func jsonLines(out []byte) []map[string]any {
	out = bytes.TrimSpace(out)
	var list []map[string]any
	if len(out) > 0 && out[0] == '[' {
		_ = json.Unmarshal(out, &list)
		return list
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			list = append(list, m)
		}
	}
	return list
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case []any:
			var parts []string
			for _, x := range v {
				if s, ok := x.(string); ok {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, ", ")
			}
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return ""
}

// ---------- Nix ----------

func nixApps() []App {
	if out, ok := run("nix", "profile", "list", "--json"); ok {
		if as := ParseNixProfile(out); len(as) > 0 {
			return as
		}
	}
	if out, ok := run("nix-env", "-q", "--json"); ok {
		return ParseNixEnv(out)
	}
	return nil
}

// ParseNixProfile reads `nix profile list --json` (elements as a map or a list).
func ParseNixProfile(out []byte) []App {
	var r struct {
		Elements json.RawMessage `json:"elements"`
	}
	if json.Unmarshal(out, &r) != nil {
		return nil
	}
	type el struct {
		AttrPath   string   `json:"attrPath"`
		URL        string   `json:"url"`
		StorePaths []string `json:"storePaths"`
	}
	byName := map[string]el{}
	var list []el
	if json.Unmarshal(r.Elements, &byName) != nil {
		_ = json.Unmarshal(r.Elements, &list)
		for i, e := range list {
			byName[strconv.Itoa(i)+":"+e.AttrPath] = e
		}
	}
	var apps []App
	for name, e := range byName {
		if i := strings.Index(name, ":"); i >= 0 && list != nil {
			name = name[i+1:]
		}
		if name == "" {
			name = e.AttrPath
		}
		short := name
		if i := strings.LastIndex(short, "."); i >= 0 {
			short = short[i+1:]
		}
		a := App{Name: short, ID: e.AttrPath, Source: "nix", Reinstall: "nix profile install nixpkgs#" + short}
		if len(e.StorePaths) > 0 {
			a.Location = e.StorePaths[0]
			if i := strings.Index(filepath.Base(a.Location), "-"); i > 0 {
				nv := filepath.Base(a.Location)[i+1:]
				if j := strings.LastIndex(nv, "-"); j > 0 {
					a.Version = nv[j+1:]
				}
			}
			a.Installed, a.DateKind = fileTime(a.Location)
		}
		apps = append(apps, a)
	}
	return apps
}

// ParseNixEnv reads `nix-env -q --json`.
func ParseNixEnv(out []byte) []App {
	var m map[string]struct {
		Name    string `json:"name"`
		Pname   string `json:"pname"`
		Version string `json:"version"`
	}
	if json.Unmarshal(out, &m) != nil {
		return nil
	}
	var apps []App
	for _, v := range m {
		name := v.Pname
		if name == "" {
			name = v.Name
		}
		apps = append(apps, App{Name: name, ID: name, Version: v.Version, Source: "nix", Reinstall: "nix-env -iA nixpkgs." + name})
	}
	return apps
}

// ---------- tools installed with pipx, npm, cargo ----------

func devTools() []App {
	var apps []App
	if out, ok := run("pipx", "list", "--json"); ok {
		apps = append(apps, ParsePipx(out)...)
	}
	if out, ok := run("npm", "ls", "-g", "--depth=0", "--json"); ok {
		apps = append(apps, ParseNpmGlobal(out)...)
	}
	if out, ok := run("cargo", "install", "--list"); ok {
		apps = append(apps, ParseCargoList(out)...)
	}
	return apps
}

// ParsePipx reads `pipx list --json`.
func ParsePipx(out []byte) []App {
	var r struct {
		Venvs map[string]struct {
			Metadata struct {
				MainPackage struct {
					Package        string `json:"package"`
					PackageVersion string `json:"package_version"`
				} `json:"main_package"`
			} `json:"metadata"`
		} `json:"venvs"`
	}
	if json.Unmarshal(out, &r) != nil {
		return nil
	}
	var apps []App
	for name, v := range r.Venvs {
		apps = append(apps, App{Name: name, ID: name, Version: v.Metadata.MainPackage.PackageVersion, Source: "pipx", Kind: "tool",
			Reinstall: "pipx install " + name})
	}
	return apps
}

// ParseNpmGlobal reads `npm ls -g --depth=0 --json` (npm and corepack, which
// come with Node, are left out).
func ParseNpmGlobal(out []byte) []App {
	var r struct {
		Dependencies map[string]struct {
			Version string `json:"version"`
		} `json:"dependencies"`
	}
	if json.Unmarshal(out, &r) != nil {
		return nil
	}
	var apps []App
	for name, d := range r.Dependencies {
		if name == "npm" || name == "corepack" {
			continue
		}
		apps = append(apps, App{Name: name, ID: name, Version: d.Version, Source: "npm", Kind: "tool", Reinstall: "npm install -g " + name})
	}
	return apps
}

// ParseCargoList reads `cargo install --list` ("ripgrep v14.1.0:" lines).
func ParseCargoList(out []byte) []App {
	var apps []App
	for _, l := range strings.Split(string(out), "\n") {
		if l == "" || l[0] == ' ' || !strings.HasSuffix(l, ":") {
			continue
		}
		f := strings.Fields(strings.TrimSuffix(l, ":"))
		if len(f) < 2 {
			continue
		}
		apps = append(apps, App{Name: f[0], ID: f[0], Version: strings.TrimPrefix(f[1], "v"), Source: "cargo", Kind: "tool",
			Reinstall: "cargo install " + f[0]})
	}
	return apps
}

// ---------- containers: Docker, Podman, Distrobox/Toolbox ----------

func containerApps() []App {
	var apps []App
	for _, tool := range []string{"docker", "podman"} {
		if out, ok := run(tool, "ps", "-a", "--format", "{{json .}}"); ok {
			apps = append(apps, ParseContainers(tool, out)...)
		}
		if out, ok := run(tool, "volume", "ls", "--format", "{{json .}}"); ok {
			apps = append(apps, ParseVolumes(tool, out)...)
		}
		if out, ok := run(tool, "images", "--format", "{{json .}}"); ok {
			apps = append(apps, ParseImages(tool, out)...)
		}
	}
	return apps
}

// ParseContainers reads `docker ps -a --format '{{json .}}'` (or podman's).
func ParseContainers(tool string, out []byte) []App {
	var apps []App
	for _, m := range jsonLines(out) {
		name := strings.TrimPrefix(str(m, "Names", "Name"), "/")
		if name == "" {
			continue
		}
		a := App{Name: name, ID: str(m, "ID", "Id"), Version: str(m, "Image"), Source: tool, Kind: "container",
			Note: str(m, "Status", "State") + " – a container is made again from its image; its data lives in volumes or bind folders"}
		if lb := str(m, "Labels"); strings.Contains(lb, "com.docker.compose.project.working_dir=") {
			dir := lb[strings.Index(lb, "com.docker.compose.project.working_dir=")+len("com.docker.compose.project.working_dir="):]
			if i := strings.Index(dir, ","); i >= 0 {
				dir = dir[:i]
			}
			a.Location = dir
			a.Reinstall = "cd " + quote(dir) + " && " + tool + " compose up -d"
			a.Note += "; started by docker compose in " + dir
		}
		if t, err := time.Parse("2006-01-02 15:04:05 -0700 MST", str(m, "CreatedAt")); err == nil {
			a.Installed, a.DateKind = t, "installed"
		} else if sec, err := strconv.ParseInt(str(m, "Created"), 10, 64); err == nil && sec > 0 {
			a.Installed, a.DateKind = time.Unix(sec, 0), "installed"
		}
		apps = append(apps, a)
	}
	return apps
}

// ParseVolumes reads `docker volume ls --format '{{json .}}'`. A volume
// holds real data (databases, uploads) outside the home folder, so it gets
// an export command.
func ParseVolumes(tool string, out []byte) []App {
	var apps []App
	for _, m := range jsonLines(out) {
		name := str(m, "Name")
		if name == "" || len(name) == 64 && !strings.ContainsAny(name, "-_.") { // anonymous volumes
			continue
		}
		a := App{Name: name, ID: name, Source: tool, Kind: "volume", Location: str(m, "Mountpoint"),
			Note:      "data outside the home folder – the export command saves it as " + name + ".tar.gz",
			Reinstall: tool + " run --rm -v " + name + ":/v -v \"$PWD\":/backup alpine tar czf /backup/" + name + ".tar.gz -C /v ."}
		apps = append(apps, a)
	}
	return apps
}

// ParseImages reads `docker images --format '{{json .}}'`: they download
// again, so they are listed with the system programs.
func ParseImages(tool string, out []byte) []App {
	var apps []App
	for _, m := range jsonLines(out) {
		repo := str(m, "Repository")
		if repo == "" {
			if names := str(m, "Names"); names != "" {
				repo = strings.Split(names, ", ")[0]
			}
		}
		if repo == "" || repo == "<none>" {
			continue
		}
		tag := str(m, "Tag")
		a := App{Name: repo, Version: tag, ID: str(m, "ID", "Id"), Source: tool, Kind: "image", System: true}
		if tag != "" && tag != "<none>" {
			a.Reinstall = tool + " pull " + repo + ":" + tag
		}
		a.Size = parseHumanSize(str(m, "Size"))
		if f, ok := m["Size"].(float64); ok {
			a.Size = int64(f)
		}
		apps = append(apps, a)
	}
	return apps
}

func distroboxes() []App {
	out, ok := run("distrobox", "list", "--no-color")
	if !ok {
		return nil
	}
	return ParseDistrobox(out)
}

// ParseDistrobox reads `distrobox list` ("ID | NAME | STATUS | IMAGE").
func ParseDistrobox(out []byte) []App {
	var apps []App
	for i, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "|")
		if i == 0 || len(f) < 4 {
			continue
		}
		name, image := strings.TrimSpace(f[1]), strings.TrimSpace(f[3])
		apps = append(apps, App{Name: name, ID: strings.TrimSpace(f[0]), Version: image, Source: "distrobox", Kind: "container",
			Note:      "shares your home folder; programs installed inside it are lost with the container",
			Reinstall: "distrobox create --name " + name + " --image " + image})
	}
	return apps
}

// ---------- Kubernetes ----------

func clusters() []App {
	var apps []App
	if out, ok := run("kubectl", "config", "get-contexts", "-o", "name"); ok {
		for _, c := range strings.Fields(string(out)) {
			apps = append(apps, App{Name: c, ID: c, Source: "kubernetes", Kind: "cluster",
				Note: "the connection is in ~/.kube/config; workloads live in the cluster (export them with kubectl or keep your manifests / Helm charts)"})
		}
	}
	if out, ok := run("kind", "get", "clusters"); ok {
		for _, c := range strings.Fields(string(out)) {
			if c == "No" {
				break
			}
			apps = append(apps, App{Name: "kind-" + c, ID: c, Source: "kind", Kind: "cluster", Reinstall: "kind create cluster --name " + c,
				Note: "a kind cluster runs in Docker and is lost with it – keep your manifests"})
		}
	}
	if out, ok := run("minikube", "profile", "list", "-o", "json"); ok {
		var r struct {
			Valid []struct {
				Name string `json:"Name"`
			} `json:"valid"`
		}
		if json.Unmarshal(out, &r) == nil {
			for _, p := range r.Valid {
				apps = append(apps, App{Name: "minikube " + p.Name, ID: p.Name, Source: "minikube", Kind: "cluster",
					Reinstall: "minikube start -p " + p.Name, Note: "settings in ~/.minikube/profiles; the cluster's disk is not kept"})
			}
		}
	}
	for _, f := range []struct{ path, name, note string }{
		{"/etc/rancher/k3s/k3s.yaml", "k3s", "k3s runs as a system service: copy /etc/rancher/k3s and /var/lib/rancher/k3s/server (with sudo), or k3s etcd-snapshot save"},
		{"/var/snap/microk8s/current/credentials/client.config", "microk8s", "microk8s: sudo microk8s dbctl backup, or keep your manifests"},
	} {
		if _, err := os.Stat(f.path); err == nil {
			apps = append(apps, App{Name: f.name, ID: f.name, Source: f.name, Kind: "cluster", Location: f.path, Note: f.note})
		}
	}
	return apps
}

// ---------- virtual machines and system containers ----------

func virtualMachines() []App {
	var apps []App
	for _, uri := range []string{"qemu:///session", "qemu:///system"} {
		if out, ok := run("virsh", "-c", uri, "list", "--all", "--name"); ok {
			for _, n := range strings.Fields(string(out)) {
				a := App{Name: n, ID: n, Source: "libvirt", Kind: "vm",
					Note: "virt-manager / GNOME Boxes. Save the definition (virsh dumpxml) and the disk image"}
				if uri == "qemu:///system" {
					a.Note += " – the disk is in /var/lib/libvirt/images: copy it with sudo"
					a.Location = "/var/lib/libvirt/images"
				}
				a.Reinstall = "virsh -c " + uri + " dumpxml " + n + " > " + n + ".xml"
				apps = append(apps, a)
			}
		}
	}
	if out, ok := run("VBoxManage", "list", "vms"); ok {
		apps = append(apps, ParseVBoxList(out)...)
	}
	for _, tool := range []string{"incus", "lxc"} {
		if out, ok := run(tool, "list", "--format", "json"); ok {
			for _, m := range jsonLines(out) {
				n := str(m, "name")
				if n == "" {
					continue
				}
				apps = append(apps, App{Name: n, ID: n, Source: tool, Kind: "vm", Version: str(m, "type"),
					Note:      str(m, "status") + " – " + tool + " instance; export it to a file with the command",
					Reinstall: tool + " export " + n + " " + n + ".tar.gz"})
			}
			break
		}
	}
	if out, ok := run("multipass", "list", "--format", "json"); ok {
		var r struct {
			List []struct {
				Name, Release, State string
			} `json:"list"`
		}
		if json.Unmarshal(out, &r) == nil {
			for _, v := range r.List {
				apps = append(apps, App{Name: v.Name, ID: v.Name, Source: "multipass", Kind: "vm", Version: v.Release,
					Note: v.State + " – multipass VM; copy files out with multipass transfer"})
			}
		}
	}
	return apps
}

// ParseVBoxList reads `VBoxManage list vms` (`"Name" {uuid}`).
func ParseVBoxList(out []byte) []App {
	var apps []App
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "\"") {
			continue
		}
		end := strings.LastIndex(l, "\"")
		if end <= 0 {
			continue
		}
		name := l[1:end]
		apps = append(apps, App{Name: name, ID: strings.Trim(strings.TrimSpace(l[end+1:]), "{}"), Source: "virtualbox", Kind: "vm",
			Note:      "its folder in ~/VirtualBox VMs holds the disk – large; export it as an appliance to move it",
			Reinstall: "VBoxManage export " + quote(name) + " -o " + quote(name+".ova")})
	}
	return apps
}

func quote(s string) string {
	if strings.ContainsAny(s, " '\"$&;|<>()") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// ---------- scripts that save and install everything again ----------

// Scripts returns two shell scripts: one to run before the reinstall, which
// exports container volumes and virtual machines, and one to run after it,
// which installs the person's programs again, grouped by where they came from.
func Scripts(as []App) (before, after string) {
	pre, post := map[string][]string{}, map[string][]string{}
	for _, a := range as {
		if a.System || a.Reinstall == "" {
			continue
		}
		if a.Kind == "volume" || a.Kind == "vm" {
			pre[a.Source] = append(pre[a.Source], a.Reinstall)
		} else {
			post[a.Source] = append(post[a.Source], a.Reinstall)
		}
	}
	head := "#!/bin/sh\n# Made by Drive Atlas on " + time.Now().Format("2006-01-02") + ".\n"
	if len(pre) > 0 {
		before = head + "# Run BEFORE reinstalling, in a folder on your backup drive: saves container volumes and\n" +
			"# virtual machines there as files. Then copy the files Drive Atlas lists as 'copy by hand'.\nset -x\n" + group(pre)
	}
	if len(post) > 0 {
		after = head + "# Run AFTER reinstalling: installs your programs again.\n" +
			"# Read it first and delete the lines you don't want. Add PPAs and other repositories first\n" +
			"# (see system-config/etc/apt in the backup).\nset -x\n" + group(post)
	}
	return before, after
}

func group(m map[string][]string) string {
	var b strings.Builder
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString("\n# " + k + "\n")
		cmds := m[k]
		sort.Strings(cmds)
		// One apt/dnf/pacman command for all packages is quicker than many.
		if prefix, ok := commonPrefix(cmds, []string{"sudo apt install ", "sudo dnf install ", "sudo pacman -S "}); ok {
			var names []string
			for _, c := range cmds {
				names = append(names, strings.TrimPrefix(c, prefix))
			}
			b.WriteString(map[string]string{"sudo apt install ": "sudo apt install -y ", "sudo dnf install ": "sudo dnf install -y ", "sudo pacman -S ": "sudo pacman -S --needed "}[prefix] + wrapNames(names) + "\n")
			continue
		}
		for _, c := range cmds {
			b.WriteString(c + "\n")
		}
	}
	return b.String()
}

func commonPrefix(cmds []string, prefixes []string) (string, bool) {
	for _, p := range prefixes {
		all := len(cmds) > 0
		for _, c := range cmds {
			if !strings.HasPrefix(c, p) {
				all = false
				break
			}
		}
		if all {
			return p, true
		}
	}
	return "", false
}

// wrapNames puts eight package names on a line, so the list is easy to edit.
func wrapNames(names []string) string {
	var b strings.Builder
	for i, n := range names {
		if i > 0 {
			if i%8 == 0 {
				b.WriteString(" \\\n    ")
			} else {
				b.WriteString(" ")
			}
		}
		b.WriteString(n)
	}
	return b.String()
}
