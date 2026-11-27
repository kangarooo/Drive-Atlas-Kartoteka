// Command drive-atlas-window starts the Drive Atlas window app: double-click it and the
// app opens in your web browser. It stops by itself a little while after the
// last window is closed.
//
// On Windows it is built with -ldflags -H=windowsgui so no console appears.
package main

import (
	"fmt"
	"os"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/opener"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/web"
)

// Version is set at build time.
var Version = "dev"

func main() {
	home, err := catalog.DefaultHome()
	if err == nil {
		var st *catalog.Store
		if st, err = catalog.Open(home); err == nil {
			err = web.Run(st, web.Options{OpenBrowser: true, AutoQuit: true, Version: Version,
				Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f, a...) }})
		}
	}
	if err != nil {
		report(err)
		os.Exit(1)
	}
}

// report shows an error even without a console: it writes a small page and
// opens it in the browser.
func report(err error) {
	fmt.Fprintln(os.Stderr, "Drive Atlas:", err)
	f, ferr := os.CreateTemp("", "drive-atlas-error-*.html")
	if ferr != nil {
		return
	}
	fmt.Fprintf(f, "<!doctype html><meta charset=utf-8><title>Drive Atlas</title><body style='font:16px system-ui;padding:40px'>"+
		"<h2>Drive Atlas could not start</h2><pre>%s</pre></body>", htmlEscape(err.Error()))
	f.Close()
	_ = opener.Open(f.Name())
}

func htmlEscape(s string) string {
	r := []rune{}
	for _, c := range s {
		switch c {
		case '<':
			r = append(r, []rune("&lt;")...)
		case '>':
			r = append(r, []rune("&gt;")...)
		case '&':
			r = append(r, []rune("&amp;")...)
		default:
			r = append(r, c)
		}
	}
	return string(r)
}
