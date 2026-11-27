// Package diskcheck checks a drive when it is connected – the disk's own
// SMART report, how it is connected, whether it mounted read-only, kernel
// I/O errors, whether files in the catalog are still there and unchanged,
// a small write test – measures its read and write speed on request, and
// keeps the drive's history (connections, checks, speeds) so that a change
// for the worse stands out.
package diskcheck

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/dupes"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
)

// Levels, from good to bad.
const (
	OK   = "ok"
	Info = "info"
	Warn = "warn"
	Bad  = "bad"
	Skip = "skip" // could not be checked
)

var rank = map[string]int{Skip: 0, OK: 1, Info: 2, Warn: 3, Bad: 4}

// Item is one check.
type Item struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// Smart is what the disk says about itself.
type Smart struct {
	Source       string   `json:"source"` // smartctl, udisks, windows, diskutil
	Model        string   `json:"model,omitempty"`
	Serial       string   `json:"serial,omitempty"`
	Firmware     string   `json:"firmware,omitempty"`
	Protocol     string   `json:"protocol,omitempty"` // ATA, NVMe, SCSI, USB
	SSD          *bool    `json:"ssd,omitempty"`
	Passed       *bool    `json:"passed,omitempty"`
	TempC        int      `json:"tempC,omitempty"`
	PowerOnHours int64    `json:"powerOnHours,omitempty"`
	PowerCycles  int64    `json:"powerCycles,omitempty"`
	Reallocated  int64    `json:"reallocated,omitempty"`   // ATA 5
	Pending      int64    `json:"pending,omitempty"`       // ATA 197
	Uncorrect    int64    `json:"uncorrectable,omitempty"` // ATA 198
	CRCErrors    int64    `json:"crcErrors,omitempty"`     // ATA 199: cable or connector
	WearPercent  int      `json:"wearPercent,omitempty"`   // SSD life used, 0–100+
	SparePercent *int     `json:"sparePercent,omitempty"`  // NVMe available spare
	MediaErrors  int64    `json:"mediaErrors,omitempty"`   // NVMe
	UnsafeOff    int64    `json:"unsafeShutdowns,omitempty"`
	WrittenTB    float64  `json:"writtenTB,omitempty"`
	Failing      []string `json:"failing,omitempty"` // attributes at or past their threshold
	Note         string   `json:"note,omitempty"`
}

// Speed is a read/write speed test.
type Speed struct {
	SizeMB     int     `json:"sizeMB"`
	WriteMBs   float64 `json:"writeMBs"`
	ReadMBs    float64 `json:"readMBs"`
	RandomIOPS float64 `json:"randomIOPS,omitempty"` // 4 KB random reads per second
	Direct     bool    `json:"direct"`               // the system's cache was bypassed
	Note       string  `json:"note,omitempty"`
}

// Record is one line of a drive's history.
type Record struct {
	Time     time.Time `json:"t"`
	Event    string    `json:"event"` // connect, disconnect, check, speed
	Host     string    `json:"host,omitempty"`
	Mount    string    `json:"mount,omitempty"`
	Level    string    `json:"level,omitempty"`
	Summary  string    `json:"summary,omitempty"`
	Items    []Item    `json:"items,omitempty"`
	Smart    *Smart    `json:"smart,omitempty"`
	Speed    *Speed    `json:"speed,omitempty"`
	Free     uint64    `json:"free,omitempty"`
	Capacity uint64    `json:"capacity,omitempty"`
	Duration float64   `json:"minutes,omitempty"` // disconnect: how long it was connected
}

// Report is the result of a check.
type Report struct {
	DriveID string    `json:"drive"`
	Label   string    `json:"label"`
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Summary string    `json:"summary"`
	Items   []Item    `json:"items"`
	Smart   *Smart    `json:"smart,omitempty"`
}

// Options for Check.
type Options struct {
	NoSmart  bool
	NoWrite  bool // skip the small write test
	Samples  int  // catalogued files to look for (default 200)
	Verify   int  // of those, files whose content is checked against the catalog (default 5)
	Previous []Record
}

