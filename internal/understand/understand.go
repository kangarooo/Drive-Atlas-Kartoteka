// Package understand describes what photos show, entirely on this
// computer: colour-and-light tags for every preview (sunset, night, snow,
// sea…), and – when a local vision model is installed with Ollama – words
// for the things in the picture (dog, wedding, mountains…). The words are
// stored in the catalog, so photos on unplugged drives can be found by what
// they show, in English or Latvian.
package understand

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
)

// ---------- words in Latvian ----------

// latvian maps Latvian words (and their common forms) to the English tag
// words the catalog stores.
var latvian = map[string]string{
	"suns": "dog", "suņi": "dog", "suņa": "dog", "kucēns": "dog", "kaķis": "cat", "kaķi": "cat", "kaķēns": "cat",
	"putns": "bird", "putni": "bird", "zirgs": "horse", "zirgi": "horse", "govs": "cow", "aita": "sheep", "zivs": "fish",
	"cilvēks": "person", "cilvēki": "people", "bērns": "child", "bērni": "children", "mazulis": "baby", "zīdainis": "baby",
	"sieviete": "woman", "vīrietis": "man", "ģimene": "family", "draugi": "friends", "seja": "face", "portrets": "portrait",
	"līgava": "bride", "līgavainis": "groom", "kāzas": "wedding", "kāzu": "wedding", "svētki": "celebration", "ballīte": "party",
	"dzimšanas": "birthday", "dzimšanasdiena": "birthday", "torte": "cake", "kūka": "cake", "ēdiens": "food", "galds": "table",
	"saulriets": "sunset", "saullēkts": "sunset", "saule": "sun", "nakts": "night", "tumsa": "dark", "debesis": "sky",
	"mākoņi": "clouds", "lietus": "rain", "sniegs": "snow", "ziema": "winter", "vasara": "summer", "pavasaris": "spring",
	"rudens": "autumn", "jūra": "sea", "jūrmala": "beach", "pludmale": "beach", "ezers": "lake", "upe": "river", "ūdens": "water",
	"mežs": "forest", "koki": "trees", "koks": "tree", "zāle": "grass", "daba": "nature", "zaļumi": "greenery", "ziedi": "flowers",
	"zieds": "flower", "puķes": "flowers", "kalni": "mountains", "kalns": "mountain", "lauks": "field", "dārzs": "garden",
	"pilsēta": "city", "iela": "street", "māja": "house", "ēka": "building", "baznīca": "church", "pils": "castle",
	"tilts": "bridge", "auto": "car", "mašīna": "car", "automašīna": "car", "velosipēds": "bicycle", "laiva": "boat",
	"kuģis": "ship", "lidmašīna": "airplane", "vilciens": "train", "sports": "sport", "futbols": "football",
	"koncerts": "concert", "mūzika": "music", "skatuve": "stage", "teātris": "theatre", "melnbalts": "black-and-white",
	"melnbaltas": "black-and-white", "gaišs": "bright", "telpa": "indoors", "ārā": "outdoors", "dokuments": "document",
	"teksts": "text", "ekrānuzņēmums": "screenshot", "karte": "map", "grāmata": "book", "ziemassvētki": "christmas",
	"jāņi": "midsummer", "līgo": "midsummer", "ugunskurs": "bonfire", "uguņošana": "fireworks", "dzīvnieks": "animal",
	"dzīvnieki": "animals", "ainava": "landscape",
}

func init() { query.SetWordExpander(Expand) }

// Expand returns the words a search word should also match in the tags:
// itself and its English meaning when it is Latvian.
func Expand(word string) []string {
	w := strings.ToLower(word)
	out := []string{w}
	if en, ok := latvian[w]; ok {
		out = append(out, en)
	}
	return out
}

// ---------- Ollama (optional local vision model) ----------

// Ollama talks to a local Ollama server (https://ollama.com), which runs
// vision models such as moondream or llava on this computer.
type Ollama struct {
	URL    string // default http://127.0.0.1:11434
	Model  string // default: the first vision model installed
	Client *http.Client
}

