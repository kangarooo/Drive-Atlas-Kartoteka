package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/diff"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/lrcat"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/ops"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/similar"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/term"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/tidy"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/versions"
)

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func dot(online bool) string {
	if online {
		return color("●", "\x1b[32m")
	}
	return color("○", "\x1b[90m")
}

func driveID(st *catalog.Store, ref string) (string, error) {
	if ref == "" {
		return "", nil
	}
	d, err := st.FindDrive(ref)
	return d.ID, err
}

// pick parses --plan: "" (none), "all", or a 1-based number.
func pick(s string, n int) ([]int, error) {
	if s == "" {
		return nil, nil
	}
	if s == "all" {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out, nil
	}
	var out []int
	for _, part := range strings.Split(s, ",") {
		i, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || i < 1 || i > n {
			return nil, fmt.Errorf("--plan: %q is not a number from the list (1–%d) or \"all\"", part, n)
		}
		out = append(out, i-1)
	}
	return out, nil
}

func savePlans(st *catalog.Store, ps []ops.Plan) error {
	if len(ps) == 0 {
		return nil
	}
	fmt.Println()
	for i := range ps {
		p := &ps[i]
		if len(p.Steps) == 0 {
			fmt.Printf("Nothing to do for: %s\n", p.Title)
			continue
		}
		if err := ops.Save(st, p); err != nil {
			return err
		}
		fmt.Printf("Saved plan %s: %s (%d steps)\n", color(p.ID, "\x1b[1m"), p.Title, len(p.Steps))
	}
	fmt.Println("\nLook at it:      drive-atlas plan <id>")
	fmt.Println("Try it safely:   drive-atlas apply <id> --dry-run")
	fmt.Println("Do it:           drive-atlas apply <id>      (undo any time: drive-atlas undo <id>)")
	return nil
}

// ---------- versions ----------

func cmdVersions(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("versions", flag.ContinueOnError)
	drive := fs.String("drive", "", "only families with a version on this drive")
	all := fs.Bool("all-types", false, "not only documents: any file that isn't a photo, video or music")
	plan := fs.String("plan", "", "save a plan for family N (or N,M or all) giving older versions clear names")
	collect := fs.Bool("collect", false, "with --plan: gather older versions in a _versions folder next to the newest")
	limit := fs.Int("limit", 30, "families to print (0 = all)")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	id, err := driveID(st, *drive)
	if err != nil {
		return err
	}
	fams, err := versions.Find(st, versions.Options{Online: onlineSet(st), DriveID: id, AllKind: *all})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(fams)
	}
	if len(fams) == 0 {
		fmt.Println("No documents in several versions found.")
		return nil
	}
	for i, f := range fams {
		if *limit > 0 && i >= *limit {
			fmt.Printf("… %d more (use --limit 0)\n", len(fams)-i)
			break
		}
		fmt.Printf("%s %s  %d versions, %d files\n", color(fmt.Sprintf("%3d.", i+1), "\x1b[90m"),
			color(f.Name, "\x1b[1m"), f.Versions, len(f.Members))
		for j, m := range f.Members {
			tag := ""
			switch {
			case m.Main:
				tag = color("  ← newest, keep as main", "\x1b[32m")
			case m.Copy >= 0:
				tag = color(fmt.Sprintf("  = copy of #%d", m.Copy+1), "\x1b[90m")
			case m.Suggested != "":
				tag = color("  → "+m.Suggested, "\x1b[33m")
			}
			fmt.Printf("      %d %s %s:%s  %s · %s%s\n", j+1, dot(m.Online), m.Label, m.Path,
				format.Size(m.Size), time.Unix(m.ModTime, 0).Format("2006-01-02"), tag)
		}
	}
	idx, err := pick(*plan, len(fams))
	if err != nil {
		return err
	}
	if idx == nil {
		fmt.Println("\nCompare two versions:  drive-atlas diff <drive>:<path> <drive>:<path>")
		fmt.Println("Rename older versions: drive-atlas versions --plan <number> [--collect]")
		return nil
	}
	mode := versions.RenameInPlace
	if *collect {
		mode = versions.Collect
	}
	var ps []ops.Plan
	for _, i := range idx {
		ps = append(ps, versions.Plan(fams[i], mode))
	}
	return savePlans(st, ps)
}