// Check checks a connected drive. It takes a few seconds: SMART, a look at
// some catalogued files and a 1 MB write.
func Check(store *catalog.Store, d catalog.Drive, v drives.Volume, opt Options) Report {
	if opt.Samples == 0 {
		opt.Samples = 200
	}
	if opt.Verify == 0 {
		opt.Verify = 5
	}
	if opt.Previous == nil {
		opt.Previous, _ = History(store, d.ID)
	}
	r := Report{DriveID: d.ID, Label: d.Label, Time: time.Now()}
	add := func(id, name, level, text string) {
		r.Items = append(r.Items, Item{ID: id, Name: name, Level: level, Text: text})
	}

	// 1. The disk's own report.
	if !opt.NoSmart && d.Folder == "" {
		sm, err := ReadSmart(v.Device)
		switch {
		case sm != nil:
			r.Smart = sm
			for _, it := range judgeSmart(sm, lastSmart(opt.Previous)) {
				r.Items = append(r.Items, it)
			}
		case err != nil:
			add("smart", "SMART health report", Skip, err.Error())
		}
	}

	// 2. How it is connected, and how the system mounted it.
	for _, it := range systemChecks(v) {
		r.Items = append(r.Items, it)
	}

	// 3. Room.
	if v.Capacity > 0 {
		used := float64(v.Capacity-v.Free) / float64(v.Capacity)
		lvl, text := OK, fmt.Sprintf("%s free of %s (%.0f%% used)", format.USize(v.Free), format.USize(v.Capacity), used*100)
		if used > 0.95 {
			lvl, text = Bad, text+" – a drive this full is slow and has no room left to copy"
		} else if used > 0.9 {
			lvl = Warn
		}
		add("space", "Free space", lvl, text)
		if d.Capacity > 0 && !similar(d.Capacity, v.Capacity) {
			add("capacity", "Size", Warn, fmt.Sprintf("the drive reports %s, the catalog %s – is it the same drive or partition?", format.USize(v.Capacity), format.USize(d.Capacity)))
		}
	}
	if v.FSType != "" {
		if it, ok := fsAdvice(v.FSType); ok {
			r.Items = append(r.Items, it)
		}
	}

	// 4. Can it be written to?
	if !opt.NoWrite && d.Folder == "" {
		r.Items = append(r.Items, writeTest(v.MountPoint))
	}

	// 5. Are the catalogued files still there, and unchanged?
	if it, ok := sampleCatalog(store, d, v, opt.Samples, opt.Verify); ok {
		r.Items = append(r.Items, it)
	}

	// 6. History.
	if it, ok := speedTrend(opt.Previous); ok {
		r.Items = append(r.Items, it)
	}
	if !d.LastSeen.IsZero() {
		if months := time.Since(d.LastSeen).Hours() / 24 / 30; months >= 12 {
			add("seen", "Last connected", Info, fmt.Sprintf("%.0f months ago – good that it was plugged in; hard drives should spin up once a year", months))
		}
	}

	r.Level, r.Summary = summarize(r.Items)
	return r
}

func summarize(items []Item) (string, string) {
	level := OK
	var worst []string
	for _, it := range items {
		if rank[it.Level] > rank[level] {
			level = it.Level
		}
	}
	for _, it := range items {
		if it.Level == level && (level == Warn || level == Bad) {
			worst = append(worst, it.Name+": "+it.Text)
		}
	}
	switch level {
	case Bad:
		return level, strings.Join(worst, " · ")
	case Warn:
		return level, strings.Join(worst, " · ")
	}
	n := 0
	for _, it := range items {
		if it.Level == OK || it.Level == Info {
			n++
		}
	}
	return level, fmt.Sprintf("all %d checks passed", n)
}

func similar(a, b uint64) bool {
	if a > b {
		a, b = b, a
	}
	return b == 0 || float64(a)/float64(b) > 0.98
}

func lastSmart(rs []Record) *Smart {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Smart != nil {
			return rs[i].Smart
		}
	}
	return nil
}

