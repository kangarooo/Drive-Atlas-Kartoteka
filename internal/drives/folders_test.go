package drives

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

// fakeHome points the home folder at a temporary directory.
func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows
	r, err := HomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAddHomeAndSubfolderSeparately(t *testing.T) {
	home := fakeHome(t)
	if err := os.MkdirAll(filepath.Join(home, "Pictures", "2024"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, _ := catalog.Open(t.TempDir())

	h, err := AddFolder(store, "~", "")
	if err != nil {
		t.Fatalf("add ~: %v", err)
	}
	p, err := AddFolder(store, "~/Pictures", "Photos")
	if err != nil {
		t.Fatalf("add ~/Pictures: %v", err)
	}
	if h.ID == p.ID {
		t.Fatal("~ and ~/Pictures must be separate entries")
	}
	if !samePath(h.Folder, home) || !samePath(p.Folder, filepath.Join(home, "Pictures")) {
		t.Fatalf("folders = %q, %q", h.Folder, p.Folder)
	}
	if p.Label != "Photos" || h.Label == "" {
		t.Fatalf("labels = %q, %q", h.Label, p.Label)
	}
	// Adding the same folder again updates it instead of duplicating.
	again, err := AddFolder(store, filepath.Join(home, "Pictures"), "")
	if err != nil || again.ID != p.ID || again.Label != "Photos" {
		t.Fatalf("re-add: %+v %v", again, err)
	}
	if n := len(store.Drives()); n != 2 {
		t.Fatalf("%d drives, want 2", n)
	}
	if !HomeCatalogued(store) {
		t.Fatal("home should count as catalogued")
	}
	// Nothing is written into the folders.
	for _, f := range []string{home, filepath.Join(home, "Pictures")} {
		if _, err := os.Stat(filepath.Join(f, MarkerName)); !os.IsNotExist(err) {
			t.Fatalf("marker written to %s", f)
		}
	}

	online, matches, err := Connected(store)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []catalog.Drive{h, p} {
		v, ok := online[d.ID]
		if !ok {
			t.Fatalf("%s not online", d.Label)
		}
		if !samePath(v.MountPoint, d.Folder) {
			t.Fatalf("%s mount = %q, want %q", d.Label, v.MountPoint, d.Folder)
		}
	}
	for _, m := range matches {
		if m.Drive != nil && m.Drive.Folder == "" {
			t.Fatalf("a volume was matched to a folder entry: %+v", m)
		}
	}
}

func TestFolderOutsideHomeRefused(t *testing.T) {
	fakeHome(t)
	store, _ := catalog.Open(t.TempDir())
	outside := t.TempDir()
	if _, err := AddFolder(store, outside, ""); err == nil {
		t.Fatal("a folder outside the home folder must be refused")
	}
	if _, err := AddFolder(store, "~/does-not-exist", ""); err == nil {
		t.Fatal("a missing folder must be refused")
	}
}

func TestFolderOfflineOnOtherComputer(t *testing.T) {
	home := fakeHome(t)
	store, _ := catalog.Open(t.TempDir())
	d, err := AddFolder(store, home, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = store.UpdateDrive(d.ID, func(dd *catalog.Drive) { dd.Host = "some-other-computer-xyz" })
	online, _, _ := Connected(store)
	if _, ok := online[d.ID]; ok && hostname() != "" {
		t.Fatal("a folder of another computer must be offline here")
	}
	if HomeCatalogued(store) && hostname() != "" {
		t.Fatal("home of another computer must not count as catalogued here")
	}
}

func TestFolderNotMatchedByVolumeFingerprint(t *testing.T) {
	store, _ := catalog.Open(t.TempDir())
	vol := Volume{MountPoint: t.TempDir(), Label: "root", UUID: "AAAA-1111", FSType: "ext4", Capacity: 1 << 40, System: true}
	f := catalog.Drive{ID: "f1", Label: "Home", Folder: t.TempDir(), UUID: vol.UUID, Capacity: vol.Capacity}
	if err := store.PutDrive(f); err != nil {
		t.Fatal(err)
	}
	if got := Identify([]Volume{vol}, store.Drives()); got[0].Drive != nil {
		t.Fatalf("system volume matched folder entry %+v", got[0].Drive)
	}
}

func TestMigrateOldHomeEntry(t *testing.T) {
	store, _ := catalog.Open(t.TempDir())
	mount := t.TempDir()
	if err := os.MkdirAll(filepath.Join(mount, "home", "janis"), 0o755); err != nil {
		t.Fatal(err)
	}
	vol := Volume{MountPoint: mount, UUID: "BBBB-2222", FSType: "ext4", Capacity: 1 << 40, System: true}
	old := catalog.Drive{ID: "old1", Label: "This computer", Role: "system", ScanRoot: "home/janis",
		UUID: vol.UUID, Capacity: vol.Capacity, FSType: "ext4"}
	if err := store.PutDrive(old); err != nil {
		t.Fatal(err)
	}
	m := Identify([]Volume{vol}, store.Drives())[0]
	if m.Drive == nil {
		t.Fatal("old entry not matched")
	}
	migrateFolder(store, m.Drive, vol)
	d, _ := store.Drive("old1")
	if d.Folder != filepath.Join(mount, "home", "janis") || d.ScanRoot != "" || d.Role != "" {
		t.Fatalf("not migrated: %+v", d)
	}
}

func TestExpandPath(t *testing.T) {
	home := fakeHome(t)
	got, err := ExpandPath("~/Pictures")
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := resolvePath(filepath.Dir(got)); !samePath(r, home) || filepath.Base(got) != "Pictures" {
		t.Fatalf("ExpandPath = %q (home %q)", got, home)
	}
}

func TestOwnDiskNeverGetsMarker(t *testing.T) {
	store, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	vol := Volume{MountPoint: root, Label: "sys", UUID: "CCCC-3333", FSType: "ext4", Capacity: 1 << 40, System: true}
	d, _, err := RegisterAmong(store, vol, nil, "x", false)
	if err != nil {
		t.Fatal(err)
	}
	if d.HasMarker {
		t.Fatal("no marker on the system disk")
	}
	if _, err := os.Stat(filepath.Join(root, MarkerName)); !os.IsNotExist(err) {
		t.Fatal("marker written to the system disk")
	}
}
