package protect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// Shoot is a folder of photos or videos and how well it is backed up.
type Shoot struct {
	DriveID string   `json:"drive"`
	Label   string   `json:"label"`
	Folder  string   `json:"folder"`
	Files   int      `json:"files"`
	Bytes   int64    `json:"bytes"`
	Single  int      `json:"single"` // files found on no other drive
	OnlyOn  string   `json:"onlyOn"` // "only here", "partly", "backed up"
	Others  []string `json:"others"` // labels of drives holding copies
	Backup  bool     `json:"backup"` // a copy is on a drive marked as backup
	Newest  int64    `json:"newest"`
}

// StatusOptions control the backup status.
type StatusOptions struct {
	MinFiles int    // folders with fewer photos/videos are skipped (default 5)
	DriveID  string // only this drive's folders
	All      bool   // also folders that are backed up
}

func mediaFile(e catalog.Entry) bool {
	k := media.KindOf(e.Ext())
	return k == media.KindImage || k == media.KindRaw || k == media.KindVideo
}

// BackupStatus lists folders of photos and videos whose files exist on only
// one drive (or partly), so you know which shoots one dead disk would take
// with it. Files are matched across drives by content hash when known, else
// by name and size.
func BackupStatus(store *catalog.Store, opt StatusOptions) ([]Shoot, error) {
	if opt.MinFiles <= 0 {
		opt.MinFiles = 5
	}
	ds := store.Drives()
	role := map[string]string{}
	label := map[string]string{}
	where := map[string]map[string]bool{} // file key -> drives
	keyOf := func(e catalog.Entry) string {
		if e.Hash != "" {
			return "h:" + e.Hash
		}
		return fmt.Sprintf("n:%s:%d", strings.ToLower(e.Name()), e.Size)
	}
	lists := map[string][]catalog.Entry{}
	for _, d := range ds {
		role[d.ID], label[d.ID] = d.Role, d.Label
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		lists[d.ID] = es
		for _, e := range es {
			if e.IsDir || !mediaFile(e) || e.Size == 0 {
				continue
			}
			for _, k := range []string{keyOf(e), fmt.Sprintf("n:%s:%d", strings.ToLower(e.Name()), e.Size)} {
				if where[k] == nil {
					where[k] = map[string]bool{}
				}
				where[k][d.ID] = true
			}
		}
	}
	var out []Shoot
	for _, d := range ds {
		if opt.DriveID != "" && d.ID != opt.DriveID {
			continue
		}
		byDir := map[string]*Shoot{}
		others := map[string]map[string]bool{}
		for _, e := range lists[d.ID] {
			if e.IsDir || !mediaFile(e) || e.Size == 0 {
				continue
			}
			s := byDir[e.Dir()]
			if s == nil {
				s = &Shoot{DriveID: d.ID, Label: d.Label, Folder: e.Dir()}
				byDir[e.Dir()] = s
				others[e.Dir()] = map[string]bool{}
			}
			s.Files++
			s.Bytes += e.Size
			if e.ModTime > s.Newest {
				s.Newest = e.ModTime
			}
			copies := false
			for _, k := range []string{keyOf(e), fmt.Sprintf("n:%s:%d", strings.ToLower(e.Name()), e.Size)} {
				for id := range where[k] {
					if id != d.ID {
						copies = true
						others[e.Dir()][id] = true
					}
				}
			}
			if !copies {
				s.Single++
			}
		}
		for dir, s := range byDir {
			if s.Files < opt.MinFiles {
				continue
			}
			for id := range others[dir] {
				s.Others = append(s.Others, label[id])
				s.Backup = s.Backup || role[id] == "backup"
			}
			sort.Strings(s.Others)
			switch {
			case s.Single == s.Files:
				s.OnlyOn = "only here"
			case s.Single > 0:
				s.OnlyOn = "partly"
			default:
				s.OnlyOn = "backed up"
			}
			if s.OnlyOn == "backed up" && !opt.All {
				continue
			}
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := out[i].OnlyOn == "only here", out[j].OnlyOn == "only here"
		if ri != rj {
			return ri
		}
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].Folder < out[j].Folder
	})
	return out, nil
}

// ---------- drive health ----------

// Warning is something to look at about a drive.
type Warning struct {
	DriveID string `json:"drive"`
	Label   string `json:"label"`
	Level   string `json:"level"` // "info", "warn", "bad"
	Text    string `json:"text"`
}

// HealthOptions control the drive check.
type HealthOptions struct {
	Online  map[string]string // drive ID -> device (e.g. /dev/sdb1) for connected drives
	Now     time.Time
	NoSMART bool
}

