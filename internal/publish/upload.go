package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// WordPress is a site to upload to, using an application password
// (WordPress → Users → Profile → Application Passwords).
type WordPress struct {
	Site     string // https://example.com
	User     string
	Password string // application password, not the login password
	Client   *http.Client
}

// Gallery is one WordPress post made from one exported folder.
type Gallery struct {
	Folder   string `json:"folder"`
	Title    string `json:"title"`
	Category string `json:"category,omitempty"`
	PostID   int    `json:"postId,omitempty"`
	Link     string `json:"link,omitempty"`
	Media    int    `json:"media"`
	Error    string `json:"error,omitempty"`
}

// UploadOptions control a WordPress upload.
type UploadOptions struct {
	Status   string // draft (default), publish, private or pending
	Title    string // post title for a single folder (default: folder name)
	Category string // category for every post (default: the parent folder name)
	Progress func(done, total int, name string)
}

func (wp *WordPress) client() *http.Client {
	if wp.Client != nil {
		return wp.Client
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

func (wp *WordPress) endpoint(p string) string {
	return strings.TrimRight(wp.Site, "/") + "/wp-json/wp/v2/" + p
}

func (wp *WordPress) do(method, p string, body io.Reader, contentType string, hdr map[string]string, out any) error {
	req, err := http.NewRequestWithContext(context.Background(), method, wp.endpoint(p), body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(wp.User, strings.ReplaceAll(wp.Password, " ", ""))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := wp.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Message == "" {
			e.Message = resp.Status
		}
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			e.Message += " (check the user name and the application password)"
		}
		return fmt.Errorf("WordPress: %s", html.UnescapeString(e.Message))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// Check verifies the site and the login.
func (wp *WordPress) Check() (string, error) {
	if !strings.HasPrefix(wp.Site, "https://") && !strings.HasPrefix(wp.Site, "http://localhost") && !strings.HasPrefix(wp.Site, "http://127.0.0.1") {
		return "", errors.New("use an https:// address, so the password isn't sent in the clear")
	}
	var me struct {
		Name string `json:"name"`
	}
	if err := wp.do("GET", "users/me?context=edit", nil, "", nil, &me); err != nil {
		return "", err
	}
	return me.Name, nil
}

func (wp *WordPress) category(name string) (int, error) {
	var found []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	if err := wp.do("GET", "categories?per_page=100&search="+url.QueryEscape(name), nil, "", nil, &found); err != nil {
		return 0, err
	}
	for _, c := range found {
		if strings.EqualFold(html.UnescapeString(c.Name), name) {
			return c.ID, nil
		}
	}
	var made struct {
		ID int `json:"id"`
	}
	b, _ := json.Marshal(map[string]string{"name": name})
	err := wp.do("POST", "categories", bytes.NewReader(b), "application/json", nil, &made)
	return made.ID, err
}

type mediaItem struct {
	ID        int    `json:"id"`
	SourceURL string `json:"source_url"`
}

func (wp *WordPress) upload(file string) (mediaItem, error) {
	f, err := os.Open(file)
	if err != nil {
		return mediaItem{}, err
	}
	defer f.Close()
	ct := mime.TypeByExtension(filepath.Ext(file))
	if ct == "" {
		ct = "application/octet-stream"
	}
	var m mediaItem
	err = wp.do("POST", "media", f, ct, map[string]string{
		"Content-Disposition": `attachment; filename="` + strings.ReplaceAll(filepath.Base(file), `"`, "") + `"`,
	}, &m)
	return m, err
}

// Upload sends an export to WordPress: every folder of pictures becomes a
// post with a gallery, titled with the folder name; the folder above it
// becomes the post's category. Posts are drafts unless asked otherwise, so
// nothing appears on the site before you have looked at it.
func (wp *WordPress) Upload(res Result, opt UploadOptions) ([]Gallery, error) {
	if opt.Status == "" {
		opt.Status = "draft"
	}
	switch opt.Status {
	case "draft", "publish", "private", "pending":
	default:
		return nil, errors.New("status must be draft, publish, private or pending")
	}
	byFolder := map[string][]Item{}
	for _, it := range res.Items {
		if it.Error == "" {
			byFolder[it.Folder] = append(byFolder[it.Folder], it)
		}
	}
	folders := make([]string, 0, len(byFolder))
	for f := range byFolder {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	total, done := 0, 0
	for _, f := range folders {
		total += len(byFolder[f])
	}
	var out []Gallery
	cats := map[string]int{}
	for _, folder := range folders {
		g := Gallery{Folder: folder, Title: path.Base(folder)}
		if folder == "" {
			g.Title = filepath.Base(res.Target)
		}
		if opt.Title != "" && len(folders) == 1 {
			g.Title = opt.Title
		}
		g.Category = opt.Category
		if g.Category == "" && strings.Contains(folder, "/") {
			g.Category = path.Base(path.Dir(folder))
		}
		var ids []mediaItem
		for _, it := range byFolder[folder] {
			m, err := wp.upload(it.Output)
			done++
			if opt.Progress != nil {
				opt.Progress(done, total, it.Output)
			}
			if err != nil {
				g.Error = err.Error()
				break
			}
			ids = append(ids, m)
		}
		g.Media = len(ids)
		if g.Error == "" && len(ids) > 0 {
			post := map[string]any{"title": g.Title, "status": opt.Status, "content": galleryBlock(ids)}
			if g.Category != "" {
				id, ok := cats[strings.ToLower(g.Category)]
				var err error
				if !ok {
					id, err = wp.category(g.Category)
					cats[strings.ToLower(g.Category)] = id
				}
				if err != nil {
					g.Error = err.Error()
				} else {
					post["categories"] = []int{id}
				}
			}
			if len(ids) > 0 {
				post["featured_media"] = ids[len(ids)/2].ID // a picture from the middle, like the folder covers
			}
			if g.Error == "" {
				b, _ := json.Marshal(post)
				var made struct {
					ID   int    `json:"id"`
					Link string `json:"link"`
				}
				if err := wp.do("POST", "posts", bytes.NewReader(b), "application/json", nil, &made); err != nil {
					g.Error = err.Error()
				} else {
					g.PostID, g.Link = made.ID, made.Link
				}
			}
		}
		out = append(out, g)
		if g.Error != "" && strings.Contains(g.Error, "password") {
			break // a login problem won't fix itself for the next folder
		}
	}
	return out, nil
}

// galleryBlock is a WordPress block-editor gallery of uploaded pictures.
func galleryBlock(ms []mediaItem) string {
	var b strings.Builder
	b.WriteString(`<!-- wp:gallery {"linkTo":"none"} -->` + "\n" + `<figure class="wp-block-gallery has-nested-images columns-default is-cropped">`)
	for _, m := range ms {
		fmt.Fprintf(&b, "\n"+`<!-- wp:image {"id":%d,"sizeSlug":"large","linkDestination":"none"} -->`+"\n"+
			`<figure class="wp-block-image size-large"><img src="%s" alt="" class="wp-image-%d"/></figure>`+"\n"+`<!-- /wp:image -->`,
			m.ID, html.EscapeString(m.SourceURL), m.ID)
	}
	b.WriteString("\n</figure>\n<!-- /wp:gallery -->")
	return b.String()
}

// ---------- rclone ----------

// RcloneAvailable reports whether the rclone program is installed.
func RcloneAvailable() (string, bool) {
	p, err := exec.LookPath("rclone")
	return p, err == nil
}

// Rclone copies an export folder to an rclone remote such as "b2:photos/2024"
// (set remotes up once with `rclone config`). Existing files at the remote
// are never deleted; rclone copy only adds and updates.
func Rclone(dir, remote string, out io.Writer) error {
	bin, ok := RcloneAvailable()
	if !ok {
		return errors.New("rclone is not installed: get it from https://rclone.org/downloads/ and run `rclone config` once to add your storage")
	}
	if !strings.Contains(remote, ":") {
		return errors.New(`the remote needs a name and a path, like "b2:photos/2024" (see rclone listremotes)`)
	}
	cmd := hidecmd.Command(bin, "copy", "--progress", dir, remote)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}
