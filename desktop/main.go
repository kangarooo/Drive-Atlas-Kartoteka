// Command drive-atlas-window is the Drive Atlas window app: a real app
// window (with its own icon in the taskbar or Dock) that shows the same
// screens as before, without a web browser and without opening a network
// port – the window hands its requests straight to Drive Atlas (Wails).
//
// It lives in its own Go module because it needs the system's web view
// (WebView2 on Windows, WKWebView on macOS, WebKitGTK on Linux) and Go 1.26;
// the terminal version stays a single dependency-free program.
package main

import (
	_ "embed"
	"fmt"
	"net/http"
	"os"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/web"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Version is set at build time.
var Version = "dev"

//go:embed icon.png
var icon []byte

func main() {
	handler, startErr := pages()
	handler, testing := selftest(handler)
	var win *application.WebviewWindow
	app := application.New(application.Options{
		Name:        "Drive Atlas",
		Description: "A card index for all your drives",
		Icon:        icon,
		Assets:      application.AssetOptions{Handler: handler},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		Windows:     application.WindowsOptions{},
		SingleInstance: singleInstance(testing, &application.SingleInstanceOptions{
			UniqueID: "lv.astravita.driveatlas",
			// Started again from the menu or a shortcut: bring the open window forward.
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if win != nil {
					win.Restore()
					win.Show()
					win.Focus()
				}
			},
		}),
	})
	win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "Drive Atlas",
		Width:            1320,
		Height:           880,
		MinWidth:         860,
		MinHeight:        560,
		URL:              "/",
		BackgroundColour: application.NewRGB(246, 247, 249),
		DevToolsEnabled:  Version == "dev",
	})
	if startErr != nil {
		fmt.Fprintln(os.Stderr, "Drive Atlas:", startErr)
	}
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "Drive Atlas:", err)
		os.Exit(1)
	}
}

// pages opens the catalog and returns the app's screens; if the catalog
// can't be opened, a page that says why.
func pages() (http.Handler, error) {
	home, err := catalog.DefaultHome()
	var st *catalog.Store
	if err == nil {
		st, err = catalog.Open(home)
	}
	if err != nil {
		msg := err.Error()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><body style='font:16px system-ui;padding:40px'>"+
				"<h2>Drive Atlas could not start</h2><pre>%s</pre></body>", htmlEscape(msg))
		}), err
	}
	return web.Handler(st, web.Options{Version: Version}), nil
}

func htmlEscape(s string) string {
	out := make([]rune, 0, len(s))
	for _, c := range s {
		switch c {
		case '<':
			out = append(out, []rune("&lt;")...)
		case '>':
			out = append(out, []rune("&gt;")...)
		case '&':
			out = append(out, []rune("&amp;")...)
		default:
			out = append(out, c)
		}
	}
	return string(out)
}

// singleInstance leaves out the single-instance lock in the self-test, so a
// test can run next to an open Drive Atlas, and where it can't work.
func singleInstance(testing bool, o *application.SingleInstanceOptions) *application.SingleInstanceOptions {
	// On Linux the lock needs the desktop's session bus (D-Bus); without one
	// (a bare X session, ssh) Wails would stop the app, so do without the lock.
	if testing || !sessionBusAvailable() {
		return nil
	}
	return o
}
