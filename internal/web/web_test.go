package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func testServer(t *testing.T) (*server, *catalog.Store) {
	t.Helper()
	st, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := catalog.Drive{ID: "d1", Label: "Archive"}
	if err := st.PutDrive(d); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntries("d1", []catalog.Entry{
		{Path: "Smith", IsDir: true},
		{Path: "Smith/IMG_1.CR2", Size: 100},
		{Path: "Smith/notes.txt", Size: 5},
	}); err != nil {
		t.Fatal(err)
	}
	return &server{store: st, token: "tok", host: "127.0.0.1:1234", views: map[string]*view{}}, st
}

func do(s *server, method, target, token, host string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader("{}"))
	req.Host = host
	if token != "" {
		req.Header.Set("X-Drive-Atlas-Token", token)
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	return rec
}

func TestGuard(t *testing.T) {
	s, _ := testServer(t)
	if c := do(s, "GET", "/api/ls?d=d1", "", s.host).Code; c != http.StatusForbidden {
		t.Fatalf("no token: %d", c)
	}
	if c := do(s, "GET", "/api/ls?d=d1", "wrong", s.host).Code; c != http.StatusForbidden {
		t.Fatalf("wrong token: %d", c)
	}
	if c := do(s, "GET", "/api/ls?d=d1", "tok", "evil.example:1234").Code; c != http.StatusForbidden {
		t.Fatalf("foreign host: %d", c)
	}
	if c := do(s, "GET", "/", "", s.host).Code; c != http.StatusForbidden {
		t.Fatalf("page without cookie: %d", c)
	}
	if c := do(s, "GET", "/?t=tok", "", s.host).Code; c != http.StatusFound {
		t.Fatalf("login link: %d", c)
	}
}

func TestListAndSearch(t *testing.T) {
	s, _ := testServer(t)
	rec := do(s, "GET", "/api/ls?d=d1&dir=Smith", "tok", s.host)
	if rec.Code != 200 {
		t.Fatalf("ls: %d %s", rec.Code, rec.Body)
	}
	var ls struct {
		Online  bool
		Entries []entryJSON
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ls)
	if len(ls.Entries) != 2 || ls.Entries[0].Kind != "raw" || ls.Online {
		t.Fatalf("ls = %+v", ls)
	}
	rec = do(s, "GET", "/api/search?q=type:raw", "tok", s.host)
	var sr struct{ Total int }
	_ = json.Unmarshal(rec.Body.Bytes(), &sr)
	if sr.Total != 1 {
		t.Fatalf("search total = %d (%s)", sr.Total, rec.Body)
	}
	// Opening a file on an unplugged drive explains where the drive is.
	_ = s.store.UpdateDrive("d1", func(d *catalog.Drive) { d.Location = "shelf B" })
	req := httptest.NewRequest("POST", "/api/open", strings.NewReader(`{"d":"d1","p":"Smith/notes.txt"}`))
	req.Host = s.host
	req.Header.Set("X-Drive-Atlas-Token", "tok")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "shelf B") {
		t.Fatalf("open offline: %d %s", w.Code, w.Body)
	}
}

func post(s *server, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", target, strings.NewReader(body))
	req.Host = s.host
	req.Header.Set("X-Drive-Atlas-Token", "tok")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	return w
}

func TestAddHomeFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, "Pictures"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "Pictures", "a.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, st := testServer(t)

	// The home folder is offered until it is catalogued.
	var dr struct{ Volumes []volumeJSON }
	_ = json.Unmarshal(do(s, "GET", "/api/drives", "tok", s.host).Body.Bytes(), &dr)
	offered := false
	for _, v := range dr.Volumes {
		offered = offered || v.Home
	}
	if !offered {
		t.Fatalf("home folder not offered: %+v", dr.Volumes)
	}

	w := post(s, "/api/add", `{"mount":"~","label":"This computer","thumbs":"none"}`)
	if w.Code != 200 {
		t.Fatalf("add ~: %d %s", w.Code, w.Body)
	}
	waitScan(t, s)
	w = post(s, "/api/add", `{"folder":"~/Pictures","label":"Photos","thumbs":"none"}`)
	if w.Code != 200 {
		t.Fatalf("add ~/Pictures: %d %s", w.Code, w.Body)
	}
	waitScan(t, s)
	if w := post(s, "/api/add", `{"folder":"/etc"}`); w.Code != 400 {
		t.Fatalf("folder outside home: %d %s", w.Code, w.Body)
	}

	n := 0
	for _, d := range st.Drives() {
		if d.Folder == "" {
			continue
		}
		n++
		if d.Label == "Photos" && d.FileCount != 1 {
			t.Fatalf("Photos scanned %d files", d.FileCount)
		}
	}
	if n != 2 {
		t.Fatalf("%d folder entries, want 2", n)
	}
	dr.Volumes = nil
	_ = json.Unmarshal(do(s, "GET", "/api/drives", "tok", s.host).Body.Bytes(), &dr)
	for _, v := range dr.Volumes {
		if v.Home {
			t.Fatal("home folder still offered after adding it")
		}
	}
}

