package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/diskcheck"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
)

const healthUsage = `usage:
  drive-atlas health                       every drive: full, failing (SMART) or long unplugged
  drive-atlas health check <drive>         check a connected drive now: SMART, connection, file system, write test, catalogued files
  drive-atlas health speed <drive> [--size 256]   measure write and read speed (MB; writes a temporary file, then deletes it)
  drive-atlas health history <drive>       connections, checks and speed tests over time`

// cmdDiskHealth handles  health check|speed|history <drive>.
func cmdDiskHealth(st *catalog.Store, sub string, args []string) error {
	fs := flag.NewFlagSet("health "+sub, flag.ContinueOnError)
	size := fs.Int("size", 256, "speed: test size in MB (64, 256, 1024, 4096)")
	asJSON := fs.Bool("json", false, "output JSON")
	rest, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New(healthUsage)
	}
	d, err := st.FindDrive(rest[0])
	if err != nil {
		return err
	}
	if sub == "history" {
		rs, err := diskcheck.History(st, d.ID)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(rs)
		}
		printHistory(d, rs)
		return nil
	}
	online, matches, err := drives.Connected(st)
	if err != nil {
		return err
	}
	drives.TouchConnected(st, matches)
	v, on := online[d.ID]
	if !on {
		return fmt.Errorf("%s is not connected – plug it in first", d.Label)
	}
	switch sub {
	case "check":
		fmt.Println("Checking " + d.Label + "…")
		r := diskcheck.Check(st, d, v, diskcheck.Options{})
		_ = diskcheck.RecordReport(st, r, v)
		if *asJSON {
			return printJSON(r)
		}
		printReport(r)
	case "speed":
		if d.Folder != "" {
			return errors.New("a speed test is for drives, not folders")
		}
		fmt.Printf("Speed test on %s: writing %d MB, reading it back, then small random reads…\n", d.Label, *size)
		last := ""
		sp, err := diskcheck.SpeedTest(v.MountPoint, v.Free, *size, func(phase string, done float64) {
			if phase != last && phase != "done" {
				last = phase
				fmt.Printf("  %s…\n", map[string]string{"write": "writing", "read": "reading", "random": "random reads", "done": "done"}[phase])
			}
		})
		if err != nil {
			return err
		}
		_ = diskcheck.Append(st, d.ID, diskcheck.Record{Event: "speed", Mount: v.MountPoint, Speed: &sp})
		if *asJSON {
			return printJSON(sp)
		}
		it := diskcheck.Judge(sp)
		fmt.Printf("\n%s %s\n", levelIcon(it.Level), it.Text)
		if sp.Note != "" {
			fmt.Println(color("  "+sp.Note, "\x1b[90m"))
		}
		rs, _ := diskcheck.History(st, d.ID)
		var older []string
		for _, r := range rs {
			if r.Speed != nil && r.Event == "speed" {
				older = append(older, fmt.Sprintf("%s %.0f/%.0f", r.Time.Format("2006-01-02"), r.Speed.WriteMBs, r.Speed.ReadMBs))
			}
		}
		if len(older) > 1 {
			if len(older) > 6 {
				older = older[len(older)-6:]
			}
			fmt.Println(color("  earlier (write/read MB/s): "+strings.Join(older, " · "), "\x1b[90m"))
		}
	default:
		return errors.New(healthUsage)
	}
	return nil
}

func levelIcon(level string) string {
	c := map[string]string{diskcheck.OK: "\x1b[32m", diskcheck.Warn: "\x1b[33m", diskcheck.Bad: "\x1b[31m"}[level]
	if c == "" {
		c = "\x1b[90m"
	}
	return color(diskcheck.Icon(level), c)
}

func printReport(r diskcheck.Report) {
	for _, it := range r.Items {
		fmt.Printf("  %s %-24s %s\n", levelIcon(it.Level), it.Name, it.Text)
	}
	if s := r.Smart; s != nil && (s.Model != "" || s.Serial != "") {
		fmt.Println(color(fmt.Sprintf("    disk: %s %s %s (%s)", s.Model, s.Serial, s.Firmware, s.Source), "\x1b[90m"))
	}
	fmt.Printf("\n%s %s\n", levelIcon(r.Level), r.Summary)
}

func printHistory(d catalog.Drive, rs []diskcheck.Record) {
	s := diskcheck.Summarize(rs)
	if len(rs) == 0 {
		fmt.Println("No history yet for " + d.Label + ": it starts the next time the drive is connected (or run  drive-atlas health check).")
		return
	}
	fmt.Printf("%s – since %s: connected %d times (%.0f hours), %d checks, %d speed tests, on %s\n\n", d.Label, s.First.Format("2006-01-02"),
		s.Connections, s.Hours, s.Checks, s.SpeedTests, strings.Join(s.Hosts, ", "))
	for _, r := range rs {
		when := r.Time.Format("2006-01-02 15:04")
		switch r.Event {
		case "connect":
			fmt.Printf("  %s  🔌 connected at %s on %s, %s free\n", when, r.Mount, r.Host, format.USize(r.Free))
		case "disconnect":
			fmt.Printf("  %s  ⏏  disconnected after %.0f min\n", when, r.Duration)
		case "check":
			extra := ""
			if sm := r.Smart; sm != nil {
				var parts []string
				if sm.TempC > 0 {
					parts = append(parts, fmt.Sprintf("%d °C", sm.TempC))
				}
				if sm.PowerOnHours > 0 {
					parts = append(parts, fmt.Sprintf("%d h", sm.PowerOnHours))
				}
				if sm.Reallocated+sm.Pending > 0 {
					parts = append(parts, fmt.Sprintf("%d bad sectors", sm.Reallocated+sm.Pending))
				}
				if sm.WearPercent > 0 {
					parts = append(parts, fmt.Sprintf("%d%% worn", sm.WearPercent))
				}
				if len(parts) > 0 {
					extra = " (" + strings.Join(parts, ", ") + ")"
				}
			}
			fmt.Printf("  %s  %s check: %s%s\n", when, levelIcon(r.Level), r.Summary, extra)
		case "speed":
			fmt.Printf("  %s  ⏱  write %.0f MB/s, read %.0f MB/s, %.0f small reads/s (%d MB)\n", when, r.Speed.WriteMBs, r.Speed.ReadMBs, r.Speed.RandomIOPS, r.Speed.SizeMB)
		}
	}
}
