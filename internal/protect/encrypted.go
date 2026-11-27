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
)

// EncryptedResult reports an encrypted backup.
type EncryptedResult struct {
	File   string   `json:"file"`
	Files  int      `json:"files"`
	Bytes  int64    `json:"bytes"`
	Failed int      `json:"failed"`
	Errors []string `json:"errors,omitempty"`
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// RestoreEncrypted puts an encrypted backup back into the home folder.
func RestoreEncrypted(file, home, password string, progress func(done, total int, name string)) (RestoreResult, error) {
	return RestoreAny(file, home, RestoreOptions{Password: password, Progress: progress})
}

// restoreTar restores a backup's tar stream. Each file is written next to
// its place first and moved in only after its checksum matches the
// manifest; files already there are left alone.
func restoreTar(r io.Reader, home string, opt RestoreOptions) (RestoreResult, error) {
	progress := opt.Progress
	tr := tar.NewReader(r)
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
			return res, fmt.Errorf("the backup is damaged: %w", err)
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
		if !selected(rel, opt.Only) {
			continue
		}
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
		tmp := dst + ".drive-atlas-part"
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
