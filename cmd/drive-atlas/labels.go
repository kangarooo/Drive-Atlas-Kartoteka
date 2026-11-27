package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/opener"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/qr"
)

func cmdQRLabel(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("qr-label", flag.ContinueOnError)
	out := fs.String("out", "", "where to save the printable page (default: drive-labels.html in the current folder)")
	open := fs.Bool("open", true, "open the page to print it")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	var ds []catalog.Drive
	if len(pos) == 0 {
		for _, d := range st.Drives() {
			if d.Folder == "" {
				ds = append(ds, d) // labels are for drives, not folders on this computer
			}
		}
	}
	for _, ref := range pos {
		d, err := st.FindDrive(ref)
		if err != nil {
			return err
		}
		ds = append(ds, d)
	}
	if len(ds) == 0 {
		return fmt.Errorf("no drives to label")
	}
	page, err := qr.LabelsHTML(ds)
	if err != nil {
		return err
	}
	p := *out
	if p == "" {
		p = "drive-labels.html"
	}
	if p, err = filepath.Abs(p); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(page), 0o644); err != nil {
		return err
	}
	fmt.Printf("✔ %d labels in %s – print it and cut them out\n", len(ds), p)
	if *open {
		_ = opener.Open(p)
	}
	return nil
}