// Health checks every drive: nearly full, not seen for a long time (drives
// left unplugged for years can fail to start), never or long not scanned,
// a single drive holding everything, and – for connected drives, when
// smartctl is installed – the disk's own SMART health report.
func Health(store *catalog.Store, opt HealthOptions) []Warning {
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	var out []Warning
	add := func(d catalog.Drive, level, text string) {
		out = append(out, Warning{DriveID: d.ID, Label: d.Label, Level: level, Text: text})
	}
	for _, d := range store.Drives() {
		if d.Capacity > 0 {
			used := float64(d.Capacity-d.FreeBytes) / float64(d.Capacity)
			switch {
			case d.FreeBytes > 0 && used > 0.95:
				add(d, "bad", fmt.Sprintf("%.0f%% full – drives this full slow down and leave no room to copy", used*100))
			case d.FreeBytes > 0 && used > 0.9:
				add(d, "warn", fmt.Sprintf("%.0f%% full", used*100))
			}
		}
		_, on := opt.Online[d.ID]
		if !on && !d.LastSeen.IsZero() {
			months := opt.Now.Sub(d.LastSeen).Hours() / 24 / 30
			switch {
			case months >= 24:
				add(d, "bad", fmt.Sprintf("not connected for %.0f months – plug it in to check it still starts, and to refresh its catalog", months))
			case months >= 9:
				add(d, "warn", fmt.Sprintf("not connected for %.0f months – spin it up once a year", months))
			}
		}
		if d.LastScan.IsZero() && d.Folder == "" {
			add(d, "info", "never scanned: its files aren't in the catalog yet")
		} else if !d.LastScan.IsZero() && opt.Now.Sub(d.LastScan) > 365*24*time.Hour {
			add(d, "info", "catalog older than a year; rescan when it's connected")
		}
		if dev := opt.Online[d.ID]; on && dev != "" && !opt.NoSMART && d.Folder == "" {
			if w, ok := smart(dev); ok {
				w.DriveID, w.Label = d.ID, d.Label
				out = append(out, w)
			}
		}
	}
	rank := map[string]int{"bad": 0, "warn": 1, "info": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Level] < rank[out[j].Level] })
	return out
}

// SmartAvailable reports whether smartctl (smartmontools) is installed.
func SmartAvailable() bool {
	_, err := exec.LookPath("smartctl")
	return err == nil
}

// smart asks smartctl for the disk's own health verdict.
func smart(device string) (Warning, bool) {
	if !SmartAvailable() {
		return Warning{}, false
	}
	dev := device
	if runtime.GOOS == "linux" {
		dev = strings.TrimRight(dev, "0123456789") // partition -> disk (sdb1 -> sdb)
		if strings.HasSuffix(dev, "p") && strings.Contains(dev, "nvme") {
			dev = strings.TrimSuffix(dev, "p")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, _ := hidecmd.CommandContext(ctx, "smartctl", "-H", "-A", "-j", dev).Output()
	var r struct {
		Status struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Attrs struct {
			Table []struct {
				ID  int `json:"id"`
				Raw struct {
					Value int64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		Temp struct {
			Current int `json:"current"`
		} `json:"temperature"`
	}
	if json.Unmarshal(out, &r) != nil || r.Status.Passed == nil {
		return Warning{}, false
	}
	if !*r.Status.Passed {
		return Warning{Level: "bad", Text: "the disk reports it is FAILING (SMART) – copy everything off it now"}, true
	}
	for _, a := range r.Attrs.Table {
		if (a.ID == 5 || a.ID == 197 || a.ID == 198) && a.Raw.Value > 0 {
			return Warning{Level: "warn", Text: fmt.Sprintf("the disk has bad or pending sectors (SMART %d = %d) – make sure everything on it is backed up", a.ID, a.Raw.Value)}, true
		}
	}
	return Warning{Level: "info", Text: "SMART health check passed"}, true
}

// ---------- app list (for reinstalling) ----------

// InstalledApps returns a list of installed programs from the system's
// package managers, as text to keep with a backup.
func InstalledApps() string {
	var cmds [][]string
	switch runtime.GOOS {
	case "windows":
		cmds = [][]string{{"winget", "list"}, {"powershell", "-NoProfile", "-Command", "Get-ItemProperty HKLM:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\* | Select-Object DisplayName, DisplayVersion | Sort-Object DisplayName | Format-Table -AutoSize"}}
	case "darwin":
		cmds = [][]string{{"ls", "/Applications"}, {"brew", "list", "--versions"}, {"mas", "list"}}
	default:
		cmds = [][]string{{"sh", "-c", "apt-mark showmanual 2>/dev/null || dnf repoquery --userinstalled 2>/dev/null || pacman -Qe 2>/dev/null"},
			{"flatpak", "list", "--app", "--columns=application,version"}, {"snap", "list"}}
	}
	var b strings.Builder
	for _, c := range cmds {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		out, err := hidecmd.CommandContext(ctx, c[0], c[1:]...).Output()
		cancel()
		if err != nil && len(out) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s\n", strings.Join(c, " "))
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			b.WriteString(sc.Text() + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}