// judgeSmart turns a SMART report into checks, comparing it with the last one.
func judgeSmart(s *Smart, prev *Smart) []Item {
	var out []Item
	add := func(id, name, level, text string) {
		out = append(out, Item{ID: id, Name: name, Level: level, Text: text})
	}
	who := s.Model
	if who == "" {
		who = "the disk"
	}
	switch {
	case s.Passed != nil && !*s.Passed:
		add("smart", "SMART health report", Bad, who+" reports it is FAILING – copy everything off it now")
	case len(s.Failing) > 0:
		add("smart", "SMART health report", Bad, "past the maker's limit: "+strings.Join(s.Failing, ", ")+" – copy everything off it now")
	case s.Passed != nil:
		add("smart", "SMART health report", OK, "passed ("+s.Source+")")
	default:
		add("smart", "SMART health report", Info, "read ("+s.Source+"), no overall verdict given")
	}
	bad := s.Reallocated + s.Pending + s.Uncorrect
	switch {
	case s.Pending > 0 || s.Uncorrect > 0:
		add("sectors", "Bad sectors", Bad, fmt.Sprintf("%d waiting to be replaced, %d unreadable, %d replaced – the disk is losing data: back it up now", s.Pending, s.Uncorrect, s.Reallocated))
	case s.Reallocated > 0:
		lvl := Warn
		text := fmt.Sprintf("%d replaced by spares – keep an eye on it", s.Reallocated)
		if prev != nil && s.Reallocated > prev.Reallocated {
			lvl, text = Bad, fmt.Sprintf("%d replaced, %d more since last time – it is getting worse: back it up and replace it", s.Reallocated, s.Reallocated-prev.Reallocated)
		}
		add("sectors", "Bad sectors", lvl, text)
	case bad == 0 && s.Source != "windows":
		add("sectors", "Bad sectors", OK, "none")
	}
	if s.MediaErrors > 0 {
		add("media", "Media errors", Warn, fmt.Sprintf("%d (NVMe) – back it up", s.MediaErrors))
	}
	if s.CRCErrors > 0 {
		lvl, text := Info, fmt.Sprintf("%d transfer errors so far – usually the cable or port, not the disk", s.CRCErrors)
		if prev != nil && s.CRCErrors > prev.CRCErrors {
			lvl, text = Warn, fmt.Sprintf("%d new transfer errors since last time – try another cable or port", s.CRCErrors-prev.CRCErrors)
		}
		add("crc", "Cable and connection", lvl, text)
	}
	if s.TempC > 0 {
		lvl := OK
		limit := 55
		if s.SSD != nil && *s.SSD {
			limit = 70
		}
		if s.TempC >= limit {
			lvl = Warn
		}
		text := fmt.Sprintf("%d °C", s.TempC)
		if lvl == Warn {
			text += " – hot: give it air, don't leave it in the sun or stacked"
		}
		add("temp", "Temperature", lvl, text)
	}
	if s.WearPercent > 0 || s.SparePercent != nil {
		lvl := OK
		text := fmt.Sprintf("%d%% of its rated life used", s.WearPercent)
		if s.WearPercent >= 90 {
			lvl, text = Bad, text+" – replace it soon"
		} else if s.WearPercent >= 70 {
			lvl = Warn
		}
		if s.SparePercent != nil {
			text += fmt.Sprintf(", %d%% spare left", *s.SparePercent)
			if *s.SparePercent < 10 {
				lvl = Bad
			}
		}
		if s.WrittenTB > 0 {
			text += fmt.Sprintf(", %.1f TB written", s.WrittenTB)
		}
		add("wear", "SSD wear", lvl, text)
	}
	if s.PowerOnHours > 0 {
		years := float64(s.PowerOnHours) / 24 / 365
		lvl := Info
		text := fmt.Sprintf("%s hours running (%.1f years)", format.Int(int(s.PowerOnHours)), years)
		if s.PowerCycles > 0 {
			text += fmt.Sprintf(", switched on %s times", format.Int(int(s.PowerCycles)))
		}
		if years >= 5 && (s.SSD == nil || !*s.SSD) {
			lvl, text = Warn, text+" – an old hard drive: keep a second copy of everything on it"
		}
		add("age", "Age", lvl, text)
	}
	if s.UnsafeOff > 0 && prev != nil && s.UnsafeOff > prev.UnsafeOff {
		add("unsafe", "Unplugged without ejecting", Info, fmt.Sprintf("%d more times since last check – eject it first, so nothing is lost", s.UnsafeOff-prev.UnsafeOff))
	}
	return out
}

func fsAdvice(fs string) (Item, bool) {
	switch strings.ToLower(fs) {
	case "vfat", "fat32", "msdos", "fat":
		return Item{ID: "fs", Name: "File system", Level: Info, Text: "FAT32: files over 4 GB don't fit and it has no journal – exFAT, NTFS or APFS/ext4 are safer"}, true
	case "exfat":
		return Item{ID: "fs", Name: "File system", Level: Info, Text: "exFAT works everywhere but has no journal: always eject it before unplugging"}, true
	}
	return Item{}, false
}

