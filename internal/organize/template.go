// Package organize renames and sorts files by templates, and points out
// folders that need sorting. Everything it produces is an ops.Plan: shown
// first, applied with a dry run, undoable.
//
// Template fields (in curly braces):
//
//	{name}              the current name without extension
//	{ext}               the extension, lower case, without the dot
//	{date:YYYY-MM-DD}   capture date (EXIF), else the modified date;
//	                    YYYY YY MM DD hh mm ss and any other characters
//	{seq} {seq:4}       running number in the folder, by date then name (zero-padded)
//	{folder}            the name of the folder the file is in
//	{parent}            the name of the folder above that
//	{camera}            camera model (EXIF)
//	{drive}             drive label
//	{anything}          a value given with --set anything=value (e.g. {client})
//
// A RAW file and the JPEG shot with it get the same new name.
package organize

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Context is what a template is filled with for one file.
type Context struct {
	Name, Ext, Folder, Parent, Camera, Drive string
	Time                                     time.Time
	Seq                                      int
	Vars                                     map[string]string
}

var reField = regexp.MustCompile(`\{([a-zA-Z_]+)(?::([^}]*))?\}`)

// Check reports unknown or empty fields before a template is used.
func Check(tmpl string, vars map[string]string) error {
	if strings.TrimSpace(tmpl) == "" {
		return fmt.Errorf("empty template")
	}
	if strings.Count(tmpl, "{") != strings.Count(tmpl, "}") {
		return fmt.Errorf("unbalanced braces in %q", tmpl)
	}
	for _, m := range reField.FindAllStringSubmatch(tmpl, -1) {
		switch m[1] {
		case "name", "ext", "date", "seq", "folder", "parent", "camera", "drive":
		default:
			if _, ok := vars[m[1]]; !ok {
				return fmt.Errorf("{%s} has no value: add --set %s=… (fields: name ext date seq folder parent camera drive)", m[1], m[1])
			}
		}
	}
	return nil
}

// Render fills a template. Characters that aren't allowed in file names are
// replaced; "/" is kept only when allowSlash is set (folder patterns).
func Render(tmpl string, c Context, allowSlash bool) string {
	out := reField.ReplaceAllStringFunc(tmpl, func(f string) string {
		m := reField.FindStringSubmatch(f)
		key, arg := m[1], m[2]
		var v string
		switch key {
		case "name":
			v = c.Name
		case "ext":
			v = c.Ext
		case "date":
			if arg == "" {
				arg = "YYYY-MM-DD"
			}
			v = FormatDate(c.Time, arg)
		case "seq":
			n := 1
			if arg != "" {
				n, _ = strconv.Atoi(arg)
			}
			v = fmt.Sprintf("%0*d", n, c.Seq)
		case "folder":
			v = c.Folder
		case "parent":
			v = c.Parent
		case "camera":
			v = c.Camera
		case "drive":
			v = c.Drive
		default:
			v = c.Vars[key]
		}
		return clean(v, false)
	})
	return tidyName(clean(out, allowSlash))
}

// FormatDate writes t using YYYY YY MM DD hh mm ss placeholders.
func FormatDate(t time.Time, f string) string {
	r := strings.NewReplacer("YYYY", "2006", "YY", "06", "MM", "01", "DD", "02", "hh", "15", "mm", "04", "ss", "05")
	return t.Format(r.Replace(f))
}

func clean(s string, allowSlash bool) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\\', ':', '*', '?', '"', '<', '>', '|':
			return '-'
		case '/':
			if allowSlash {
				return r
			}
			return '-'
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// tidyName removes doubled separators and leading/trailing ones left by
// empty fields ("2024__" -> "2024"), per path part.
func tidyName(s string) string {
	parts := strings.Split(s, "/")
	for i, p := range parts {
		for _, d := range []string{"__", "--", "  ", "_-", "-_", " _", "_ "} {
			for strings.Contains(p, d) {
				p = strings.ReplaceAll(p, d, d[:1])
			}
		}
		p = strings.Trim(p, " _-.")
		if p == "" {
			p = "unnamed"
		}
		parts[i] = p
	}
	return path.Join(parts...)
}
