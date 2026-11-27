// Package query implements the search language used by `drive-atlas search` and
// the "/" search in the terminal UI.
//
//	smith wedding                 all words must appear in the path
//	-proof                        word must NOT appear
//	"grey card"                   phrase
//	ext:jpg,cr2                   extension(s)
//	type:raw                      image, raw, photo, video, audio, doc, archive
//	drive:weddings                drive label/ID prefix
//	online / offline              only connected / disconnected drives
//	size>10mb  size<2g            file size
//	date:2024  date:2024-06       capture date (EXIF) or modified date
//	after:2024-01-01 before:2025  date range
//	camera:r5                     camera model contains
//	dir  /  file                  only folders / only files
package query

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
)

// Query is a parsed search.
type Query struct {
	Terms   []string
	Not     []string
	Exts    map[string]bool
	Types   map[string]bool
	Drive   string
	Online  int // 0 any, 1 online only, -1 offline only
	MinSize int64
	MaxSize int64
	After   time.Time
	Before  time.Time
	// Creation and modification dates on their own (date:/after:/before:
	// use the photo's capture date, else the modified date).
	CreatedAfter, CreatedBefore   time.Time
	ModifiedAfter, ModifiedBefore time.Time
	Camera                        string
	DirsOnly                      bool
	FileOnly                      bool
	Tags                          []string // what the picture shows: tag:dog, what:sunset
	MinStars                      int      // rating>=N (1–5)
	MaxStars                      int      // rating<=N
	Rejected                      int      // 1 only rejected, -1 hide rejected
	Label                         string   // colour label
}

// Empty reports whether the query has no conditions at all.
func (q Query) Empty() bool {
	return len(q.Terms) == 0 && len(q.Not) == 0 && len(q.Exts) == 0 && len(q.Types) == 0 &&
		q.Drive == "" && q.Online == 0 && q.MinSize == 0 && q.MaxSize == 0 &&
		q.After.IsZero() && q.Before.IsZero() && q.CreatedAfter.IsZero() && q.CreatedBefore.IsZero() &&
		q.ModifiedAfter.IsZero() && q.ModifiedBefore.IsZero() && q.Camera == "" && !q.DirsOnly && !q.FileOnly && len(q.Tags) == 0 &&
		q.MinStars == 0 && q.MaxStars == 0 && q.Rejected == 0 && q.Label == ""
}

var ratingRe = regexp.MustCompile(`^(rating|stars)(:|>=|<=|>|<|=)\d$`)