// ---------- diff ----------

// localPath resolves "<drive>:<path>" on a connected drive, or a plain path.
func localPath(st *catalog.Store, roots ops.Roots, ref string) (string, error) {
	if _, err := os.Stat(ref); err == nil {
		return filepath.Abs(ref)
	}
	dref, p := splitRef(ref)
	if p == "" {
		return "", fmt.Errorf("%s: give <drive>:<path> or a file path", ref)
	}
	d, err := st.FindDrive(dref)
	if err != nil {
		return "", err
	}
	full, err := roots.Abs(d.ID, p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "bad path") {
			msg := d.Label + " is not connected"
			if d.Location != "" {
				msg += " (kept at: " + d.Location + ")"
			}
			return "", errors.New(msg)
		}
		return "", err
	}
	return full, nil
}

func cmdDiff(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	all := fs.Bool("all", false, "print every changed line or cell (default: the first 200)")
	out := fs.String("image", "", "for pictures: save the difference picture (PNG) here")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: drive-atlas diff <drive>:<path> <drive>:<path>   (or two file paths)")
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	a, err := localPath(st, roots, pos[0])
	if err != nil {
		return err
	}
	b, err := localPath(st, roots, pos[1])
	if err != nil {
		return err
	}
	r, err := diff.Files(a, b)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(r)
	}
	fmt.Printf("%s\n  A  %s  (%s)\n  B  %s  (%s)\n\n", color(r.Summary, "\x1b[1m"), pos[0], format.Size(r.SizeA), pos[1], format.Size(r.SizeB))
	max := 200
	if *all {
		max = 1 << 30
	}
	switch r.Kind {
	case "text":
		for i, l := range r.Lines {
			if i >= max {
				fmt.Printf("… %d more lines (use --all)\n", len(r.Lines)-i)
				break
			}
			switch l.Op {
			case '+':
				fmt.Println(color("+ "+l.Text, "\x1b[32m"))
			case '-':
				fmt.Println(color("- "+l.Text, "\x1b[31m"))
			case '~':
				fmt.Println(color("  "+l.Text, "\x1b[90m"))
			default:
				fmt.Println("  " + l.Text)
			}
		}
	case "sheet":
		for i, c := range r.Cells {
			if i >= max {
				fmt.Printf("… %d more cells (use --all)\n", len(r.Cells)-i)
				break
			}
			fmt.Printf("  %s!%-6s %s → %s\n", c.Sheet, c.Ref, color(quote(c.Old), "\x1b[31m"), color(quote(c.New), "\x1b[32m"))
		}
	case "image":
		if *out != "" && len(r.Image) > 0 {
			if err := os.WriteFile(*out, r.Image, 0o644); err != nil {
				return err
			}
			fmt.Println("Difference picture (changes in red):", *out)
		} else {
			fmt.Println("Save a picture of the differences with --image diff.png")
		}
	}
	return nil
}

func quote(s string) string {
	if s == "" {
		return "(empty)"
	}
	return strconv.Quote(s)
}

// ---------- folders ----------