func (o *Ollama) base() string {
	if o.URL != "" {
		return strings.TrimRight(o.URL, "/")
	}
	if u := os.Getenv("OLLAMA_HOST"); u != "" {
		if !strings.HasPrefix(u, "http") {
			u = "http://" + u
		}
		return strings.TrimRight(u, "/")
	}
	return "http://127.0.0.1:11434"
}

func (o *Ollama) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return &http.Client{Timeout: 3 * time.Minute}
}

var visionModels = []string{"moondream", "llava", "llava-phi3", "llava-llama3", "bakllava", "minicpm-v", "qwen2.5vl", "qwen2-vl", "gemma3", "llama3.2-vision", "granite3.2-vision"}

// Available reports whether Ollama runs here and has a vision model, and
// picks that model if none was chosen.
func (o *Ollama) Available() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", o.base()+"/api/tags", nil)
	resp, err := o.client().Do(req)
	if err != nil {
		return "", errors.New("Ollama isn't running on this computer (get it from ollama.com, then: ollama pull moondream)")
	}
	defer resp.Body.Close()
	var r struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", err
	}
	if o.Model != "" {
		for _, m := range r.Models {
			if m.Name == o.Model || strings.TrimSuffix(m.Name, ":latest") == o.Model {
				return o.Model, nil
			}
		}
		return "", fmt.Errorf("the model %q isn't installed (ollama pull %s)", o.Model, o.Model)
	}
	for _, want := range visionModels {
		for _, m := range r.Models {
			if strings.HasPrefix(m.Name, want) {
				o.Model = m.Name
				return o.Model, nil
			}
		}
	}
	return "", errors.New("no vision model in Ollama: run  ollama pull moondream  (small) or  ollama pull llava")
}

const prompt = "List the main things visible in this photo: people, animals, objects, places, events and the kind of scene. " +
	"Answer with 3 to 10 single English words or short terms, lower case, separated by commas, and nothing else."

var reWord = regexp.MustCompile(`^[a-z][a-z \-]{1,24}$`)

