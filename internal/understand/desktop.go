package understand

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// DesktopIndexDir is where the desktop search pages go by default: inside
// Documents, which Spotlight, Windows Search, KDE Baloo and GNOME Tracker
// all index out of the box.
func DesktopIndexDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	docs := filepath.Join(home, "Documents")
	if st, err := os.Stat(docs); err != nil || !st.IsDir() {
		docs = home
	}
	return filepath.Join(docs, "Drive Atlas index"), nil
}

const marker = `<meta name="generator" content="Drive Atlas desktop index">`

// IndexResult reports a desktop index run.
type IndexResult struct {
	Dir     string `json:"dir"`
	Pages   int    `json:"pages"`
	Files   int    `json:"files"`
	Removed int    `json:"removed"`
}

// WriteDesktopIndex writes one small HTML page per folder of every drive –
// file names, what the photos show, and which drive (and shelf) holds them –
// into dir. The computer's own search (Spotlight, Windows Search, KDE or
// GNOME search) indexes these pages, so typing a file name there tells you
// which unplugged drive has it. Only pages this program wrote are replaced or
// removed; nothing else in dir is touched.
func WriteDesktopIndex(store *catalog.Store, dir string) (IndexResult, error) {
	if dir == "" {
		var err error
		if dir, err = DesktopIndexDir(); err != nil {
			return IndexResult{}, err
		}
	}
	res := IndexResult{Dir: dir}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return res, err
	}
	keep := map[string]bool{}
	for _, d := range store.Drives() {
		es, err := store.Entries(d.ID)
		if err != nil {
			return res, err
		}
		byDir := map[string][]catalog.Entry{}
		for _, e := range es {
			if !e.IsDir {
				byDir[e.Dir()] = append(byDir[e.Dir()], e)
			}
		}
		dirs := make([]string, 0, len(byDir))
		for k := range byDir {
			dirs = append(dirs, k)
		}
		sort.Strings(dirs)
		for _, folder := range dirs {
			name := pageName(d.Label, folder)
			keep[name] = true
			page := renderPage(d, folder, byDir[folder])
			p := filepath.Join(dir, name)
			if old, err := os.ReadFile(p); err == nil {
				if bytes.Equal(old, page) {
					res.Pages++
					res.Files += len(byDir[folder])
					continue
				}
				if !bytes.Contains(old, []byte(marker)) {
					continue // not ours: leave it
				}
			}
			if err := os.WriteFile(p, page, 0o644); err != nil {
				return res, err
			}
			res.Pages++
			res.Files += len(byDir[folder])
		}
	}
	// Remove our pages for folders or drives that are gone.
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if e.IsDir() || keep[e.Name()] || !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte(marker)) {
			if os.Remove(p) == nil {
				res.Removed++
			}
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "README.txt"), []byte(readme()), 0o644)
	if res.Pages == 0 {
		return res, errors.New("the catalog has no files yet")
	}
	return res, nil
}

func readme() string {
	s := "This folder is made by Drive Atlas (drive-atlas index-desktop). Each page lists the files of one folder on one\n" +
		"drive, so your computer's search can find files on drives that are unplugged. It is rebuilt each time;\n" +
		"you can delete it at any time.\n"
	if runtime.GOOS == "windows" {
		s += "\nIf Windows Search doesn't find these pages, add this folder in Settings → Search → Searching Windows.\n"
	}
	return s
}

func pageName(label, folder string) string {
	name := label
	if folder != "" {
		name += " – " + strings.ReplaceAll(folder, "/", " › ")
	}
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
			return '_'
		}
		return r
	}, name)
	if len([]rune(name)) > 120 {
		sum := sha1.Sum([]byte(label + "\x00" + folder))
		name = string([]rune(name)[:100]) + "… " + hex.EncodeToString(sum[:4])
	}
	return name + ".html"
}

func renderPage(d catalog.Drive, folder string, files []catalog.Entry) []byte {
	var b bytes.Buffer
	where := d.Label
	if d.Location != "" {
		where += " (kept at: " + d.Location + ")"
	}
	title := path.Base(folder)
	if folder == "" {
		title = d.Label
	}
	fmt.Fprintf(&b, "<!doctype html><html><head><meta charset=\"utf-8\">%s<title>%s – on %s</title>\n", marker,
		html.EscapeString(title), html.EscapeString(d.Label))
	fmt.Fprintf(&b, "<meta name=\"keywords\" content=\"%s\"></head><body>\n", html.EscapeString(strings.Join(keywords(files), ", ")))
	fmt.Fprintf(&b, "<h1>%s</h1>\n<p>Drive: <b>%s</b><br>Folder: %s<br>Catalogued by Drive Atlas; last seen %s</p>\n<ul>\n",
		html.EscapeString(title), html.EscapeString(where), html.EscapeString("/"+folder), d.LastSeen.Format("2006-01-02"))
	for _, e := range files {
		tags := strings.ReplaceAll(strings.ReplaceAll(e.Tags, modelMark, ""), "  ", " ")
		when := e.ModTime
		if e.Taken != 0 {
			when = e.Taken
		}
		fmt.Fprintf(&b, "<li>%s", html.EscapeString(e.Name()))
		if strings.TrimSpace(tags) != "" {
			fmt.Fprintf(&b, " — %s", html.EscapeString(strings.TrimSpace(tags)))
		}
		fmt.Fprintf(&b, " <small>(%s)</small></li>\n", time.Unix(when, 0).Format("2006-01-02"))
	}
	b.WriteString("</ul></body></html>\n")
	return b.Bytes()
}

func keywords(files []catalog.Entry) []string {
	seen := map[string]bool{}
	var out []string
	for _, e := range files {
		for _, t := range strings.Fields(e.Tags) {
			if t != modelMark && !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	sort.Strings(out)
	return out
}