func cmdFolders(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("folders", flag.ContinueOnError)
	drive := fs.String("drive", "", "only pairs involving this drive")
	minFiles := fs.Int("min-files", 3, "ignore folders with fewer files")
	plan := fs.String("plan", "", "save a merge plan for pair N (or N,M or all)")
	limit := fs.Int("limit", 30, "pairs to print (0 = all)")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	id, err := driveID(st, *drive)
	if err != nil {
		return err
	}
	ms, err := tidy.Compare(st, tidy.CompareOptions{Online: onlineSet(st), MinFiles: *minFiles, DriveID: id})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(ms)
	}
	if len(ms) == 0 {
		fmt.Println("No folders with copies of each other's files found.")
		return nil
	}
	var wasted int64
	for i, m := range ms {
		wasted += m.Wasted
		if *limit > 0 && i >= *limit {
			if i == *limit {
				fmt.Printf("… %d more (use --limit 0)\n", len(ms)-i)
			}
			continue
		}
		keepA, keepB := "", ""
		if m.Keep == "a" {
			keepA = color("  ← keep here", "\x1b[32m")
		} else {
			keepB = color("  ← keep here", "\x1b[32m")
		}
		fmt.Printf("%s %s  %s · %d same, %d only in A, %d only in B, %d changed · %s held twice\n",
			color(fmt.Sprintf("%3d.", i+1), "\x1b[90m"), color(m.Relation, "\x1b[1m"), m.Summary,
			m.Common, m.OnlyA, m.OnlyB, m.Changed, format.Size(m.Wasted))
		fmt.Printf("      A %s %s:%s  (%d files)%s\n", dot(m.A.Online), m.A.Label, m.A.Path, m.A.Files, keepA)
		fmt.Printf("      B %s %s:%s  (%d files)%s\n", dot(m.B.Online), m.B.Label, m.B.Path, m.B.Files, keepB)
		fmt.Printf("        best home: %s\n", m.Reason)
	}
	fmt.Printf("\n%d related folder pairs · %s held more than once\n", len(ms), format.Size(wasted))
	idx, err := pick(*plan, len(ms))
	if err != nil {
		return err
	}
	if idx == nil {
		fmt.Println("Bring missing files into the best folder: drive-atlas folders --plan <number>")
		return nil
	}
	var ps []ops.Plan
	for _, i := range idx {
		ps = append(ps, tidy.MergePlan(st, ms[i]))
	}
	return savePlans(st, ps)
}

// ---------- flatten ----------

func cmdFlatten(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("flatten", flag.ContinueOnError)
	drive := fs.String("drive", "", "only this drive")
	plan := fs.String("plan", "", "save a flatten plan for suggestion N (or N,M or all)")
	limit := fs.Int("limit", 50, "suggestions to print (0 = all)")
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	id, err := driveID(st, *drive)
	if err != nil {
		return err
	}
	fl, err := tidy.FindFlatten(st, tidy.FlattenOptions{Online: onlineSet(st), DriveID: id})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(fl)
	}
	if len(fl) == 0 {
		fmt.Println("No needlessly nested folders found.")
		return nil
	}
	for i, f := range fl {
		if *limit > 0 && i >= *limit {
			fmt.Printf("… %d more (use --limit 0)\n", len(fl)-i)
			break
		}
		fmt.Printf("%s %s %s:%s  ← %s\n", color(fmt.Sprintf("%3d.", i+1), "\x1b[90m"), dot(f.Online), f.Label,
			color(f.Inner, "\x1b[1m"), f.Reason)
		fmt.Printf("      after: %s   (%d items move up)\n", f.After, f.Items)
	}
	idx, err := pick(*plan, len(fl))
	if err != nil {
		return err
	}
	if idx == nil {
		fmt.Println("\nFolders other programs rely on (DCIM, Lightroom, .git, RAW/Edited/Export) are never flattened.")
		fmt.Println("Make a plan: drive-atlas flatten --plan <number>   (or --plan all)")
		return nil
	}
	var ps []ops.Plan
	for _, i := range idx {
		ps = append(ps, tidy.FlattenPlan(st, fl[i]))
	}
	return savePlans(st, ps)
}

// ---------- similar / pairs ----------

