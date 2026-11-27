package main

import (
	"fmt"
	"path/filepath"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/plugins"
)

// fireHooks runs the hooks for an event and reports failures.
func fireHooks(st *catalog.Store, event string, payload any) {
	for _, r := range plugins.Fire(st.Home, Version, event, payload) {
		if !r.OK {
			fmt.Printf("  hook %s/%s failed: %s\n", event, r.Hook, r.Output)
		}
	}
}

func cmdPlugins(st *catalog.Store, args []string) error {
	ps := plugins.List(st.Home)
	fmt.Println(color("Command plugins", "\x1b[1m") + " (programs named drive-atlas-plugin-<name>; run as drive-atlas <name>)")
	if len(ps) == 0 {
		fmt.Printf("  none – put programs in %s or on your PATH\n", filepath.Join(st.Home, "plugins"))
	}
	for _, p := range ps {
		fmt.Printf("  drive-atlas %-16s %s\n", p.Name, p.Path)
	}
	fmt.Println(color("\nHooks", "\x1b[1m") + " (programs run after an event, with the details as JSON on stdin)")
	for _, ev := range plugins.Events {
		hs := plugins.Hooks(st.Home, ev)
		fmt.Printf("  %-16s %s\n", ev, filepath.Join(st.Home, "hooks", ev))
		for _, h := range hs {
			fmt.Printf("    • %s\n", filepath.Base(h))
		}
	}
	fmt.Println("\nThe catalog itself is plain JSON (drives.json, files/<drive>.jsonl.gz) for plugins to read. Log: hooks.log")
	return nil
}
