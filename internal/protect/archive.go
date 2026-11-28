package protect

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/apps"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/vault"
)

// Backup formats.
const (
	FormatFolder = "folder"    // plain copies in a folder: browsable anywhere, a damaged spot loses one file only
	FormatTar    = "tar"       // one file, not compressed
	FormatGzip   = "tar.gz"    // one file, gzip
	FormatZstd   = "tar.zst"   // one file, zstandard (needs the zstd program)
	FormatBzip2  = "tar.bz2"   // one file, bzip2 (writing needs the bzip2 program)
	FormatVault  = "encrypted" // one file, compressed and encrypted with a password
)

// VaultExt is the file extension of encrypted backups; LegacyVaultExt is
// the one used before 1.4, still recognised when restoring.
const (
	VaultExt       = "drive-atlas-backup"
	LegacyVaultExt = "kartbak"
)

// FileExt returns the file extension (without the dot) for a format.
func FileExt(format string) string {
	if format == FormatVault {
		return VaultExt
	}
	return format
}

// FormatInfo explains a backup format.
type FormatInfo struct {
	ID   string `json:"id"`
	Note string `json:"note"`
}

// Formats lists the formats with a short explanation.
var Formats = []FormatInfo{
	{FormatFolder, "plain copies in a folder – browse them in any file manager; the safest: damage loses only the damaged file"},
	{FormatTar, "one .tar file, not compressed"},
	{FormatGzip, "one .tar.gz file, compressed (gzip) – smaller, but a damaged spot can make the rest unreadable"},
	{FormatZstd, "one .tar.zst file, compressed fast and small (needs the zstd program)"},
	{FormatBzip2, "one .tar.bz2 file, compressed (needs the bzip2 program to write)"},
	{FormatVault, "one .drive-atlas-backup file, compressed and encrypted with a password – for online storage or drives others can read"},
}

// writeCloserCmd pipes data through an external compressor.
type writeCloserCmd struct {
	io.WriteCloser
	cmd *exec.Cmd
}

func (w *writeCloserCmd) Close() error {
	if err := w.WriteCloser.Close(); err != nil {
		return err
	}
	return w.cmd.Wait()
}

