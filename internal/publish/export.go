// Package publish makes copies of photos ready to share – resized,
// converted, watermarked, with the GPS location removed – and uploads them
// to WordPress (one gallery post per folder) or, through rclone, to S3,
// Backblaze, Google Drive and the like. Originals are never changed.
package publish

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/media"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/query"
)

// Preset is a ready-made output size.
type Preset struct {
	Name    string `json:"name"`
	Long    int    `json:"long"`    // long side in pixels (0 = original)
	AspectW int    `json:"aspectW"` // crop to this aspect ratio (0 = keep)
	AspectH int    `json:"aspectH"`
	Quality int    `json:"quality"`
	Note    string `json:"note"`
}

// Presets offered everywhere.
var Presets = []Preset{
	{Name: "web", Long: 2048, Quality: 85, Note: "websites and sharing: 2048 px long side"},
	{Name: "wordpress", Long: 2560, Quality: 82, Note: "WordPress: 2560 px, the size WordPress keeps as the original"},
	{Name: "instagram", Long: 1350, AspectW: 4, AspectH: 5, Quality: 90, Note: "Instagram portrait 1080×1350 (4:5, centre crop)"},
	{Name: "square", Long: 1080, AspectW: 1, AspectH: 1, Quality: 90, Note: "square 1080×1080 (centre crop)"},
	{Name: "email", Long: 1280, Quality: 80, Note: "small enough to e-mail: 1280 px"},
	{Name: "full", Long: 0, Quality: 92, Note: "original size, re-saved as JPEG"},
}

// FindPreset returns a preset by name.
func FindPreset(name string) (Preset, bool) {
	for _, p := range Presets {
		if strings.EqualFold(p.Name, name) {
			return p, true
		}
	}
	return Preset{}, false
}

// Watermark is a PNG logo placed on every picture.
type Watermark struct {
	File     string `json:"file"`     // PNG with transparency
	Position string `json:"position"` // br (default), bl, tr, tl, center
	Size     int    `json:"size"`     // width as % of the picture width (default 20)
	Opacity  int    `json:"opacity"`  // 1–100 (default 70)
}

// Options control an export.
type Options struct {
	Preset    Preset
	Format    string // "jpg" (default) or "png"
	Watermark *Watermark
	KeepGPS   bool // keep the location in the copies (default: removed)
	StripAll  bool // no metadata at all in the copies
	Recursive bool
	Filter    string // search words selecting the photos
	Progress  func(done, total int, name string)
}

// Item is one exported picture.
type Item struct {
	Source string `json:"source"` // catalog path on the drive
	Output string `json:"output"` // file written
	Folder string `json:"folder"` // sub-folder inside the target (for galleries)
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int64  `json:"bytes"`
	Error  string `json:"error,omitempty"`
}

// Result of an export.
type Result struct {
	Target string `json:"target"`
	Items  []Item `json:"items"`
	Done   int    `json:"done"`
	Failed int    `json:"failed"`
}