// Describe asks the model for words describing a picture (JPEG bytes).
func (o *Ollama) Describe(jpg []byte) ([]string, error) {
	body, _ := json.Marshal(map[string]any{
		"model": o.Model, "prompt": prompt, "stream": false,
		"images":  []string{base64.StdEncoding.EncodeToString(jpg)},
		"options": map[string]any{"temperature": 0},
	})
	resp, err := o.client().Post(o.base()+"/api/generate", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Response string `json:"response"`
		Error    string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	if r.Error != "" {
		return nil, errors.New(r.Error)
	}
	return parseWords(r.Response), nil
}

func parseWords(s string) []string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("\n", ",", ";", ",", ".", ",", "*", "", "- ", ",", "•", ",").Replace(s)
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		w := strings.TrimSpace(strings.Trim(part, `"' `))
		w = strings.TrimPrefix(w, "a ")
		w = strings.TrimPrefix(w, "the ")
		w = strings.ReplaceAll(w, " ", "-")
		if !reWord.MatchString(w) || seen[w] || len(out) >= 12 {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// ---------- running over the catalog ----------

// Options control Run.
type Options struct {
	Roots    map[string]string // connected drives (files are read there when no preview is saved)
	DriveID  string
	Model    *Ollama // nil: colour tags only
	Redo     bool    // describe photos again even if they have model words
	Limit    int     // stop after this many photos (0 = all)
	Progress func(done, total int, name string)
}

// Result of a run.
type Result struct {
	Photos    int    `json:"photos"`
	Tagged    int    `json:"tagged"`
	Described int    `json:"described"` // by the vision model
	Skipped   int    `json:"skipped"`   // no preview and drive not connected
	Model     string `json:"model,omitempty"`
	Error     string `json:"error,omitempty"`
}

// modelMark is stored as a tag to remember a photo was described by a model.
const modelMark = "~ai"

// Run tags the photos of every drive. Saved previews are used, so photos on
// unplugged drives are covered too when their previews were kept (scan with
// --thumbs all or large); otherwise the files are read on connected drives.
func Run(store *catalog.Store, opt Options) (Result, error) {
	var res Result
	if opt.Model != nil {
		m, err := opt.Model.Available()
		if err != nil {
			return res, err
		}
		res.Model = m
	}
	type job struct {
		drive string
		idx   int
	}
	lists := map[string][]catalog.Entry{}
	var jobs []job
	for _, d := range store.Drives() {
		if opt.DriveID != "" && d.ID != opt.DriveID {
			continue
		}
		es, err := store.Entries(d.ID)
		if err != nil {
			return res, err
		}
		cp := append([]catalog.Entry(nil), es...)
		lists[d.ID] = cp
		for i, e := range cp {
			if e.IsDir || !media.IsPhoto(e.Ext()) {
				continue
			}
			res.Photos++
			has := e.Tags != "" && !opt.Redo
			if opt.Model != nil {
				has = strings.Contains(" "+e.Tags+" ", " "+modelMark+" ") && !opt.Redo
			}
			if has {
				continue
			}
			jobs = append(jobs, job{d.ID, i})
		}
	}
	if opt.Limit > 0 && len(jobs) > opt.Limit {
		jobs = jobs[:opt.Limit]
	}
	workers := runtime.NumCPU()
	if opt.Model != nil {
		workers = 1 // one model, one picture at a time
	}
	if workers > 8 {
		workers = 8
	}
	var mu sync.Mutex
	done := 0
	ch := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				e := lists[j.drive][j.idx]
				img, err := picture(store, j.drive, e, opt.Roots[j.drive])
				var words []string
				var tags []string
				if err == nil {
					tags = media.ColourTags(img)
					if opt.Model != nil {
						var buf bytes.Buffer
						_ = jpeg.Encode(&buf, media.Resize(img, 512), &jpeg.Options{Quality: 85})
						words, err = opt.Model.Describe(buf.Bytes())
						if err == nil {
							words = append(words, modelMark)
						}
					}
				}
				mu.Lock()
				switch {
				case img == nil:
					res.Skipped++
				default:
					old := strings.Fields(e.Tags)
					if tags != nil {
						old = media.WithoutColourTags(old) // fresh colour tags replace the old ones
					}
					if len(words) > 0 && opt.Redo {
						old = nil // described again: the model's new words replace its old ones
					}
					lists[j.drive][j.idx].Tags = media.MergeTags(old, tags, words)
					res.Tagged++
					if len(words) > 0 {
						res.Described++
					}
					if err != nil && res.Error == "" {
						res.Error = err.Error()
					}
				}
				done++
				if opt.Progress != nil {
					opt.Progress(done, len(jobs), e.Path)
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()
	for id, es := range lists {
		if err := store.SaveEntries(id, es); err != nil {
			return res, err
		}
	}
	return res, nil
}

// picture gets a photo's preview: the saved one if there is one, else from
// the file on a connected drive.
func picture(store *catalog.Store, drive string, e catalog.Entry, root string) (image.Image, error) {
	if e.Thumb {
		if f, err := os.Open(store.ThumbPath(drive, e.Path)); err == nil {
			img, err := jpeg.Decode(f)
			f.Close()
			if err == nil {
				return img, nil
			}
		}
	}
	if root == "" || !media.Decodable(e.Ext()) {
		return nil, errors.New("no preview")
	}
	img, _, err := media.Preview(filepath.Join(root, filepath.FromSlash(e.Path)), e.Ext(), 512)
	if err != nil {
		return nil, err
	}
	return img, nil
}

// Words lists the tag words in the catalog with how many photos have each,
// most common first – for suggestions in the search box.
func Words(store *catalog.Store) []WordCount {
	counts := map[string]int{}
	for _, d := range store.Drives() {
		es, _ := store.Entries(d.ID)
		for _, e := range es {
			for _, t := range strings.Fields(e.Tags) {
				if t != modelMark {
					counts[t]++
				}
			}
		}
	}
	out := make([]WordCount, 0, len(counts))
	for w, n := range counts {
		out = append(out, WordCount{w, n})
	}
	sortWords(out)
	return out
}

// WordCount is a tag word and how many photos have it.
type WordCount struct {
	Word  string `json:"word"`
	Count int    `json:"count"`
}

func sortWords(ws []WordCount) {
	sort.Slice(ws, func(i, j int) bool {
		if ws[i].Count != ws[j].Count {
			return ws[i].Count > ws[j].Count
		}
		return ws[i].Word < ws[j].Word
	})
}