func externalCompressor(out io.Writer, prog string, args ...string) (io.WriteCloser, error) {
	p, err := exec.LookPath(prog)
	if err != nil {
		return nil, fmt.Errorf("the %s program isn't installed; choose tar.gz, or install %s", prog, prog)
	}
	cmd := hidecmd.Command(p, args...)
	cmd.Stdout = out
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &writeCloserCmd{in, cmd}, nil
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// BackupArchive writes the selected files (see Select) as one archive file
// in dir: <computer>-<date>.<format>, with the checklist, the program list
// and a manifest of SHA-256 checksums inside. A password is needed for
// FormatVault.
func BackupArchive(u Unique, dir, format, password string, progress func(done, total int, name string)) (EncryptedResult, error) {
	if format == FormatVault && password == "" {
		return EncryptedResult{}, errors.New("an encrypted backup needs a password")
	}
	if len(u.Paths) == 0 {
		return EncryptedResult{}, ErrNothingToSave
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "computer"
	}
	if inside(dir, u.Folder) && !strings.Contains(dir, "drive-atlas") {
		return EncryptedResult{}, errors.New("the backup can't go inside the home folder it backs up; choose another drive")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return EncryptedResult{}, err
	}
	base := safe(host) + "-" + time.Now().Format("2006-01-02")
	out := filepath.Join(dir, base+"."+FileExt(format))
	for n := 2; exists(out); n++ {
		out = filepath.Join(dir, fmt.Sprintf("%s-%d.%s", base, n, format))
	}
	f, err := os.OpenFile(out+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return EncryptedResult{}, err
	}
	res := EncryptedResult{File: out}
	fail := func(err error) (EncryptedResult, error) {
		f.Close()
		os.Remove(out + ".part")
		return res, err
	}
	// Chain: tar -> compressor -> (encryption) -> file.
	var sink io.Writer = f
	var closers []io.Closer
	if format == FormatVault {
		vw, err := vault.NewWriter(f, password)
		if err != nil {
			return fail(err)
		}
		sink = vw
		closers = append(closers, vw)
	}
	var comp io.WriteCloser
	switch format {
	case FormatGzip, FormatVault:
		comp = gzip.NewWriter(sink)
	case FormatZstd:
		comp, err = externalCompressor(sink, "zstd", "-q", "-c", "-T0")
	case FormatBzip2:
		comp, err = externalCompressor(sink, "bzip2", "-c")
	case FormatTar:
		comp = nopCloser{sink}
	default:
		return fail(fmt.Errorf("unknown format %q", format))
	}
	if err != nil {
		return fail(err)
	}
	closers = append([]io.Closer{comp}, closers...)
	if err := writeTar(comp, u, &res, progress); err != nil {
		return fail(err)
	}
	for _, c := range closers {
		if err := c.Close(); err != nil {
			return fail(err)
		}
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	if err := os.Rename(out+".part", out); err != nil {
		return fail(err)
	}
	how := "drive-atlas reinstall restore \"" + out + "\""
	_ = os.WriteFile(filepath.Join(dir, "README – Drive Atlas backup.txt"), []byte(
		"Files here were saved by Drive Atlas before reinstalling a computer.\n"+
			".drive-atlas-backup files are encrypted: without the password they can't be read.\n"+
			".tar, .tar.gz, .tar.zst and .tar.bz2 files open with 7-Zip, PeaZip, The Unarchiver, Ark or tar.\n\n"+
			"Restore (only puts back what is missing, checks every file):\n\n    "+how+"\n\n"+
			"or in the window app: Protect → Backups. The checklist and the list of programs are inside.\n"), 0o644)
	return res, nil
}

// BackupEncrypted is BackupArchive in the encrypted format.
func BackupEncrypted(u Unique, dir, password string, progress func(done, total int, name string)) (EncryptedResult, error) {
	return BackupArchive(u, dir, FormatVault, password, progress)
}

func writeTar(w io.Writer, u Unique, res *EncryptedResult, progress func(done, total int, name string)) error {
	tw := tar.NewWriter(w)
	host, _ := os.Hostname()
	man := Manifest{Made: time.Now(), Host: host, Home: u.Folder, Files: map[string]string{}, Version: 1}
	addText := func(name, body string) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), ModTime: time.Now()}); err != nil {
			return err
		}
		_, err := io.WriteString(tw, body)
		return err
	}
	if err := addText("CHECKLIST.txt", checklist(u)); err != nil {
		return err
	}
	if len(u.Apps) > 0 {
		appsJSON, _ := json.MarshalIndent(u.Apps, "", "  ")
		for name, body := range map[string]string{"INSTALLED-APPS.txt": AppsText(u.Apps, true), "installed-apps.csv": AppsCSV(u.Apps), "installed-apps.json": string(appsJSON)} {
			if err := addText(name, body); err != nil {
				return err
			}
		}
	}
	if err := addText("INSTALLED-PROGRAMS.txt", InstalledApps()); err != nil {
		return err
	}
	before, after := apps.Scripts(u.Apps)
	for name, body := range map[string]string{"save-before-reinstall.sh": before, "reinstall-apps.sh": after, "copy-system-settings-with-sudo.sh": sudoCopyScript(u.System)} {
		if body == "" {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), ModTime: time.Now()}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, body); err != nil {
			return err
		}
	}
	for _, f := range u.System {
		if !f.Readable {
			continue
		}
		b, err := os.ReadFile(f.Path)
		if err != nil {
			res.Errors = append(res.Errors, f.Path+": "+err.Error())
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: "system-config" + f.Path, Mode: 0o600, Size: int64(len(b)), ModTime: time.Now()}); err != nil {
			return err
		}
		if _, err := tw.Write(b); err != nil {
			return err
		}
	}
	for i, rel := range u.Paths {
		if progress != nil {
			progress(i+1, len(u.Paths), rel)
		}
		in, err := os.Open(filepath.Join(u.Folder, filepath.FromSlash(rel)))
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, rel+": "+err.Error())
			continue
		}
		st, err := in.Stat()
		if err != nil || !st.Mode().IsRegular() {
			in.Close()
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: "home/" + rel, Mode: int64(st.Mode().Perm()), Size: st.Size(), ModTime: st.ModTime()}); err != nil {
			in.Close()
			return err
		}
		h := sha256.New()
		n, err := io.Copy(tw, io.TeeReader(io.LimitReader(in, st.Size()), h))
		in.Close()
		if err != nil {
			return err
		}
		if n != st.Size() {
			if _, err := tw.Write(make([]byte, st.Size()-n)); err != nil {
				return err
			}
			res.Failed++
			res.Errors = append(res.Errors, rel+": changed while it was being backed up")
			continue
		}
		man.Files[rel] = hex.EncodeToString(h.Sum(nil))
		res.Files++
		res.Bytes += n
	}
	mb, _ := json.MarshalIndent(man, "", "  ")
	if err := addText("manifest.json", string(mb)); err != nil {
		return err
	}
	return tw.Close()
}