// writeTest writes and reads back 1 MB, then deletes it.
func writeTest(root string) Item {
	it := Item{ID: "write", Name: "Write test"}
	p := filepath.Join(root, ".drive-atlas-writetest.tmp")
	data := make([]byte, 1<<20)
	rand.New(rand.NewSource(time.Now().UnixNano())).Read(data)
	start := time.Now()
	err := os.WriteFile(p, data, 0o644)
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(p, os.O_RDWR, 0); err == nil {
			err = f.Sync()
			f.Close()
		}
	}
	if err != nil {
		os.Remove(p)
		it.Level, it.Text = Warn, "can't write to it: "+shortErr(err)+" – it may be read-only, locked, full or damaged"
		return it
	}
	back, err := os.ReadFile(p)
	os.Remove(p)
	switch {
	case err != nil:
		it.Level, it.Text = Bad, "wrote 1 MB but couldn't read it back: "+shortErr(err)
	case string(back) != string(data):
		it.Level, it.Text = Bad, "the 1 MB written came back different – the drive or its cable is corrupting data"
	default:
		it.Level, it.Text = OK, fmt.Sprintf("1 MB written, read back and compared (%d ms)", time.Since(start).Milliseconds())
	}
	return it
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		return s[i+2:]
	}
	return s
}

// sampleCatalog looks for a random sample of catalogued files: missing ones
// mean deleted or moved files, or file-system damage; files whose content no
// longer matches the catalog's checksum mean silent damage ("bit rot").
func sampleCatalog(store *catalog.Store, d catalog.Drive, v drives.Volume, n, verify int) (Item, bool) {
	es, err := store.Entries(d.ID)
	if err != nil || len(es) == 0 {
		return Item{}, false
	}
	root := v.MountPoint
	if d.Folder != "" {
		root = d.Folder
	}
	if d.ScanRoot != "" {
		root = filepath.Join(root, filepath.FromSlash(d.ScanRoot))
	}
	var files []catalog.Entry
	for _, e := range es {
		if !e.IsDir && e.Size > 0 {
			files = append(files, e)
		}
	}
	if len(files) == 0 {
		return Item{}, false
	}
	rnd := rand.New(rand.NewSource(time.Now().UnixNano()))
	rnd.Shuffle(len(files), func(i, j int) { files[i], files[j] = files[j], files[i] })
	if len(files) > n {
		files = files[:n]
	}
	missing, changed, verified, damaged := 0, 0, 0, 0
	var damagedNames []string
	deadline := time.Now().Add(20 * time.Second)
	for _, e := range files {
		p := filepath.Join(root, filepath.FromSlash(e.Path))
		fi, err := os.Stat(p)
		if err != nil {
			missing++
			continue
		}
		if fi.Size() != e.Size || fi.ModTime().Unix() != e.ModTime {
			changed++
			continue
		}
		// Same size and date: the content should be the same too.
		if verified < verify && time.Now().Before(deadline) && (e.QuickHash != "" || e.Hash != "" && e.Size < 64<<20) {
			var got, want string
			if e.Hash != "" && e.Size < 64<<20 {
				got, err = dupes.FullHash(p)
				want = e.Hash
			} else {
				got, err = dupes.QuickHash(p, e.Size)
				want = e.QuickHash
			}
			if err != nil {
				damaged++
				damagedNames = append(damagedNames, e.Path+" (unreadable)")
			} else if got != want {
				damaged++
				damagedNames = append(damagedNames, e.Path)
			}
			verified++
		}
	}
	it := Item{ID: "files", Name: "Catalogued files"}
	text := fmt.Sprintf("%d of %d sampled files found", len(files)-missing, len(files))
	if changed > 0 {
		text += fmt.Sprintf(", %d changed since the last sync", changed)
	}
	if verified > 0 {
		text += fmt.Sprintf(", %d checked byte by byte", verified)
	}
	switch {
	case damaged > 0:
		it.Level = Bad
		text += fmt.Sprintf(" – %d have the same size and date but different content: silent damage. Restore them from a backup: %s", damaged, strings.Join(damagedNames, ", "))
	case missing*10 > len(files):
		it.Level = Warn
		text += " – many are missing: were they moved or deleted? Sync the drive to update the catalog"
	case missing > 0 || changed > 0:
		it.Level = Info
	default:
		it.Level = OK
	}
	it.Text = text
	return it, true
}

