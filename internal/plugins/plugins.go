// Package plugins lets other programs extend Drive Atlas without changing
// it:
//
//   - Commands: a program named drive-atlas-plugin-<name> (in the catalog's "plugins"
//     folder, or anywhere on PATH) becomes `drive-atlas <name>`, like git's
//     subcommands. It gets DRIVE_ATLAS_HOME (the catalog folder) and DRIVE_ATLAS_VERSION.
//   - Hooks: programs in <catalog>/hooks/<event>/ run after an event, with
//     the details as JSON on standard input. Events: drive-connected,
//     scan-done, offload-done, plan-applied. A hook that fails or takes
//     longer than a minute is reported, never fatal.
//
// The catalog's files (drives.json, files/*.jsonl.gz) are plain JSON, so a
// plugin can read everything Drive Atlas knows.
package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Events a hook can listen to.
var Events = []string{"drive-connected", "scan-done", "offload-done", "plan-applied"}

func runnable(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".exe", ".bat", ".cmd", ".com":
			return true
		}
		return false
	}
	return st.Mode()&0o111 != 0
}

// Plugin is an installed command plugin.
type Plugin struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// List returns the command plugins found in the catalog's plugins folder
// and on PATH (the catalog folder wins for duplicate names).
// Prefix starts the file name of every plugin program, e.g.
// drive-atlas-plugin-hello (drive-atlas-plugin-hello.exe on Windows).
const Prefix = "drive-atlas-plugin-"

func List(home string) []Plugin {
	seen := map[string]bool{}
	var out []Plugin
	dirs := []string{filepath.Join(home, "plugins")}
	dirs = append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			n := e.Name()
			if !strings.HasPrefix(n, Prefix) {
				continue
			}
			name := strings.TrimPrefix(n, Prefix)
			if runtime.GOOS == "windows" {
				name = strings.TrimSuffix(name, filepath.Ext(name))
			}
			if name == "" || seen[name] || !runnable(filepath.Join(dir, n)) {
				continue
			}
			seen[name] = true
			out = append(out, Plugin{Name: name, Path: filepath.Join(dir, n)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Find returns the command plugin for a name, if one is installed.
func Find(home, name string) (Plugin, bool) {
	if strings.ContainsAny(name, `/\`) || name == "" {
		return Plugin{}, false
	}
	for _, p := range List(home) {
		if p.Name == name {
			return p, true
		}
	}
	return Plugin{}, false
}

// Run runs a command plugin attached to this terminal and returns its exit code.
func Run(p Plugin, home, version string, args []string) (int, error) {
	cmd := hidecmd.Command(p.Path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "DRIVE_ATLAS_HOME="+home, "DRIVE_ATLAS_VERSION="+version)
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// HookResult reports one hook run.
type HookResult struct {
	Hook   string `json:"hook"`
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
}

// Hooks lists the hook programs for an event.
func Hooks(home, event string) []string {
	dir := filepath.Join(home, "hooks", event)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if !strings.HasPrefix(e.Name(), ".") && runnable(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// Fire runs the hooks for an event with payload as JSON on stdin, one after
// another, and reports what happened. It is quiet when there are none.
func Fire(home, version, event string, payload any) []HookResult {
	hooks := Hooks(home, event)
	if len(hooks) == 0 {
		return nil
	}
	body, err := json.Marshal(map[string]any{"event": event, "time": time.Now(), "data": payload})
	if err != nil {
		return []HookResult{{Hook: event, Output: err.Error()}}
	}
	var out []HookResult
	for _, h := range hooks {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		cmd := hidecmd.CommandContext(ctx, h)
		cmd.Stdin = bytes.NewReader(body)
		cmd.Env = append(os.Environ(), "DRIVE_ATLAS_HOME="+home, "DRIVE_ATLAS_VERSION="+version, "DRIVE_ATLAS_EVENT="+event)
		var buf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &buf, &buf
		err := cmd.Run()
		cancel()
		r := HookResult{Hook: filepath.Base(h), OK: err == nil, Output: strings.TrimSpace(tail(buf.String(), 2000))}
		if err != nil && r.Output == "" {
			r.Output = err.Error()
		}
		out = append(out, r)
		logHook(home, event, r)
	}
	return out
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func logHook(home, event string, r HookResult) {
	f, err := os.OpenFile(filepath.Join(home, "hooks.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	status := "ok"
	if !r.OK {
		status = "FAILED"
	}
	fmt.Fprintf(f, "%s %s %s %s: %s\n", time.Now().Format(time.RFC3339), event, r.Hook, status, strings.ReplaceAll(r.Output, "\n", " | "))
}