// ---------- reading any backup ----------

// ErrNothingToSave: every file is on other drives already.
var ErrNothingToSave = errors.New("nothing to save: other drives already have all these files (choose “all my files” to save everything anyway)")

// ErrNeedPassword means the backup is encrypted and no (or a wrong) password was given.
var ErrNeedPassword = errors.New("this backup is encrypted: give its password")

type readCloser struct {
	io.Reader
	close func() error
}

func (r readCloser) Close() error {
	if r.close != nil {
		return r.close()
	}
	return nil
}

// openArchive returns the tar stream inside an archive file of any format.
func openArchive(file, password string) (io.ReadCloser, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(f)
	head, _ := br.Peek(8)
	var r io.Reader = br
	if string(head) == "KARTVLT1" {
		if password == "" {
			f.Close()
			return nil, ErrNeedPassword
		}
		vr, err := vault.NewReader(br, password)
		if err != nil {
			f.Close()
			return nil, err
		}
		inner := bufio.NewReader(vr)
		r = inner
		head, _ = inner.Peek(8)
		if len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b {
			gz, err := gzip.NewReader(inner)
			if err != nil {
				f.Close()
				return nil, err
			}
			r = gz
		}
		return readCloser{r, f.Close}, nil
	}
	switch {
	case len(head) >= 2 && head[0] == 0x1f && head[1] == 0x8b:
		gz, err := gzip.NewReader(br)
		if err != nil {
			f.Close()
			return nil, err
		}
		r = gz
	case bytes.HasPrefix(head, []byte("BZh")):
		r = bzip2.NewReader(br)
	case bytes.HasPrefix(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		p, err := exec.LookPath("zstd")
		if err != nil {
			f.Close()
			return nil, errors.New("this backup is compressed with zstandard: install the zstd program to open it")
		}
		cmd := hidecmd.Command(p, "-d", "-c", "-q")
		cmd.Stdin = br
		out, err := cmd.StdoutPipe()
		if err != nil {
			f.Close()
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			f.Close()
			return nil, err
		}
		return readCloser{out, func() error { cmd.Process.Kill(); cmd.Wait(); return f.Close() }}, nil
	}
	return readCloser{r, f.Close}, nil
}

// IsArchive reports whether a path is a single-file backup (not a folder).
func IsArchive(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// BackupEntry is a file in a backup, for browsing.
type BackupEntry struct {
	Path    string `json:"path"` // relative to the home folder
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	Edited  bool   `json:"edited,omitempty"` // a plain-folder backup whose copy no longer matches the manifest
}

// BackupInfo describes a backup for the explorer.
type BackupInfo struct {
	Path      string        `json:"path"`
	Format    string        `json:"format"`
	Made      time.Time     `json:"made"`
	Host      string        `json:"host"`
	OldHome   string        `json:"oldHome"`
	Files     []BackupEntry `json:"files"`
	Bytes     int64         `json:"bytes"`
	Checklist string        `json:"checklist,omitempty"`
	Programs  string        `json:"programs,omitempty"`
}

func formatOf(p string) string {
	if !IsArchive(p) {
		return FormatFolder
	}
	low := strings.ToLower(p)
	if strings.HasSuffix(low, "."+VaultExt) || strings.HasSuffix(low, "."+LegacyVaultExt) {
		return FormatVault
	}
	for _, f := range []string{FormatGzip, FormatZstd, FormatBzip2, FormatTar} {
		if strings.HasSuffix(low, "."+f) {
			return f
		}
	}
	return "archive"
}

// Inspect lists what a backup holds (any format). For a plain folder,
// files whose copy no longer matches the manifest are marked edited.
func Inspect(p, password string) (BackupInfo, error) {
	info := BackupInfo{Path: p, Format: formatOf(p)}
	if info.Format == FormatFolder {
		b, err := os.ReadFile(filepath.Join(p, "manifest.json"))
		if err != nil {
			return info, errors.New("no manifest.json there: not a Drive Atlas backup folder")
		}
		var man Manifest
		if err := json.Unmarshal(b, &man); err != nil {
			return info, err
		}
		info.Made, info.Host, info.OldHome = man.Made, man.Host, man.Home
		for rel, sum := range man.Files {
			st, err := os.Stat(filepath.Join(p, "home", filepath.FromSlash(rel)))
			if err != nil {
				continue
			}
			e := BackupEntry{Path: rel, Size: st.Size(), ModTime: st.ModTime().Unix()}
			if got, err := hashFile(filepath.Join(p, "home", filepath.FromSlash(rel))); err == nil && got != sum {
				e.Edited = true
			}
			info.Files = append(info.Files, e)
			info.Bytes += e.Size
		}
		c, _ := os.ReadFile(filepath.Join(p, "CHECKLIST.txt"))
		pr, _ := os.ReadFile(filepath.Join(p, "INSTALLED-PROGRAMS.txt"))
		info.Checklist, info.Programs = string(c), string(pr)
	} else {
		r, err := openArchive(p, password)
		if err != nil {
			return info, err
		}
		defer r.Close()
		tr := tar.NewReader(r)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return info, fmt.Errorf("the backup is damaged: %w", err)
			}
			switch {
			case h.Name == "manifest.json":
				b, _ := io.ReadAll(io.LimitReader(tr, 64<<20))
				var man Manifest
				if json.Unmarshal(b, &man) == nil {
					info.Made, info.Host, info.OldHome = man.Made, man.Host, man.Home
				}
			case h.Name == "CHECKLIST.txt":
				b, _ := io.ReadAll(io.LimitReader(tr, 4<<20))
				info.Checklist = string(b)
			case h.Name == "INSTALLED-PROGRAMS.txt":
				b, _ := io.ReadAll(io.LimitReader(tr, 4<<20))
				info.Programs = string(b)
			case strings.HasPrefix(h.Name, "home/") && h.Typeflag == tar.TypeReg:
				info.Files = append(info.Files, BackupEntry{Path: strings.TrimPrefix(h.Name, "home/"), Size: h.Size, ModTime: h.ModTime.Unix()})
				info.Bytes += h.Size
			}
		}
	}
	sort.Slice(info.Files, func(i, j int) bool { return info.Files[i].Path < info.Files[j].Path })
	return info, nil
}