func waitScan(t *testing.T, s *server) {
	t.Helper()
	for i := 0; i < 500; i++ {
		s.mu.Lock()
		done := s.scanning == nil || s.scanning.Done
		s.mu.Unlock()
		if done {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("scan did not finish")
}

func TestCleanupPlanFlow(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for p, body := range map[string]string{"Docs/offer final.txt": "price 1\n", "Docs/offer final (2).txt": "price 2\n", "Shoot/Shoot/a.txt": "x"} {
		full := filepath.Join(home, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(body), 0o644)
	}
	os.Chtimes(filepath.Join(home, "Docs/offer final.txt"), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	s, _ := testServer(t)
	if w := post(s, "/api/add", `{"mount":"~","thumbs":"none"}`); w.Code != 200 {
		t.Fatalf("add: %s", w.Body)
	}
	waitScan(t, s)

	var vs struct{ Families []struct{ Key string } }
	_ = json.Unmarshal(do(s, "GET", "/api/versions?all=1", "tok", s.host).Body.Bytes(), &vs)
	if len(vs.Families) != 1 {
		t.Fatalf("families: %+v", vs)
	}
	var fl struct{ Flats []struct{ Key string } }
	_ = json.Unmarshal(do(s, "GET", "/api/flatten", "tok", s.host).Body.Bytes(), &fl)
	if len(fl.Flats) != 1 {
		t.Fatalf("flats: %+v", fl)
	}
	w := post(s, "/api/plan/new", `{"kind":"flatten","key":`+strconv.Quote(fl.Flats[0].Key)+`}`)
	var p struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	if w.Code != 200 || p.ID == "" {
		t.Fatalf("plan: %d %s", w.Code, w.Body)
	}
	w = post(s, "/api/plan/apply", `{"id":"`+p.ID+`","dry":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"done":2`) {
		t.Fatalf("dry: %s", w.Body)
	}
	if _, err := os.Stat(filepath.Join(home, "Shoot/Shoot/a.txt")); err != nil {
		t.Fatal("dry run changed files")
	}
	if w = post(s, "/api/plan/apply", `{"id":"`+p.ID+`"}`); w.Code != 200 {
		t.Fatalf("apply: %s", w.Body)
	}
	if _, err := os.Stat(filepath.Join(home, "Shoot/a.txt")); err != nil {
		t.Fatal("not applied")
	}
	if w = post(s, "/api/plan/rm", `{"id":"`+p.ID+`"}`); w.Code != 409 {
		t.Fatal("an applied plan must not be removable")
	}
	if w = post(s, "/api/plan/undo", `{"id":"`+p.ID+`"}`); w.Code != 200 {
		t.Fatalf("undo: %s", w.Body)
	}
	if _, err := os.Stat(filepath.Join(home, "Shoot/Shoot/a.txt")); err != nil {
		t.Fatal("not undone")
	}
	r := do(s, "GET", "/api/diff?"+url.Values{"da": {p.ID}}.Encode(), "tok", s.host)
	if r.Code == 200 {
		t.Fatal("diff with an unknown drive must fail")
	}
}

func TestOrganizeAPI(t *testing.T) {
	st, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Disk"})
	_ = st.SaveEntries("d", []catalog.Entry{{Path: "In/a.jpg", Size: 1, ModTime: 1_718_000_000}, {Path: "In/b.jpg", Size: 1, ModTime: 1_718_100_000}})
	s := &server{store: st, token: "tok", host: "127.0.0.1:1234", views: map[string]*view{}}
	w := post(s, "/api/organize", `{"drive":"d","folder":"In","kind":"rename","template":"{client}_{seq:2}","vars":{"client":"Ann"}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Ann_01") || !strings.Contains(w.Body.String(), "Ann_02") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if ps, _ := os.ReadDir(filepath.Join(st.Home, "plans")); len(ps) != 0 {
		t.Fatal("a preview must not save a plan")
	}
	if w := post(s, "/api/organize", `{"drive":"d","folder":"In","kind":"rename","template":"{client}"}`); w.Code != 422 {
		t.Fatalf("missing field: %d", w.Code)
	}
	if w := post(s, "/api/organize", `{"drive":"d","folder":"In","kind":"sort","template":"{date:YYYY}","save":true}`); w.Code != 200 {
		t.Fatalf("save: %s", w.Body)
	}
	if ps, _ := os.ReadDir(filepath.Join(st.Home, "plans")); len(ps) != 1 {
		t.Fatal("plan not saved")
	}
}

func TestProtectAPI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, p := range []string{"A", "B", "Card/DCIM/100CANON"} {
		os.MkdirAll(filepath.Join(home, filepath.FromSlash(p)), 0o755)
	}
	os.WriteFile(filepath.Join(home, "Card/DCIM/100CANON/IMG_1.JPG"), []byte("photo"), 0o644)
	s, st := testServer(t)
	for _, f := range []string{"~/A", "~/B"} {
		if w := post(s, "/api/add", `{"folder":"`+f+`","thumbs":"none"}`); w.Code != 200 {
			t.Fatalf("add %s: %s", f, w.Body)
		}
		waitScan(t, s)
	}
	var ids []string
	for _, d := range st.Drives() {
		if d.Folder != "" {
			ids = append(ids, d.ID)
		}
	}
	body := `{"source":"~/Card","pattern":"","targets":[{"drive":"` + ids[0] + `","folder":"Imp"},{"drive":"` + ids[1] + `","folder":"Imp"}]}`
	w := post(s, "/api/protect/offload", body)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"safe":true`) {
		t.Fatalf("offload: %d %s", w.Code, w.Body)
	}
	for _, d := range []string{"A", "B"} {
		if b, err := os.ReadFile(filepath.Join(home, d, "Imp/DCIM/100CANON/IMG_1.JPG")); err != nil || string(b) != "photo" {
			t.Fatalf("not copied to %s: %v", d, err)
		}
	}
	r := do(s, "GET", "/api/protect/status?all=1", "tok", s.host)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "shoots") {
		t.Fatalf("status: %s", r.Body)
	}
	r = do(s, "GET", "/api/protect/health", "tok", s.host)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "warnings") {
		t.Fatalf("health: %s", r.Body)
	}
	if r := do(s, "GET", "/api/protect/reinstall", "tok", s.host); r.Code != 409 {
		t.Fatalf("reinstall without a catalogued home: %d", r.Code)
	}
}