// Parse parses a query string.
func Parse(s string) (Query, error) {
	q := Query{}
	for _, tok := range tokenize(s) {
		low := strings.ToLower(tok)
		key, val, hasKey := cutKey(low)
		switch {
		case low == "online":
			q.Online = 1
		case low == "offline":
			q.Online = -1
		case low == "dir" || low == "dirs" || low == "folder" || low == "folders":
			q.DirsOnly = true
		case low == "file" || low == "files":
			q.FileOnly = true
		case low == "rejected" || low == "reject":
			q.Rejected = 1
		case low == "-rejected":
			q.Rejected = -1
		case ratingRe.MatchString(low):
			v := strings.TrimLeft(strings.TrimPrefix(strings.TrimPrefix(low, "rating"), "stars"), ":")
			op := ""
			for _, o := range []string{">=", "<=", ">", "<", "="} {
				if strings.HasPrefix(v, o) {
					op, v = o, v[len(o):]
					break
				}
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 5 {
				return q, fmt.Errorf("rating: use rating>=3, rating:5 or stars<=2 (0–5)")
			}
			switch op {
			case ">=":
				q.MinStars = n
			case ">":
				q.MinStars = n + 1
			case "<=":
				q.MaxStars = n
				if n == 0 {
					q.MaxStars = -2 // unrated only
				}
			case "<":
				q.MaxStars = n - 1
				if n-1 <= 0 {
					q.MaxStars = -2
				}
			default:
				q.MinStars, q.MaxStars = n, n
				if n == 0 {
					q.MinStars, q.MaxStars = 0, -2
				}
			}
		case hasKey && (key == "label" || key == "color" || key == "colour"):
			q.Label = val
		case strings.HasPrefix(low, "size>") || strings.HasPrefix(low, "size>="):
			n, err := ParseSize(strings.TrimLeft(low[4:], ">="))
			if err != nil {
				return q, err
			}
			q.MinSize = n
		case strings.HasPrefix(low, "size<") || strings.HasPrefix(low, "size<="):
			n, err := ParseSize(strings.TrimLeft(low[4:], "<="))
			if err != nil {
				return q, err
			}
			q.MaxSize = n
		case hasKey && key == "ext":
			if q.Exts == nil {
				q.Exts = map[string]bool{}
			}
			for _, e := range strings.Split(val, ",") {
				if e = strings.TrimPrefix(strings.TrimSpace(e), "."); e != "" {
					q.Exts[e] = true
				}
			}
		case hasKey && key == "type":
			if q.Types == nil {
				q.Types = map[string]bool{}
			}
			for _, t := range strings.Split(val, ",") {
				t = strings.TrimSpace(t)
				if t == "photo" || t == "photos" {
					q.Types["image"], q.Types["raw"] = true, true
					continue
				}
				q.Types[strings.TrimSuffix(t, "s")] = true
			}
		case hasKey && (key == "tag" || key == "what" || key == "ko"):
			q.Tags = append(q.Tags, val)
		case hasKey && key == "drive":
			q.Drive = val
		case hasKey && key == "camera":
			q.Camera = val
		case hasKey && key == "date":
			a, b, err := parseDateRange(val)
			if err != nil {
				return q, err
			}
			q.After, q.Before = a, b
		case hasKey && (key == "created" || key == "modified"):
			a, b, err := parseDateRange(val)
			if err != nil {
				return q, err
			}
			if key == "created" {
				q.CreatedAfter, q.CreatedBefore = a, b
			} else {
				q.ModifiedAfter, q.ModifiedBefore = a, b
			}
		case hasKey && (key == "created-after" || key == "created-before" || key == "modified-after" || key == "modified-before"):
			a, _, err := parseDateRange(val)
			if err != nil {
				return q, err
			}
			switch key {
			case "created-after":
				q.CreatedAfter = a
			case "created-before":
				q.CreatedBefore = a
			case "modified-after":
				q.ModifiedAfter = a
			default:
				q.ModifiedBefore = a
			}
		case hasKey && key == "after":
			a, _, err := parseDateRange(val)
			if err != nil {
				return q, err
			}
			q.After = a
		case hasKey && key == "before":
			a, _, err := parseDateRange(val)
			if err != nil {
				return q, err
			}
			q.Before = a
		case strings.HasPrefix(low, "-") && len(low) > 1:
			q.Not = append(q.Not, low[1:])
		default:
			q.Terms = append(q.Terms, low)
		}
	}
	return q, nil
}

func cutKey(tok string) (string, string, bool) {
	i := strings.IndexByte(tok, ':')
	if i <= 0 || i == len(tok)-1 {
		return "", "", false
	}
	return tok[:i], tok[i+1:], true
}

func tokenize(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
		case unicode.IsSpace(r) && !inQuote:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// ParseSize parses "10mb", "1.5G", "500k", "123".
func ParseSize(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimSuffix(s, "b")
	mult := float64(1)
	if s != "" {
		switch s[len(s)-1] {
		case 'k':
			mult, s = 1<<10, s[:len(s)-1]
		case 'm':
			mult, s = 1<<20, s[:len(s)-1]
		case 'g':
			mult, s = 1<<30, s[:len(s)-1]
		case 't':
			mult, s = 1<<40, s[:len(s)-1]
		}
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("bad size %q", s)
	}
	return int64(f * mult), nil
}

// parseDateRange turns "2024", "2024-06" or "2024-06-14" into [start, end).
func parseDateRange(s string) (time.Time, time.Time, error) {
	for _, l := range []struct {
		layout string
		add    func(time.Time) time.Time
	}{
		{"2006-01-02", func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }},
		{"2006-01", func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }},
		{"2006", func(t time.Time) time.Time { return t.AddDate(1, 0, 0) }},
	} {
		if t, err := time.ParseInLocation(l.layout, s, time.Local); err == nil {
			return t, l.add(t), nil
		}
	}
	return time.Time{}, time.Time{}, fmt.Errorf("bad date %q (use 2024, 2024-06 or 2024-06-14)", s)
}

// MatchDrive reports whether drive-level conditions match.
func (q Query) MatchDrive(d catalog.Drive, online bool) bool {
	if q.Online == 1 && !online || q.Online == -1 && online {
		return false
	}
	if q.Drive != "" {
		l := strings.ToLower(d.Label)
		if !strings.HasPrefix(l, q.Drive) && !strings.Contains(l, q.Drive) && !strings.HasPrefix(d.ID, q.Drive) {
			return false
		}
	}
	return true
}