func cmdSimilar(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("similar", flag.ContinueOnError)
	threshold := fs.Int("threshold", 6, "how different photos may be (0–3 nearly identical, 6 default, 10 loose)")
	drive := fs.String("drive", "", "only groups with a photo on this drive")
	limit := fs.Int("limit", 30, "groups to print (0 = all)")
	asJSON := fs.Bool("json", false, "output JSON")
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
	tty := term.IsTerminal()
	gs, err := similar.Find(st, similar.Options{Threshold: *threshold, Roots: roots, DriveID: id,
		Progress: func(done, total int) {
			if tty {
				fmt.Fprintf(os.Stderr, "\r  reading photos %d/%d\x1b[K", done, total)
			}
		}})
	if tty {
		fmt.Fprint(os.Stderr, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(gs)
	}
	if len(gs) == 0 {
		fmt.Println("No similar photos found. Photos on unplugged drives are compared only if they")
		fmt.Println("were read before (scan with --thumbs all, or run drive-atlas similar while connected).")
		return nil
	}
	for i, g := range gs {
		if *limit > 0 && i >= *limit {
			fmt.Printf("… %d more groups (use --limit 0)\n", len(gs)-i)
			break
		}
		fmt.Printf("%s %d photos · %s\n", color(fmt.Sprintf("%3d.", i+1), "\x1b[90m"), len(g.Photos), g.Note)
		for _, p := range g.Photos {
			extra := ""
			if p.Pair != "" {
				extra = color(" + "+path.Base(p.Pair), "\x1b[90m")
			}
			if p.Exact {
				extra += color("  (identical file)", "\x1b[90m")
			}
			fmt.Printf("      %s %s:%s%s  %s\n", dot(p.Online), p.Label, p.Path, extra, format.Size(p.Size))
		}
	}
	fmt.Println("\nNothing was changed. RAW+JPEG pairs count as one photo.")
	return nil
}

func cmdPairs(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("pairs", flag.ContinueOnError)
	drive := fs.String("drive", "", "only this drive")
	asJSON := fs.Bool("json", false, "output JSON")
	all := fs.Bool("all", false, "also folders where every RAW has its JPEG")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	id, err := driveID(st, *drive)
	if err != nil {
		return err
	}
	pf, err := similar.Pairs(st, id)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(pf)
	}
	pairs, lone := 0, 0
	for _, f := range pf {
		pairs += f.Pairs
		n := len(f.LoneRaw) + len(f.LoneJPEG)
		lone += n
		if n == 0 && !*all {
			continue
		}
		fmt.Printf("%s:%s  %d pairs", f.Label, f.Folder, f.Pairs)
		if len(f.LoneRaw) > 0 {
			fmt.Printf(" · %d RAW without JPEG", len(f.LoneRaw))
		}
		if len(f.LoneJPEG) > 0 {
			fmt.Printf(" · %d JPEG without RAW", len(f.LoneJPEG))
		}
		fmt.Println()
		show := func(ps []string) {
			for i, p := range ps {
				if i >= 5 {
					fmt.Printf("      … %d more\n", len(ps)-i)
					break
				}
				fmt.Println("      " + path.Base(p))
			}
		}
		show(f.LoneRaw)
		show(f.LoneJPEG)
	}
	fmt.Printf("\n%d RAW+JPEG pairs in %d folders · %d files without their partner\n", pairs, len(pf), lone)
	return nil
}

// ---------- plans ----------

func labelOf(st *catalog.Store) func(string) string {
	return func(id string) string {
		if d, ok := st.Drive(id); ok {
			return d.Label
		}
		return id
	}
}

func cmdPlans(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("plans", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if _, err := parseFlags(fs, args); err != nil {
		return err
	}
	ps, err := ops.List(st)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(ps)
	}
	if len(ps) == 0 {
		fmt.Println("No plans yet. Make one with drive-atlas versions/folders/flatten --plan <number>.")
		return nil
	}
	for _, p := range ps {
		c := p.Counts()
		fmt.Printf("%s  %-11s %s  (%d steps", color(p.ID, "\x1b[1m"), p.State(), p.Title, len(p.Steps))
		for _, k := range []string{ops.Done, ops.Waiting, ops.Failed, ops.Undone} {
			if c[k] > 0 {
				fmt.Printf(", %d %s", c[k], k)
			}
		}
		fmt.Printf(")  %s\n", p.Created.Format("2006-01-02 15:04"))
	}
	return nil
}

