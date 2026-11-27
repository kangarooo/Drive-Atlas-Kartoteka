package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/publish"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
)

func presetNames() string {
	var b strings.Builder
	for _, p := range publish.Presets {
		fmt.Fprintf(&b, "\n  %-10s %s", p.Name, p.Note)
	}
	return b.String()
}

func cmdExport(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	preset := fs.String("preset", "web", "size preset:"+presetNames())
	sizePx := fs.Int("size", 0, "long side in pixels (overrides the preset's size)")
	quality := fs.Int("quality", 0, "JPEG quality 1–100 (default: the preset's)")
	fmtOut := fs.String("format", "jpg", "jpg or png")
	wm := fs.String("watermark", "", "PNG logo to put on every picture")
	wmPos := fs.String("wm-pos", "br", "watermark position: br, bl, tr, tl, center")
	wmSize := fs.Int("wm-size", 20, "watermark width as % of the picture width")
	wmOp := fs.Int("wm-opacity", 70, "watermark opacity 1–100")
	keepGPS := fs.Bool("keep-gps", false, "keep the GPS location in the copies (removed by default)")
	strip := fs.Bool("strip-all", false, "no metadata at all in the copies")
	rec := fs.Bool("r", false, "also photos in sub-folders (kept as sub-folders)")
	only := fs.String("only", "", "only photos matching these search words, e.g. \"date:2024-06\"")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: drive-atlas export <drive>:<folder> <new folder for the copies> [--preset web] [--watermark logo.png] [-r]")
	}
	p, ok := publish.FindPreset(*preset)
	if !ok {
		return errors.New("unknown preset; choose one of:" + presetNames())
	}
	if *sizePx > 0 {
		p.Long = *sizePx
	}
	if *quality > 0 {
		p.Quality = *quality
	}
	d, folder, err := driveFolder(st, pos[0])
	if err != nil {
		return err
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	root, ok := roots[d.ID]
	if !ok {
		return errors.New(d.Label + " is not connected; exporting needs the original photos")
	}
	opt := publish.Options{Preset: p, Format: *fmtOut, KeepGPS: *keepGPS, StripAll: *strip, Recursive: *rec, Filter: *only}
	if *wm != "" {
		opt.Watermark = &publish.Watermark{File: *wm, Position: *wmPos, Size: *wmSize, Opacity: *wmOp}
	}
	tty := term.IsTerminal()
	opt.Progress = func(done, total int, name string) {
		if tty {
			fmt.Fprintf(os.Stderr, "\r  %d/%d  %s\x1b[K", done, total, name)
		}
	}
	res, err := publish.Export(st, d.ID, root, folder, pos[1], opt)
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	var total int64
	for _, it := range res.Items {
		total += it.Bytes
		if it.Error != "" {
			fmt.Printf("  ✗ %s: %s\n", it.Source, it.Error)
		}
	}
	fmt.Printf("✔ %d copies (%s) in %s", res.Done, format.Size(total), res.Target)
	if res.Failed > 0 {
		fmt.Printf(" · %d failed", res.Failed)
	}
	fmt.Println()
	gps := "GPS location removed"
	if *keepGPS {
		gps = "GPS location kept"
	}
	if *strip {
		gps = "all metadata removed"
	}
	fmt.Printf("  %s · originals untouched\n", gps)
	fmt.Println("Upload:  drive-atlas publish wordpress " + res.Target + " --site https://… --user …")
	fmt.Println("         drive-atlas publish rclone " + res.Target + " <remote>:<path>")
	return nil
}

func cmdPublish(st *catalog.Store, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: drive-atlas publish wordpress <folder> --site https://example.com --user <name>   ·   drive-atlas publish rclone <folder> <remote>:<path>")
	}
	switch args[0] {
	case "rclone":
		if len(args) != 3 {
			return errors.New("usage: drive-atlas publish rclone <folder> <remote>:<path>   (remotes: rclone listremotes)")
		}
		return publish.Rclone(args[1], args[2], os.Stdout)
	case "wordpress", "wp":
	default:
		return fmt.Errorf("unknown target %q: use wordpress or rclone", args[0])
	}
	fs := flag.NewFlagSet("publish wordpress", flag.ContinueOnError)
	site := fs.String("site", os.Getenv("DRIVE_ATLAS_WP_SITE"), "site address, e.g. https://example.com (or $DRIVE_ATLAS_WP_SITE)")
	user := fs.String("user", os.Getenv("DRIVE_ATLAS_WP_USER"), "WordPress user name (or $DRIVE_ATLAS_WP_USER)")
	pass := fs.String("app-password", "", "application password (better: $DRIVE_ATLAS_WP_PASSWORD, so it isn't in your shell history)")
	status := fs.String("status", "draft", "post status: draft, publish, private or pending")
	title := fs.String("title", "", "post title (when uploading one folder)")
	category := fs.String("category", "", "category for every post (default: the folder above each gallery)")
	pos, err := parseFlags(fs, args[1:])
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: drive-atlas publish wordpress <folder of copies> --site https://… --user …")
	}
	pw := *pass
	if pw == "" {
		pw = os.Getenv("DRIVE_ATLAS_WP_PASSWORD")
	}
	if *site == "" || *user == "" || pw == "" {
		return errors.New("needs --site, --user and an application password ($DRIVE_ATLAS_WP_PASSWORD).\nMake one in WordPress: Users → Profile → Application Passwords")
	}
	res, err := publish.FromDir(pos[0])
	if err != nil {
		return err
	}
	wp := &publish.WordPress{Site: *site, User: *user, Password: pw}
	name, err := wp.Check()
	if err != nil {
		return err
	}
	fmt.Printf("Signed in to %s as %s. Uploading %d pictures…\n", *site, name, len(res.Items))
	tty := term.IsTerminal()
	gs, err := wp.Upload(res, publish.UploadOptions{Status: *status, Title: *title, Category: *category,
		Progress: func(done, total int, n string) {
			if tty {
				fmt.Fprintf(os.Stderr, "\r  %d/%d\x1b[K", done, total)
			}
		}})
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	for _, g := range gs {
		if g.Error != "" {
			fmt.Printf("  ✗ %s: %s (%d pictures uploaded)\n", g.Title, g.Error, g.Media)
			continue
		}
		cat := ""
		if g.Category != "" {
			cat = " in " + g.Category
		}
		fmt.Printf("  ✔ %s: %d pictures, %s post%s  %s\n", g.Title, g.Media, *status, cat, g.Link)
	}
	if *status == "draft" {
		fmt.Println("Posts are drafts: look at them in WordPress, then publish.")
	}
	return nil
}
