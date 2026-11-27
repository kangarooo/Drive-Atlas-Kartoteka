package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		req.Header.Set("X-Kart-Token", token)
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
	req.Header.Set("X-Kart-Token", "tok")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "shelf B") {
		t.Fatalf("open offline: %d %s", w.Code, w.Body)
	}
}