func cmdPlan(st *catalog.Store, args []string) error {
	if len(args) >= 1 && (args[0] == "rm" || args[0] == "remove" || args[0] == "delete") {
		if len(args) != 2 {
			return errors.New("usage: drive-atlas plan rm <id>")
		}
		if err := ops.Remove(st, args[1]); err != nil {
			return err
		}
		fmt.Println("Plan removed (nothing on your drives changed).")
		return nil
	}
	if len(args) != 1 {
		return errors.New("usage: drive-atlas plan <id>   ·   drive-atlas plan rm <id>")
	}
	p, err := ops.Load(st, args[0])
	if err != nil {
		return err
	}
	fmt.Printf("%s  %s · %s · %d steps\n\n", color(p.ID, "\x1b[1m"), p.Title, p.State(), len(p.Steps))
	label := labelOf(st)
	for i, s := range p.Steps {
		st := s.Status
		if st == "" {
			st = "to do"
		}
		fmt.Printf("%4d. [%s] %s\n", i+1, st, ops.Describe(s, label))
		if s.Note != "" {
			fmt.Printf("        %s\n", color(s.Note, "\x1b[90m"))
		}
		if s.Error != "" {
			fmt.Printf("        %s\n", color("✗ "+s.Error, "\x1b[31m"))
		}
	}
	return nil
}

func cmdApply(st *catalog.Store, args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "show what would happen, change nothing")
	force := fs.Bool("force", false, "apply even if it moves folders a Lightroom catalog manages")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: drive-atlas apply <plan id> [--dry-run] [--force]")
	}
	p, err := ops.Load(st, pos[0])
	if err != nil {
		return err
	}
	if cs := lrcat.Conflicts(st, p); len(cs) > 0 {
		fmt.Println(color("Lightroom: "+lrcat.Describe(cs), "\x1b[33m"))
		if !*force && !*dry {
			return errors.New("not applied; add --force to apply anyway")
		}
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	res, err := ops.Apply(st, &p, roots, *dry)
	for _, l := range res.Lines {
		fmt.Println(l)
	}
	if err != nil {
		return err
	}
	if *dry {
		fmt.Printf("\nDry run: %d steps would be done, %d wait for a drive, %d would fail. Nothing changed.\n", res.Done, res.Waiting, res.Failed)
		return nil
	}
	if res.Done > 0 {
		fireHooks(st, "plan-applied", map[string]any{"plan": p.ID, "kind": p.Kind, "title": p.Title, "done": res.Done, "waiting": res.Waiting, "failed": res.Failed})
	}
	fmt.Printf("\n%d done, %d waiting for a drive, %d failed. Undo with: drive-atlas undo %s\n", res.Done, res.Waiting, res.Failed, p.ID)
	if res.Waiting > 0 {
		fmt.Println("Connect the missing drives and run drive-atlas apply " + p.ID + " again to finish.")
	}
	return nil
}

func cmdUndo(st *catalog.Store, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: drive-atlas undo <plan id>")
	}
	p, err := ops.Load(st, args[0])
	if err != nil {
		return err
	}
	roots, err := ops.ConnectedRoots(st)
	if err != nil {
		return err
	}
	res, err := ops.Undo(st, &p, roots)
	for _, l := range res.Lines {
		fmt.Println(l)
	}
	if err != nil {
		return err
	}
	fmt.Printf("\n%d steps undone, %d wait for a drive, %d could not be undone.\n", res.Done, res.Waiting, res.Failed)
	return nil
}