// speedTrend compares the last speed test with the first ones.
func speedTrend(rs []Record) (Item, bool) {
	var sp []*Speed
	for _, r := range rs {
		if r.Speed != nil && r.Speed.ReadMBs > 0 {
			sp = append(sp, r.Speed)
		}
	}
	if len(sp) < 2 {
		return Item{}, false
	}
	first, last := sp[0], sp[len(sp)-1]
	if last.ReadMBs < first.ReadMBs*0.6 {
		return Item{ID: "trend", Name: "Speed over time", Level: Warn,
			Text: fmt.Sprintf("reads at %.0f MB/s, was %.0f MB/s at first – slower discs can mean wear or a slower port/cable", last.ReadMBs, first.ReadMBs)}, true
	}
	return Item{ID: "trend", Name: "Speed over time", Level: OK, Text: fmt.Sprintf("%.0f MB/s read, as before (%.0f MB/s at first)", last.ReadMBs, first.ReadMBs)}, true
}

// ---------- history ----------

var histMu sync.Mutex

func historyFile(store *catalog.Store, id string) string {
	return filepath.Join(store.Home, "health", id+".jsonl")
}

// Append adds a record to a drive's history (keeping the last 2,000).
func Append(store *catalog.Store, id string, r Record) error {
	histMu.Lock()
	defer histMu.Unlock()
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	if r.Host == "" {
		r.Host, _ = os.Hostname()
	}
	p := historyFile(store, id)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	f.Close()
	if fi, e := os.Stat(p); e == nil && fi.Size() > 4<<20 {
		trim(p, 2000)
	}
	return err
}

func trim(p string, keep int) {
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) <= keep {
		return
	}
	_ = os.WriteFile(p, []byte(strings.Join(lines[len(lines)-keep:], "\n")+"\n"), 0o644)
}

// History returns a drive's history, oldest first.
func History(store *catalog.Store, id string) ([]Record, error) {
	histMu.Lock()
	defer histMu.Unlock()
	f, err := os.Open(historyFile(store, id))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, sc.Err()
}

// Latest returns the newest check in a drive's history.
func Latest(rs []Record) (Record, bool) {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Event == "check" {
			return rs[i], true
		}
	}
	return Record{}, false
}

// RecordReport stores a check in the history.
func RecordReport(store *catalog.Store, r Report, v drives.Volume) error {
	return Append(store, r.DriveID, Record{Time: r.Time, Event: "check", Mount: v.MountPoint, Level: r.Level, Summary: r.Summary,
		Items: r.Items, Smart: r.Smart, Free: v.Free, Capacity: v.Capacity})
}

// Stats sums up a history: how often and how long the drive was connected.
type Stats struct {
	Connections int       `json:"connections"`
	Hours       float64   `json:"hours"`
	First       time.Time `json:"first"`
	Checks      int       `json:"checks"`
	SpeedTests  int       `json:"speedTests"`
	Hosts       []string  `json:"hosts"`
}

// Summarize counts what a history holds.
func Summarize(rs []Record) Stats {
	var s Stats
	hosts := map[string]bool{}
	for _, r := range rs {
		if s.First.IsZero() || r.Time.Before(s.First) {
			s.First = r.Time
		}
		switch r.Event {
		case "connect":
			s.Connections++
		case "disconnect":
			s.Hours += r.Duration / 60
		case "check":
			s.Checks++
		case "speed":
			s.SpeedTests++
		}
		if r.Host != "" && !hosts[r.Host] {
			hosts[r.Host] = true
			s.Hosts = append(s.Hosts, r.Host)
		}
	}
	return s
}

// OnConnect records that a drive was plugged in and checks it. Folders on
// this computer are only recorded, not checked.
func OnConnect(store *catalog.Store, d catalog.Drive, v drives.Volume) (Report, bool) {
	_ = Append(store, d.ID, Record{Event: "connect", Mount: v.MountPoint, Free: v.Free, Capacity: v.Capacity})
	if d.Folder != "" || d.Role == "system" {
		return Report{}, false
	}
	r := Check(store, d, v, Options{})
	_ = RecordReport(store, r, v)
	return r, true
}

// OnDisconnect records that a drive was unplugged after being connected
// since the given time.
func OnDisconnect(store *catalog.Store, id string, since time.Time) {
	rec := Record{Event: "disconnect"}
	if !since.IsZero() {
		rec.Duration = time.Since(since).Minutes()
	}
	_ = Append(store, id, rec)
}

// Icon is a one-character mark for a level.
func Icon(level string) string {
	return map[string]string{OK: "✓", Info: "·", Warn: "!", Bad: "✗", Skip: "–"}[level]
}
