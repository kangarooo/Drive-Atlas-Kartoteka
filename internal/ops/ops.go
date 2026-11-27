// Package ops carries out file changes – moves, renames, copies and new or
// emptied folders – as saved plans that can be looked at first (dry run),
// applied step by step and undone.
//
// Safety rules:
//
//   - Nothing is ever deleted. The only removals are an empty folder (rmdir)
//     and, when undoing, a copy this program made itself and nobody changed.
//   - An existing file is never overwritten; such a step fails instead.
//   - Moves stay on one drive. Between drives files are copied and checked.
//   - Steps on drives that aren't connected wait; apply the plan again later.
//   - Every applied step is written to the journal (catalog/journal.jsonl)
//     and the catalog's file list is updated, so no rescan is needed.
package ops

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// Step operations.
const (
	OpMkdir = "mkdir" // create a folder
	OpMove  = "move"  // move or rename a file or folder on one drive
	OpCopy  = "copy"  // copy a file, also to another drive (checked afterwards)
	OpRmdir = "rmdir" // remove a folder, only if it is empty
)

// Step states.
const (
	Pending = ""        // not done yet
	Waiting = "waiting" // a drive it needs is not connected
	Done    = "done"
	Failed  = "failed"
	Undone  = "undone"
)

// Step is one change.
type Step struct {
	Op      string `json:"op"`
	Drive   string `json:"drive"`             // drive ID (source drive for copy)
	From    string `json:"from,omitempty"`    // path relative to the drive's root
	ToDrive string `json:"toDrive,omitempty"` // copy target drive (default: Drive)
	To      string `json:"to,omitempty"`
	Note    string `json:"note,omitempty"` // why, in plain words
	Status  string `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
	// Made records folders a step created, so undo can remove them again.
	Made []string `json:"made,omitempty"`
}

// Target returns the drive a step writes to.
func (s Step) Target() string {
	if s.Op == OpCopy && s.ToDrive != "" {
		return s.ToDrive
	}
	return s.Drive
}

// Plan is a saved list of steps.
type Plan struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`  // "merge", "flatten", "versions", "rename", …
	Title   string    `json:"title"` // one line for lists
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated,omitempty"`
	Steps   []Step    `json:"steps"`
}

// Counts summarises step states.
func (p Plan) Counts() map[string]int {
	c := map[string]int{}
	for _, s := range p.Steps {
		st := s.Status
		if st == Pending {
			st = "pending"
		}
		c[st]++
	}
	return c
}

// State is a one-word summary: new, partly done, done, undone, failed.
func (p Plan) State() string {
	c := p.Counts()
	n := len(p.Steps)
	switch {
	case n == 0:
		return "empty"
	case c[Undone] == n:
		return "undone"
	case c[Done] == n:
		return "done"
	case c[Done] == 0 && c[Undone] == 0 && c[Failed] == 0:
		return "new"
	case c[Failed] > 0 && c[Done] == 0:
		return "failed"
	}
	return "partly done"
}