// Export writes publishable copies of the photos in folder (on a connected
// drive whose root is root) into target, keeping the sub-folder structure.
// target must be empty or not exist; existing files are never overwritten.
func Export(store *catalog.Store, driveID, root, folder, target string, opt Options) (Result, error) {
	if opt.Format == "" {
		opt.Format = "jpg"
	}
	if opt.Format != "jpg" && opt.Format != "png" {
		return Result{}, errors.New("format must be jpg or png")
	}
	if opt.Preset.Quality <= 0 {
		opt.Preset.Quality = 85
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return Result{}, err
	}
	src := filepath.Join(root, filepath.FromSlash(strings.Trim(folder, "/")))
	// The copies go into a new or empty folder, which must not hold the
	// photos being exported (that would mix copies with originals).
	if ents, err := os.ReadDir(target); err == nil && len(ents) > 0 {
		return Result{}, errors.New(target + " is not empty; choose a new folder for the copies")
	}
	if inside(src, target) {
		return Result{}, errors.New("the target folder can't contain the photos being exported")
	}
	var logo image.Image
	if opt.Watermark != nil && opt.Watermark.File != "" {
		f, err := os.Open(opt.Watermark.File)
		if err != nil {
			return Result{}, fmt.Errorf("watermark: %w", err)
		}
		logo, err = png.Decode(f)
		f.Close()
		if err != nil {
			return Result{}, fmt.Errorf("watermark must be a PNG file: %w", err)
		}
	}
	files, err := photos(store, driveID, folder, opt)
	if err != nil {
		return Result{}, err
	}
	if len(files) == 0 {
		return Result{}, errors.New("no photos to export there")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return Result{}, err
	}
	res := Result{Target: target, Items: make([]Item, len(files))}
	used := map[string]bool{}
	for i, e := range files {
		rel := strings.TrimPrefix(e.Path, strings.Trim(folder, "/")+"/")
		if strings.Trim(folder, "/") == "" {
			rel = e.Path
		}
		out := strings.TrimSuffix(rel, path.Ext(rel)) + "." + opt.Format
		for n := 2; used[strings.ToLower(out)]; n++ { // IMG_1.CR2 and IMG_1.JPG both exported
			out = fmt.Sprintf("%s-%d.%s", strings.TrimSuffix(rel, path.Ext(rel)), n, opt.Format)
		}
		used[strings.ToLower(out)] = true
		res.Items[i] = Item{Source: e.Path, Output: filepath.Join(target, filepath.FromSlash(out)), Folder: path.Dir(rel)}
		if res.Items[i].Folder == "." {
			res.Items[i].Folder = ""
		}
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	ch := make(chan int)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch {
				it := &res.Items[i]
				srcPath := filepath.Join(root, filepath.FromSlash(it.Source))
				err := exportOne(srcPath, it, opt, logo)
				mu.Lock()
				if err != nil {
					it.Error = err.Error()
					res.Failed++
				} else {
					res.Done++
				}
				done++
				if opt.Progress != nil {
					opt.Progress(done, len(files), it.Source)
				}
				mu.Unlock()
			}
		}()
	}
	for i := range files {
		ch <- i
	}
	close(ch)
	wg.Wait()
	return res, nil
}

func inside(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// photos lists the photos to export: from a RAW+JPEG pair only the JPEG
// (the camera's own rendering), unless the filter asks for RAW.
func photos(store *catalog.Store, driveID, folder string, opt Options) ([]catalog.Entry, error) {
	es, err := store.Entries(driveID)
	if err != nil {
		return nil, err
	}
	var q query.Query
	if strings.TrimSpace(opt.Filter) != "" {
		if q, err = query.Parse(opt.Filter); err != nil {
			return nil, err
		}
	}
	folder = strings.Trim(folder, "/")
	jpegs := map[string]bool{}
	var out []catalog.Entry
	for _, e := range es {
		if e.IsDir || !media.IsPhoto(e.Ext()) || !media.Decodable(e.Ext()) {
			continue
		}
		dir := e.Dir()
		if opt.Recursive {
			if folder != "" && dir != folder && !strings.HasPrefix(dir, folder+"/") {
				continue
			}
		} else if dir != folder {
			continue
		}
		if !q.Empty() && !q.MatchEntry(e) {
			continue
		}
		if x := e.Ext(); x == "jpg" || x == "jpeg" {
			jpegs[strings.ToLower(strings.TrimSuffix(e.Path, path.Ext(e.Path)))] = true
		}
		out = append(out, e)
	}
	kept := out[:0]
	for _, e := range out {
		base := strings.ToLower(strings.TrimSuffix(e.Path, path.Ext(e.Path)))
		if media.KindOf(e.Ext()) == media.KindRaw && jpegs[base] {
			continue
		}
		kept = append(kept, e)
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Path < kept[j].Path })
	return kept, nil
}

