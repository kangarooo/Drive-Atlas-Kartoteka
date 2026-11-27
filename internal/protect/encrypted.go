package protect

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/vault"
)

// EncryptedResult reports an encrypted backup.
type EncryptedResult struct {
	File   string   `json:"file"`
	Files  int      `json:"files"`
	Bytes  int64    `json:"bytes"`
	Failed int      `json:"failed"`
	Errors []string `json:"errors,omitempty"`
}

// BackupEncrypted writes what only this computer has (see OnlyHere) into one
// encrypted file, <dir>/<computer>-<date>.kartbak, together with the program
// list, the checklist and a manifest of SHA-256 checksums. The file can go
// on any drive or online storage: without the password it is unreadable.
func BackupEncrypted(u Unique, dir, password string, progress func(done, total int, name string)) (EncryptedResult, error) {
	host, _ := os.Hostname()
	if host == "" {
		host = "computer"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return EncryptedResult{}, err
	}
	if inside(dir, u.Folder) && !strings.Contains(dir, "drive-atlas") {
		return EncryptedResult{}, errors.New("the backup can't go inside the home folder it backs up; choose another drive")
	}
	name := safe(host) + "-" + time.Now().Format("2006-01-02") + ".kartbak"
	out := filepath.Join(dir, name)
	for n := 2; exists(out); n++ {
		out = filepath.Join(dir, fmt.Sprintf("%s-%s-%d.kartbak", safe(host), time.Now().Format("2006-01-02"), n))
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
	vw, err := vault.NewWriter(f, password)
	if err != nil {
		return fail(err)
	}
	tw := tar.NewWriter(vw)
	man := Manifest{Made: time.Now(), Host: host, Home: u.Folder, Files: map[string]string{}, Version: 1}
	addText := func(name, body string) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), ModTime: time.Now()}); err != nil {
			return err
		}
		_, err := io.WriteString(tw, body)
		return err
	}
	if err := addText("CHECKLIST.txt", checklist(u)); err != nil {
		return fail(err)
	}
	if err := addText("INSTALLED-PROGRAMS.txt", InstalledApps()); err != nil {
		return fail(err)
	}
	for i, rel := range u.Paths {
		if progress != nil {
			progress(i+1, len(u.Paths), rel)
		}
		src := filepath.Join(u.Folder, filepath.FromSlash(rel))
		in, err := os.Open(src)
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
		hdr := &tar.Header{Name: "home/" + rel, Mode: int64(st.Mode().Perm()), Size: st.Size(), ModTime: st.ModTime()}
		if err := tw.WriteHeader(hdr); err != nil {
			in.Close()
			return fail(err)
		}
		h := sha256.New()
		n, err := io.Copy(tw, io.TeeReader(io.LimitReader(in, st.Size()), h))
		in.Close()
		if err != nil {
			return fail(err)
		}
		if n != st.Size() { // the file shrank while reading: pad, mark as failed
			if _, err := tw.Write(make([]byte, st.Size()-n)); err != nil {
				return fail(err)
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
		return fail(err)
	}
	if err := tw.Close(); err != nil {
		return fail(err)
	}
	if err := vw.Close(); err != nil {
		return fail(err)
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
	_ = os.WriteFile(filepath.Join(dir, "README – Drive Atlas backup.txt"), []byte(
		"The .kartbak files here are encrypted backups made by Drive Atlas before reinstalling a computer.\n"+
			"Without the password they can't be read. Restore with:\n\n    kart reinstall restore \""+out+"\"\n\n"+
			"or in the window app: Protect → Restore. The checklist and the list of programs are inside.\n"), 0o644)
	return res, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// RestoreEncrypted puts an encrypted backup back into the home folder. Each
// file is written next to its place first and moved in only after its
// checksum matches the manifest; files already there are left alone.
func RestoreEncrypted(file, home, password string, progress func(done, total int, name string)) (RestoreResult, error) {
	f, err := os.Open(file)
	if err != nil {
		return RestoreResult{}, err
	}
	defer f.Close()
	vr, err := vault.NewReader(f, password)
	if err != nil {
		return RestoreResult{}, err
	}
	tr := tar.NewReader(vr)
	type staged struct{ tmp, dst, sum string }
	var parts []staged
	cleanup := func() {
		for _, p := range parts {
			os.Remove(p.tmp)
		}
	}
	var res RestoreResult
	var man Manifest
	gotManifest := false
	extras := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			cleanup()
			return res, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		switch {
		case h.Name == "manifest.json":
			b, err := io.ReadAll(io.LimitReader(tr, 64<<20))
			if err == nil && json.Unmarshal(b, &man) == nil {
				gotManifest = true
			}
			continue
		case !strings.HasPrefix(h.Name, "home/"):
			b, _ := io.ReadAll(io.LimitReader(tr, 16<<20))
			extras[h.Name] = string(b)
			continue
		}
		rel := strings.TrimPrefix(h.Name, "home/")
		clean := path.Clean("/" + rel)
		if strings.Contains(rel, "..") || clean == "/" {
			res.Failed++
			continue
		}
		dst := filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
		if exists(dst) {
			// Identical? Then it's simply there already.
			if s, err := hashFile(dst); err == nil {
				hh := sha256.New()
				io.Copy(hh, tr)
				if s == hex.EncodeToString(hh.Sum(nil)) {
					res.Present++
				} else {
					res.Kept++
				}
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			res.Failed++
			res.Errors = append(res.Errors, rel+": "+err.Error())
			continue
		}
		tmp := dst + ".kart-part"
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode)&0o777|0o600)
		if err != nil {
			res.Failed++
			res.Errors = append(res.Errors, rel+": "+err.Error())
			continue
		}
		hh := sha256.New()
		_, err = io.Copy(out, io.TeeReader(tr, hh))
		out.Close()
		if err != nil {
			os.Remove(tmp)
			cleanup()
			return res, err
		}
		_ = os.Chtimes(tmp, h.ModTime, h.ModTime)
		parts = append(parts, staged{tmp, dst, hex.EncodeToString(hh.Sum(nil))})
		if progress != nil {
			progress(len(parts), 0, rel)
		}
	}
	if !gotManifest {
		cleanup()
		return res, errors.New("the backup has no manifest; it is incomplete")
	}
	for _, p := range parts {
		rel, _ := filepath.Rel(home, p.dst)
		want := man.Files[filepath.ToSlash(rel)]
		switch {
		case want == "" || want != p.sum:
			os.Remove(p.tmp)
			res.Failed++
			res.Errors = append(res.Errors, filepath.ToSlash(rel)+": checksum doesn't match the manifest")
		case exists(p.dst):
			os.Remove(p.tmp)
			res.Kept++
		default:
			if err := os.Rename(p.tmp, p.dst); err != nil {
				os.Remove(p.tmp)
				res.Failed++
				res.Errors = append(res.Errors, filepath.ToSlash(rel)+": "+err.Error())
				continue
			}
			res.Restored++
		}
	}
	// The checklist and program list next to the restored files, to read.
	for name, body := range extras {
		p := filepath.Join(home, "Drive Atlas restore – "+name)
		if !exists(p) {
			_ = os.WriteFile(p, []byte(body), 0o644)
		}
	}
	return res, nil
}