// NewID returns a short random plan ID.
func NewID() string {
	var b [5]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func plansDir(store *catalog.Store) string { return filepath.Join(store.Home, "plans") }

// Save stores a plan (giving it an ID and creation time if needed).
func Save(store *catalog.Store, p *Plan) error {
	if p.ID == "" {
		p.ID = NewID()
	}
	if p.Created.IsZero() {
		p.Created = time.Now()
	}
	p.Updated = time.Now()
	if err := os.MkdirAll(plansDir(store), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(plansDir(store), p.ID+".json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(plansDir(store), p.ID+".json"))
}

// Load reads a plan by ID (or unique ID prefix).
func Load(store *catalog.Store, id string) (Plan, error) {
	ps, err := List(store)
	if err != nil {
		return Plan{}, err
	}
	var found []Plan
	for _, p := range ps {
		if p.ID == id {
			return p, nil
		}
		if strings.HasPrefix(p.ID, id) {
			found = append(found, p)
		}
	}
	if len(found) == 1 && len(id) >= 3 {
		return found[0], nil
	}
	if len(found) > 1 {
		return Plan{}, fmt.Errorf("%q matches %d plans; give more of the ID", id, len(found))
	}
	return Plan{}, fmt.Errorf("no plan %q (see `drive-atlas plans`)", id)
}

// List returns all saved plans, newest first.
func List(store *catalog.Store) ([]Plan, error) {
	ents, err := os.ReadDir(plansDir(store))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Plan
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(plansDir(store), e.Name()))
		if err != nil {
			continue
		}
		var p Plan
		if json.Unmarshal(b, &p) == nil && p.ID != "" {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// Remove deletes a saved plan (not its effects). Plans with applied steps
// can't be removed until they are undone, so undo stays possible.
func Remove(store *catalog.Store, id string) error {
	p, err := Load(store, id)
	if err != nil {
		return err
	}
	if p.Counts()[Done] > 0 {
		return errors.New("this plan has applied steps; undo it first (drive-atlas undo " + p.ID + ")")
	}
	return os.Remove(filepath.Join(plansDir(store), p.ID+".json"))
}

// Result reports what Apply or Undo did.
type Result struct {
	Done    int      `json:"done"`
	Waiting int      `json:"waiting"`
	Failed  int      `json:"failed"`
	Skipped int      `json:"skipped"`
	Lines   []string `json:"lines"` // one per step that was looked at
}

// Roots maps drive IDs to the folder their catalog paths are relative to
// (mount point + scan root) for the drives that are connected now.
type Roots map[string]string

// Abs maps a catalog path on a connected drive to a real path, refusing
// anything that would leave the drive.
func (r Roots) Abs(drive, rel string) (string, error) {
	root, ok := r[drive]
	if !ok {
		return "", errNotConnected
	}
	slash := filepath.ToSlash(rel)
	for _, part := range strings.Split(slash, "/") {
		if part == ".." {
			return "", fmt.Errorf("bad path %q", rel)
		}
	}
	clean := path.Clean("/" + slash)
	if clean == "/" {
		return "", fmt.Errorf("bad path %q", rel)
	}
	return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(clean, "/"))), nil
}

var errNotConnected = errors.New("drive not connected")

// Check validates a plan before it is saved or applied: known operations,
// relative paths and no step writing twice to the same place.
func Check(p Plan) error {
	seen := map[string]int{}
	for i, s := range p.Steps {
		switch s.Op {
		case OpMkdir, OpRmdir:
			if s.From == "" && s.To == "" {
				return fmt.Errorf("step %d: no folder", i+1)
			}
		case OpMove, OpCopy:
			if s.From == "" || s.To == "" {
				return fmt.Errorf("step %d: %s needs from and to", i+1, s.Op)
			}
			k := s.Target() + "|" + strings.ToLower(s.To)
			if j, ok := seen[k]; ok {
				return fmt.Errorf("steps %d and %d both write %s", j+1, i+1, s.To)
			}
			seen[k] = i
		default:
			return fmt.Errorf("step %d: unknown operation %q", i+1, s.Op)
		}
		if s.Drive == "" {
			return fmt.Errorf("step %d: no drive", i+1)
		}
	}
	return nil
}

func folderOf(s Step) string {
	if s.To != "" {
		return s.To
	}
	return s.From
}

// Describe returns a one-line description of a step.
func Describe(s Step, label func(string) string) string {
	switch s.Op {
	case OpMkdir:
		return "new folder  " + label(s.Drive) + ":" + folderOf(s)
	case OpRmdir:
		return "remove empty folder  " + label(s.Drive) + ":" + folderOf(s)
	case OpCopy:
		return "copy  " + label(s.Drive) + ":" + s.From + "  →  " + label(s.Target()) + ":" + s.To
	}
	if path.Dir(s.From) == path.Dir(s.To) {
		return "rename  " + label(s.Drive) + ":" + s.From + "  →  " + path.Base(s.To)
	}
	return "move  " + label(s.Drive) + ":" + s.From + "  →  " + s.To
}

// Apply carries out the pending (and waiting, and failed) steps whose drives
// are connected. With dry set nothing changes; the result says what would
// happen. The plan is saved with each step's new state.
func Apply(store *catalog.Store, p *Plan, roots Roots, dry bool) (Result, error) {
	if err := Check(*p); err != nil {
		return Result{}, err
	}
	var res Result
	label := labeler(store)
	ed := newEditor(store)
	for i := range p.Steps {
		s := &p.Steps[i]
		if s.Status == Done || s.Status == Undone {
			continue
		}
		desc := Describe(*s, label)
		_, ok1 := roots[s.Drive]
		_, ok2 := roots[s.Target()]
		if !ok1 || !ok2 {
			if !dry {
				s.Status = Waiting
			}
			res.Waiting++
			res.Lines = append(res.Lines, "⏸ "+desc+"  (drive not connected)")
			continue
		}
		if dry {
			if err := precheck(*s, roots); err != nil {
				res.Failed++
				res.Lines = append(res.Lines, "✗ "+desc+"  ("+err.Error()+")")
			} else {
				res.Done++
				res.Lines = append(res.Lines, "• "+desc)
			}
			continue
		}
		made, err := do(*s, roots)
		s.Made = made
		if err != nil {
			s.Status, s.Error = Failed, err.Error()
			res.Failed++
			res.Lines = append(res.Lines, "✗ "+desc+"  ("+err.Error()+")")
			continue
		}
		s.Status, s.Error = Done, ""
		res.Done++
		res.Lines = append(res.Lines, "✔ "+desc)
		ed.apply(*s, false)
		_ = store.AppendJournal(catalog.JournalRecord{Op: s.Op, Drive: s.Drive, From: s.From, To: s.To, Batch: p.ID})
	}
	if dry {
		return res, nil
	}
	if err := ed.save(); err != nil {
		return res, err
	}
	return res, Save(store, p)
}

// Undo reverses the applied steps of a plan, last first, on the drives that
// are connected. Steps on unplugged drives stay done; undo again later.
func Undo(store *catalog.Store, p *Plan, roots Roots) (Result, error) {
	var res Result
	label := labeler(store)
	ed := newEditor(store)
	for i := len(p.Steps) - 1; i >= 0; i-- {
		s := &p.Steps[i]
		if s.Status != Done {
			if s.Status == Waiting || s.Status == Failed {
				s.Status = Pending // never ran; nothing to undo
			}
			continue
		}
		desc := Describe(*s, label)
		_, ok1 := roots[s.Drive]
		_, ok2 := roots[s.Target()]
		if !ok1 || !ok2 {
			res.Waiting++
			res.Lines = append(res.Lines, "⏸ undo "+desc+"  (drive not connected)")
			continue
		}
		if err := undo(*s, roots); err != nil {
			res.Failed++
			res.Lines = append(res.Lines, "✗ undo "+desc+"  ("+err.Error()+")")
			continue
		}
		s.Status = Undone
		res.Done++
		res.Lines = append(res.Lines, "↶ "+desc)
		ed.apply(*s, true)
		_ = store.AppendJournal(catalog.JournalRecord{Op: "undo-" + s.Op, Drive: s.Drive, From: s.To, To: s.From, Batch: p.ID})
	}
	if err := ed.save(); err != nil {
		return res, err
	}
	return res, Save(store, p)
}

func labeler(store *catalog.Store) func(string) string {
	return func(id string) string {
		if d, ok := store.Drive(id); ok {
			return d.Label
		}
		return id
	}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func precheck(s Step, roots Roots) error {
	switch s.Op {
	case OpMkdir:
		dst, err := roots.Abs(s.Drive, folderOf(s))
		if err != nil {
			return err
		}
		if st, err := os.Stat(dst); err == nil && !st.IsDir() {
			return errors.New("a file with that name exists")
		}
		return nil
	case OpRmdir:
		dir, err := roots.Abs(s.Drive, folderOf(s))
		if err != nil {
			return err
		}
		if !exists(dir) {
			return errors.New("folder is gone")
		}
		return nil // emptiness is checked when the steps before have run
	}
	src, err := roots.Abs(s.Drive, s.From)
	if err != nil {
		return err
	}
	dst, err := roots.Abs(s.Target(), s.To)
	if err != nil {
		return err
	}
	if !exists(src) {
		return errors.New("source is gone")
	}
	if exists(dst) && !samePlace(src, dst) {
		return errors.New("the target already exists")
	}
	if s.Op == OpCopy {
		if st, err := os.Stat(src); err == nil && st.IsDir() {
			return errors.New("only files are copied")
		}
	}
	return nil
}

// samePlace: a rename that only changes letter case on a case-insensitive
// file system points at the same file.
func samePlace(a, b string) bool {
	if a == b {
		return true
	}
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb) && strings.EqualFold(a, b)
}

// mkdirs creates dir and missing parents, returning the ones it made
// (outermost first).
func mkdirs(dir string) ([]string, error) {
	var missing []string
	for d := dir; !exists(d); d = filepath.Dir(d) {
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for i, j := 0, len(missing)-1; i < j; i, j = i+1, j-1 {
		missing[i], missing[j] = missing[j], missing[i]
	}
	return missing, nil
}

func do(s Step, roots Roots) ([]string, error) {
	if err := precheck(s, roots); err != nil {
		return nil, err
	}
	switch s.Op {
	case OpMkdir:
		dst, _ := roots.Abs(s.Drive, folderOf(s))
		return mkdirs(dst)
	case OpRmdir:
		dir, _ := roots.Abs(s.Drive, folderOf(s))
		return nil, os.Remove(dir) // fails unless empty
	}
	src, _ := roots.Abs(s.Drive, s.From)
	dst, _ := roots.Abs(s.Target(), s.To)
	made, err := mkdirs(filepath.Dir(dst))
	if err != nil {
		return nil, err
	}
	if s.Op == OpMove {
		if s.Target() != s.Drive {
			return made, errors.New("moves stay on one drive; copy instead")
		}
		return made, os.Rename(src, dst)
	}
	return made, copyFile(src, dst)
}

func undo(s Step, roots Roots) error {
	switch s.Op {
	case OpMkdir:
		for i := len(s.Made) - 1; i >= 0; i-- {
			if err := os.Remove(s.Made[i]); err != nil && exists(s.Made[i]) {
				return errors.New("the folder is no longer empty")
			}
		}
		return nil
	case OpRmdir:
		dir, err := roots.Abs(s.Drive, folderOf(s))
		if err != nil {
			return err
		}
		return os.MkdirAll(dir, 0o755)
	}
	src, err := roots.Abs(s.Drive, s.From)
	if err != nil {
		return err
	}
	dst, err := roots.Abs(s.Target(), s.To)
	if err != nil {
		return err
	}
	if !exists(dst) {
		return errors.New(s.To + " is no longer there")
	}
	switch s.Op {
	case OpMove:
		if exists(src) && !samePlace(src, dst) {
			return errors.New(s.From + " exists again; not overwriting it")
		}
		if err := mkdirsOnly(filepath.Dir(src)); err != nil {
			return err
		}
		if err := os.Rename(dst, src); err != nil {
			return err
		}
	case OpCopy:
		// Remove our copy only if it is still identical to the original.
		same, err := sameContent(src, dst)
		if err != nil {
			return err
		}
		if !same {
			return errors.New("the copy was changed since; keeping it")
		}
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	for i := len(s.Made) - 1; i >= 0; i-- {
		_ = os.Remove(s.Made[i]) // only succeeds if empty
	}
	return nil
}

func mkdirsOnly(dir string) error { return os.MkdirAll(dir, 0o755) }

// copyFile copies src to dst (which must not exist) via a temporary file,
// keeps the modification time and checks the result.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	tmp := dst + ".drive-atlas-part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	_ = os.Chtimes(tmp, st.ModTime(), st.ModTime())
	if same, err := sameContent(src, tmp); err != nil || !same {
		os.Remove(tmp)
		if err == nil {
			err = errors.New("the copy doesn't match the original")
		}
		return err
	}
	if exists(dst) {
		os.Remove(tmp)
		return errors.New("the target already exists")
	}
	return os.Rename(tmp, dst)
}

// sameContent compares two files byte by byte.
func sameContent(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	sa, _ := fa.Stat()
	sb, _ := fb.Stat()
	if sa.Size() != sb.Size() {
		return false, nil
	}
	ba := make([]byte, 1<<20)
	bb := make([]byte, 1<<20)
	for {
		na, ea := io.ReadFull(fa, ba)
		nb, eb := io.ReadFull(fb, bb)
		if na != nb || string(ba[:na]) != string(bb[:nb]) {
			return false, nil
		}
		if ea == io.EOF || ea == io.ErrUnexpectedEOF {
			return eb == io.EOF || eb == io.ErrUnexpectedEOF, nil
		}
		if ea != nil {
			return false, ea
		}
		if eb != nil {
			return false, eb
		}
	}
}