// RestoreOptions control a restore.
type RestoreOptions struct {
	Password     string
	Only         []string // restore only these paths (files or folders, relative to the home folder)
	AcceptEdited bool     // plain folders: restore copies changed since the backup, as they are now
	To           string   // restore into this folder instead of the home folder
	Progress     func(done, total int, name string)
}

func selected(rel string, only []string) bool {
	if len(only) == 0 {
		return true
	}
	for _, o := range only {
		o = strings.Trim(o, "/")
		if o == "" || rel == o || strings.HasPrefix(rel, o+"/") {
			return true
		}
	}
	return false
}

// RestoreAny puts a backup of any format back. Files already there are left
// alone; every restored file is checked against the manifest first.
func RestoreAny(backup, home string, opt RestoreOptions) (RestoreResult, error) {
	if opt.To != "" {
		home = opt.To
	}
	if formatOf(backup) == FormatFolder {
		return restoreFolder(backup, home, opt)
	}
	r, err := openArchive(backup, opt.Password)
	if err != nil {
		return RestoreResult{}, err
	}
	defer r.Close()
	return restoreTar(r, home, opt)
}

func restoreFolder(dir, home string, opt RestoreOptions) (RestoreResult, error) {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return RestoreResult{}, errors.New("no manifest.json there: give the folder made by `drive-atlas reinstall backup`")
	}
	var man Manifest
	if err := json.Unmarshal(b, &man); err != nil {
		return RestoreResult{}, err
	}
	rels := make([]string, 0, len(man.Files))
	for rel := range man.Files {
		if selected(rel, opt.Only) {
			rels = append(rels, rel)
		}
	}
	sort.Strings(rels)
	var res RestoreResult
	for i, rel := range rels {
		if strings.Contains(rel, "..") || path.IsAbs(rel) {
			res.Failed++
			continue
		}
		src := filepath.Join(dir, "home", filepath.FromSlash(rel))
		sum, err := hashFile(src)
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, rel+": the backup copy is missing")
			continue
		}
		if sum != man.Files[rel] {
			if !opt.AcceptEdited {
				res.Failed++
				res.Edited++
				res.Errors = append(res.Errors, rel+": changed since the backup (edited, or damaged) – restore it anyway with “accept edited”")
				continue
			}
			res.Edited++
		}
		st, err := copyVerified(src, filepath.Join(home, filepath.FromSlash(rel)), sum)
		switch {
		case err != nil && strings.Contains(err.Error(), "different file"):
			res.Kept++
		case err != nil:
			res.Failed++
			res.Errors = append(res.Errors, rel+": "+err.Error())
		case st == "already there":
			res.Present++
		default:
			res.Restored++
		}
		if opt.Progress != nil {
			opt.Progress(i+1, len(rels), rel)
		}
	}
	return res, nil
}
