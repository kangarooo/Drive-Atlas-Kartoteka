// Package versions finds families of document versions across all drives:
// "report final.docx", "report final (2).docx", "report_v3.docx" and
// "Copy of report.docx" are the same document in different versions.
//
// Members with identical content are marked as plain copies. For each
// family the newest version is suggested as the main one, and the others get
// clear side-version names such as "report__v2_2025-02-11_from-Desktop.docx",
// kept next to the main one or in a _versions folder.
package versions

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// Member is one version of a document.
type Member struct {
	DriveID string `json:"drive"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	Online  bool   `json:"online"`
	// Copy is the index of an earlier member with the same content, or -1.
	Copy int `json:"copy"`
	// Main marks the suggested main (newest) version.
	Main bool `json:"main,omitempty"`
	// Suggested is the proposed new file name for a side version ("" for the
	// main one and for plain copies).
	Suggested string `json:"suggested,omitempty"`
}

// Family is one document in several versions.
type Family struct {
	Key      string   `json:"key"`  // normalised name, e.g. "report.docx"
	Name     string   `json:"name"` // a readable name for the family
	Members  []Member `json:"members"`
	Versions int      `json:"versions"` // distinct contents
}

// Options control the search.
type Options struct {
	Online  map[string]bool
	DriveID string // only families with a member on this drive
	AllKind bool   // also non-document files (default: documents only)
}

// Versioned file kinds: documents, plus other editable work files.
var editable = map[string]bool{
	"psd": true, "psb": true, "ai": true, "indd": true, "afphoto": true, "afdesign": true,
	"sketch": true, "fig": true, "xcf": true, "kra": true, "svg": true,
}

var (
	reCopyOf   = regexp.MustCompile(`^(copy of |kopija no |копия )`)
	reNumParen = regexp.MustCompile(`\s*[\(\[]\d{1,3}[\)\]]$`)
	reCopy     = regexp.MustCompile(`[\s_\-]*(-\s*)?(copy|kopija|kopie|copia|копия)(\s*\d+)?$`)
	reVer      = regexp.MustCompile(`[\s_\-\.]*(v|ver|version|rev|r)[\s_\-\.]?\d{1,3}([\._]\d{1,3})?$`)
	reDate     = regexp.MustCompile(`[\s_\-\.]*(\d{4}[\-_\.]?\d{2}[\-_\.]?\d{2}|\d{2}[\-_\.]\d{2}[\-_\.]\d{2,4})$`)
	reTrailNum = regexp.MustCompile(`[\s_\-]+\d{1,2}$`)
	reWords    = regexp.MustCompile(`[\s_\-]*(final|finals|galīgais|galigais|gala|last|latest|new|jauns|old|vecs|edited|edit|labots|draft|melnraksts|corrected|updated|revised|fixed|ok|done|signed|parakstīts)$`)
	reSide     = regexp.MustCompile(`__v\d+_\d{4}-\d{2}-\d{2}(_from-[^.]*)?$`)
)

// Normalize strips version words, numbers, dates and copy marks from a file
// name, so that versions of one document share the same key.
func Normalize(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	base := strings.ToLower(strings.TrimSuffix(name, path.Ext(name)))
	base = strings.TrimSpace(base)
	base = reSide.ReplaceAllString(base, "")
	base = reCopyOf.ReplaceAllString(base, "")
	for i := 0; i < 6; i++ {
		before := base
		for _, re := range []*regexp.Regexp{reNumParen, reCopy, reVer, reDate, reWords, reTrailNum} {
			base = strings.TrimSpace(re.ReplaceAllString(base, ""))
		}
		if base == before {
			break
		}
	}
	base = strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r == '.' || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, base)
	base = strings.Join(strings.Fields(base), " ")
	if base == "" {
		return ""
	}
	return base + "." + ext
}

func wanted(ext string, all bool) bool {
	if all {
		k := media.KindOf(ext)
		return k != media.KindImage && k != media.KindRaw && k != media.KindVideo && k != media.KindAudio
	}
	return media.KindOf(ext) == media.KindDoc || editable[ext]
}

// Too-generic names that would group unrelated files.
var generic = map[string]bool{
	"index": true, "readme": true, "license": true, "notes": true, "document": true, "untitled": true,
	"new document": true, "doc": true, "file": true, "data": true, "test": true, "main": true, "page": true,
}

type ref struct {
	drive string
	e     catalog.Entry
}

// Find returns version families, largest first.
func Find(store *catalog.Store, opt Options) ([]Family, error) {
	groups := map[string][]ref{}
	labels := map[string]string{}
	for _, d := range store.Drives() {
		labels[d.ID] = d.Label
		es, err := store.Entries(d.ID)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			if e.IsDir || e.Size == 0 || !wanted(e.Ext(), opt.AllKind) {
				continue
			}
			if strings.HasPrefix(e.Name(), "~$") || strings.HasPrefix(e.Name(), ".~lock") {
				continue // Office lock files
			}
			k := Normalize(e.Name())
			if k == "" || generic[strings.TrimSuffix(k, path.Ext(k))] {
				continue
			}
			groups[k] = append(groups[k], ref{d.ID, e})
		}
	}
	var out []Family
	for k, rs := range groups {
		if len(rs) < 2 {
			continue
		}
		if opt.DriveID != "" {
			ok := false
			for _, r := range rs {
				ok = ok || r.drive == opt.DriveID
			}
			if !ok {
				continue
			}
		}
		// Same name everywhere and same size: those are plain copies, which the
		// duplicates view covers. Families need at least two different names.
		names := map[string]bool{}
		for _, r := range rs {
			names[strings.ToLower(r.e.Name())] = true
		}
		if len(names) < 2 {
			continue
		}
		out = append(out, build(k, rs, labels, opt.Online))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Versions != out[j].Versions {
			return out[i].Versions > out[j].Versions
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func sameContent(a, b catalog.Entry) bool {
	if a.Size != b.Size {
		return false
	}
	if a.Hash != "" && b.Hash != "" {
		return a.Hash == b.Hash
	}
	if a.QuickHash != "" && b.QuickHash != "" {
		return a.QuickHash == b.QuickHash
	}
	return false // unknown: treat as a different version
}

func build(key string, rs []ref, labels map[string]string, online map[string]bool) Family {
	// Newest first.
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].e.ModTime != rs[j].e.ModTime {
			return rs[i].e.ModTime > rs[j].e.ModTime
		}
		return rs[i].e.Path < rs[j].e.Path
	})
	f := Family{Key: key}
	main := rs[0]
	f.Name = main.e.Name()
	distinct := 0
	for i, r := range rs {
		m := Member{DriveID: r.drive, Label: labels[r.drive], Path: r.e.Path, Size: r.e.Size,
			ModTime: r.e.ModTime, Online: online[r.drive], Copy: -1}
		for j := 0; j < i; j++ {
			if sameContent(rs[j].e, r.e) {
				m.Copy = j
				break
			}
		}
		if m.Copy < 0 {
			distinct++
		}
		f.Members = append(f.Members, m)
	}
	f.Versions = distinct
	f.Members[0].Main = true
	// Side-version names, numbered from the oldest distinct version (v1).
	ver := distinct
	for i := range f.Members {
		m := &f.Members[i]
		if m.Copy >= 0 {
			continue
		}
		if i > 0 {
			m.Suggested = SideName(main.e.Name(), ver, m.ModTime, path.Base(path.Dir(m.Path)))
		}
		ver--
	}
	return f
}

// SideName is the suggested name for an older version: the main name with
// "__v<n>_<date>_from-<folder>" added before the extension.
func SideName(mainName string, n int, mtime int64, folder string) string {
	ext := path.Ext(mainName)
	base := strings.TrimSuffix(mainName, ext)
	date := time.Unix(mtime, 0).Format("2006-01-02")
	s := base + "__v" + itoa(n) + "_" + date
	if folder != "" && folder != "." && folder != "/" {
		s += "_from-" + safe(folder)
	}
	return s + ext
}

func itoa(n int) string {
	if n <= 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func safe(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '-'
		}
		if unicode.IsSpace(r) {
			return '-'
		}
		return r
	}, s)
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}