// MatchEntry reports whether an entry matches the entry-level conditions.
func (q Query) MatchEntry(e catalog.Entry) bool {
	if q.DirsOnly && !e.IsDir || q.FileOnly && e.IsDir {
		return false
	}
	p := strings.ToLower(e.Path)
	for _, t := range q.Terms {
		// A word matches the path, or what the picture shows.
		if !strings.Contains(p, t) && !hasTag(e.Tags, t) {
			return false
		}
	}
	for _, t := range q.Not {
		if strings.Contains(p, t) || hasTag(e.Tags, t) {
			return false
		}
	}
	for _, t := range q.Tags {
		if !hasTag(e.Tags, t) {
			return false
		}
	}
	if q.Rejected == 1 && e.Rating != -1 || q.Rejected == -1 && e.Rating == -1 {
		return false
	}
	if q.MinStars > 0 && e.Rating < q.MinStars {
		return false
	}
	if q.MaxStars == -2 && e.Rating > 0 || q.MaxStars > 0 && e.Rating > q.MaxStars {
		return false
	}
	if q.Label != "" && !strings.EqualFold(e.Label, q.Label) {
		return false
	}
	if len(q.Exts) > 0 && !q.Exts[e.Ext()] {
		return false
	}
	if len(q.Types) > 0 {
		if e.IsDir {
			return false
		}
		if !q.Types[string(media.KindOf(e.Ext()))] {
			return false
		}
	}
	if q.MinSize > 0 && e.Size < q.MinSize {
		return false
	}
	if q.MaxSize > 0 && (e.IsDir || e.Size > q.MaxSize) {
		return false
	}
	if q.Camera != "" && !strings.Contains(strings.ToLower(e.Camera), q.Camera) {
		return false
	}
	if !inRange(e.Created, q.CreatedAfter, q.CreatedBefore) || !inRange(e.ModTime, q.ModifiedAfter, q.ModifiedBefore) {
		return false
	}
	if !q.After.IsZero() || !q.Before.IsZero() {
		ts := e.Taken
		if ts == 0 {
			ts = e.ModTime
		}
		t := time.Unix(ts, 0)
		if !q.After.IsZero() && t.Before(q.After) {
			return false
		}
		if !q.Before.IsZero() && !t.Before(q.Before) {
			return false
		}
	}
	return true
}

// hasTag reports whether a picture's tags hold the word (in English, or the
// English for a Latvian word); "sun" also finds "sunset".
func hasTag(tags, word string) bool {
	if tags == "" {
		return false
	}
	for _, w := range expandWord(word) {
		for _, t := range strings.Fields(tags) {
			if t == w || strings.HasPrefix(t, w) && len(w) >= 3 {
				return true
			}
		}
	}
	return false
}

// expandWord is set by the understand package (Latvian → English words).
var expandWord = func(w string) []string { return []string{w} }

// SetWordExpander installs the translation used for picture words.
func SetWordExpander(f func(string) []string) { expandWord = f }

// Hit is a search result.
type Hit struct {
	Drive  catalog.Drive
	Entry  catalog.Entry
	Online bool
}

// Run searches every drive in the catalog. limit <= 0 means no limit.
func Run(store *catalog.Store, q Query, online map[string]bool, limit int) ([]Hit, int, error) {
	var hits []Hit
	total := 0
	for _, d := range store.Drives() {
		on := online[d.ID]
		if !q.MatchDrive(d, on) {
			continue
		}
		es, err := store.Entries(d.ID)
		if err != nil {
			return hits, total, err
		}
		for _, e := range es {
			if q.MatchEntry(e) {
				total++
				if limit <= 0 || len(hits) < limit {
					hits = append(hits, Hit{Drive: d, Entry: e, Online: on})
				}
			}
		}
	}
	return hits, total, nil
}

// inRange checks a unix time against [after, before); with neither set every
// time matches, and an unknown time (0) matches no range.
func inRange(unix int64, after, before time.Time) bool {
	if after.IsZero() && before.IsZero() {
		return true
	}
	if unix == 0 {
		return false
	}
	t := time.Unix(unix, 0)
	if !after.IsZero() && t.Before(after) {
		return false
	}
	if !before.IsZero() && !t.Before(before) {
		return false
	}
	return true
}
