package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/understand"
)

func cmdUnderstand(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("understand", flag.ContinueOnError)
	ai := fs.Bool("ai", false, "also describe photos with a local vision model (Ollama)")
	model := fs.String("model", "", "Ollama model (default: the first vision model installed, e.g. moondream)")
	drive := fs.String("drive", "", "only this drive")
	limit := fs.Int("limit", 0, "stop after this many photos (0 = all)")
	redo := fs.Bool("redo", false, "describe photos again")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	id, err := driveID(st, *drive)
	if err != nil {
		return err
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	opt := understand.Options{Roots: roots, DriveID: id, Limit: *limit, Redo: *redo, Progress: progressLine(term.IsTerminal())}
	if *ai {
		opt.Model = &understand.Ollama{Model: *model}
	}
	res, err := understand.Run(st, opt)
	if term.IsTerminal() {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	fmt.Printf("✔ %d of %d photos tagged", res.Tagged, res.Photos)
	if res.Described > 0 {
		fmt.Printf(", %d described by %s", res.Described, res.Model)
	}
	fmt.Println()
	if res.Skipped > 0 {
		fmt.Printf("  %d skipped: no saved preview and the drive isn't connected (scan with --thumbs all to cover unplugged drives)\n", res.Skipped)
	}
	if res.Error != "" {
		fmt.Println("  note:", res.Error)
	}
	if !*ai {
		if _, err := (&understand.Ollama{}).Available(); err == nil {
			fmt.Println("A local vision model is installed: add --ai to find dogs, weddings, mountains…")
		}
	}
	fmt.Println(`Search:  drive-atlas search sunset   ·  drive-atlas search tag:dog   ·  Latvian works too: drive-atlas search saulriets`)
	return nil
}

func cmdWords(st *catalog.Store, args []string) error {
	ws := understand.Words(st)
	if len(ws) == 0 {
		fmt.Println("No photo words yet: run  drive-atlas understand  (add --ai with a local vision model)")
		return nil
	}
	for i, w := range ws {
		if i >= 60 {
			fmt.Printf("… %d more\n", len(ws)-i)
			break
		}
		fmt.Printf("  %-22s %d\n", w.Word, w.Count)
	}
	return nil
}

func cmdIndexDesktop(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("index-desktop", flag.ContinueOnError)
	dir := fs.String("dir", "", "where to put the pages (default: Documents/Drive Atlas index)")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	res, err := understand.WriteDesktopIndex(st, *dir)
	if err != nil {
		return err
	}
	fmt.Printf("✔ %d pages for %d files in %s (%d old pages removed)\n", res.Pages, res.Files, res.Dir, res.Removed)
	fmt.Println("Spotlight, Windows Search and KDE/GNOME search index this folder, so they find files on unplugged drives.")
	fmt.Println("Run it again after scanning to keep it up to date.")
	return nil
}