func exportOne(src string, it *Item, opt Options, logo image.Image) error {
	if _, err := os.Lstat(it.Output); err == nil {
		return errors.New("already exists")
	}
	img, _, err := media.Full(src, strings.TrimPrefix(filepath.Ext(src), "."), 0)
	if err != nil {
		return err
	}
	out := image.Image(img)
	if p := opt.Preset; p.AspectW > 0 && p.AspectH > 0 {
		out = cropAspect(img, p.AspectW, p.AspectH)
	}
	if long := opt.Preset.Long; long > 0 {
		b := out.Bounds()
		if b.Dx() > long || b.Dy() > long {
			out = media.Resize(out, long)
		}
	}
	if logo != nil {
		out = stamp(out, logo, opt.Watermark)
	}
	var buf bytes.Buffer
	if opt.Format == "png" {
		err = png.Encode(&buf, out)
	} else {
		err = jpeg.Encode(&buf, out, &jpeg.Options{Quality: opt.Preset.Quality})
	}
	if err != nil {
		return err
	}
	data := buf.Bytes()
	if opt.Format == "jpg" && !opt.StripAll {
		if exif, _ := media.ExportExif(src, opt.KeepGPS); exif != nil && len(exif)+2 <= 0xFFFF {
			data = withExif(data, exif)
		}
	}
	if err := os.MkdirAll(filepath.Dir(it.Output), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(it.Output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(it.Output)
		return err
	}
	b := out.Bounds()
	it.Width, it.Height, it.Bytes = b.Dx(), b.Dy(), int64(len(data))
	return nil
}

// withExif puts an APP1 EXIF segment right after the JPEG's start marker.
func withExif(jpg, exif []byte) []byte {
	seg := make([]byte, 4, 4+len(exif))
	seg[0], seg[1] = 0xFF, 0xE1
	binary.BigEndian.PutUint16(seg[2:], uint16(len(exif)+2))
	seg = append(seg, exif...)
	out := make([]byte, 0, len(jpg)+len(seg))
	out = append(out, jpg[:2]...)
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

func cropAspect(img *image.RGBA, aw, ah int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w*ah > h*aw { // too wide
		nw := h * aw / ah
		x := (w - nw) / 2
		return img.SubImage(image.Rect(b.Min.X+x, b.Min.Y, b.Min.X+x+nw, b.Max.Y))
	}
	nh := w * ah / aw
	y := (h - nh) / 2
	return img.SubImage(image.Rect(b.Min.X, b.Min.Y+y, b.Max.X, b.Min.Y+y+nh))
}

func stamp(img image.Image, logo image.Image, wm *Watermark) image.Image {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	size := wm.Size
	if size <= 0 || size > 100 {
		size = 20
	}
	op := wm.Opacity
	if op <= 0 || op > 100 {
		op = 70
	}
	lw := b.Dx() * size / 100
	lb := logo.Bounds()
	if lw < 1 || lb.Dx() == 0 {
		return dst
	}
	lh := lb.Dy() * lw / lb.Dx()
	scaled := media.ResizeTo(logo, lw, lh)
	margin := b.Dx() / 50
	var x, y int
	switch wm.Position {
	case "tl":
		x, y = margin, margin
	case "tr":
		x, y = b.Dx()-lw-margin, margin
	case "bl":
		x, y = margin, b.Dy()-lh-margin
	case "center", "c":
		x, y = (b.Dx()-lw)/2, (b.Dy()-lh)/2
	default:
		x, y = b.Dx()-lw-margin, b.Dy()-lh-margin
	}
	mask := image.NewUniform(colorAlpha(op))
	draw.DrawMask(dst, image.Rect(x, y, x+lw, y+lh), scaled, image.Point{}, mask, image.Point{}, draw.Over)
	return dst
}

func colorAlpha(pct int) color.Alpha { return color.Alpha{A: uint8(pct * 255 / 100)} }

// FromDir describes the pictures in a folder of exported copies (made
// earlier with Export, or by any other program) so they can be uploaded.
func FromDir(dir string) (Result, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Result{}, err
	}
	res := Result{Target: dir}
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		default:
			return nil
		}
		rel, _ := filepath.Rel(dir, filepath.Dir(p))
		rel = filepath.ToSlash(rel)
		if rel == "." {
			rel = ""
		}
		res.Items = append(res.Items, Item{Output: p, Folder: rel})
		res.Done++
		return nil
	})
	if err == nil && len(res.Items) == 0 {
		err = errors.New("no pictures in " + dir)
	}
	return res, err
}
