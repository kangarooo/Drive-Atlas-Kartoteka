package drives

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
)

func TestRegisterAndIdentifyByMarker(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	vol := Volume{MountPoint: root, Label: "UNTITLED", UUID: "1234-ABCD", FSType: "exfat", Capacity: 1 << 40}

	d, warn, err := Register(store, vol, "Weddings SSD", false)
	if err != nil || warn != "" {
		t.Fatalf("Register: %v %q", err, warn)
	}
	if !d.HasMarker {
		t.Fatal("expected marker to be written")
	}
	m, err := ReadMarker(root)
	if err != nil || m.ID != d.ID || m.Label != "Weddings SSD" {
		t.Fatalf("marker = %+v, %v", m, err)
	}

	// Same drive, new mount point and a changed UUID (e.g. reformatted
	// partition table): still found through the marker.
	moved := vol
	moved.UUID = "FFFF-0000"
	got := Identify([]Volume{moved}, store.Drives())
	if got[0].Drive == nil || got[0].Drive.ID != d.ID || got[0].By != "marker" {
		t.Fatalf("identify by marker failed: %+v", got[0])
	}
}

func TestIdentifyByFingerprint(t *testing.T) {
	store, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	vol := Volume{MountPoint: root, Label: "EOS_DIGITAL", UUID: "B0B0-1234", FSType: "exfat", Capacity: 64 << 30}
	d, _, err := Register(store, vol, "Camera card", true) // no marker on camera cards
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, MarkerName)); !os.IsNotExist(err) {
		t.Fatal("marker must not be written with noMarker")
	}
	got := Identify([]Volume{vol}, store.Drives())
	if got[0].Drive == nil || got[0].Drive.ID != d.ID || got[0].By != "fingerprint" {
		t.Fatalf("fingerprint match failed: %+v", got[0])
	}
	// Same UUID but a very different size is a different disk.
	other := vol
	other.Capacity = 2 << 40
	if got := Identify([]Volume{other}, store.Drives()); got[0].Drive != nil {
		t.Fatal("size mismatch must not match")
	}
}

func TestCloneDetection(t *testing.T) {
	store, _ := catalog.Open(t.TempDir())
	a, b := t.TempDir(), t.TempDir()
	va := Volume{MountPoint: a, Label: "A", FSType: "ext4", Capacity: 1 << 30}
	d, _, err := Register(store, va, "Original", false)
	if err != nil {
		t.Fatal(err)
	}
	// Copy the marker to a second disk, as a disk-cloning tool would.
	data, _ := os.ReadFile(filepath.Join(a, MarkerName))
	_ = os.WriteFile(filepath.Join(b, MarkerName), data, 0o644)
	vb := Volume{MountPoint: b, Label: "A", FSType: "ext4", Capacity: 1 << 30}
	got := Identify([]Volume{va, vb}, store.Drives())
	if got[0].Drive == nil || got[0].Drive.ID != d.ID {
		t.Fatal("original not identified")
	}
	if !got[1].Clone || got[1].Drive != nil {
		t.Fatalf("clone not detected: %+v", got[1])
	}
	// Registering the clone gives it its own identity.
	d2, _, err := RegisterAmong(store, vb, []Volume{va}, "Clone", false)
	if err != nil {
		t.Fatal(err)
	}
	if d2.ID == d.ID {
		t.Fatal("clone must get a new ID")
	}
}

func TestListDoesNotFail(t *testing.T) {
	if _, err := List(); err != nil {
		t.Skip("volume listing unsupported here:", err)
	}
}

func TestIsOSPartition(t *testing.T) {
	hidden := []Volume{
		{MountPoint: "/boot", Label: "kubuntu_boot", FSType: "ext4", Capacity: 2 << 30},
		{MountPoint: "/boot/efi", FSType: "vfat", Capacity: 512 << 20},
		{MountPoint: "/media/janis/kubuntu_boot", Label: "kubuntu_boot", FSType: "ext4", Capacity: 2 << 30},
		{MountPoint: "/media/janis/ESP", Label: "ESP", FSType: "vfat", Capacity: 300 << 20},
		{MountPoint: "E:\\", Label: "Recovery", FSType: "ntfs", Capacity: 1 << 30},
		{MountPoint: "/System/Volumes/Preboot", Label: "Preboot", FSType: "apfs", Capacity: 1 << 30},
	}
	for _, v := range hidden {
		if !IsOSPartition(v) {
			t.Errorf("%s (%s) should be hidden", v.MountPoint, v.Label)
		}
	}
	shown := []Volume{
		{MountPoint: "/", FSType: "ext4", Capacity: 500 << 30, System: true},
		{MountPoint: "/media/janis/WD_PASSPORT", Label: "WD_PASSPORT", FSType: "exfat", Capacity: 2 << 40},
		{MountPoint: "/media/janis/EOS_DIGITAL", Label: "EOS_DIGITAL", FSType: "vfat", Capacity: 1 << 30, Removable: true},
		{MountPoint: "/media/janis/boot", Label: "boot", FSType: "vfat", Capacity: 8 << 30, Removable: true},
		{MountPoint: "/Volumes/Photos 2024", Label: "Photos 2024", FSType: "apfs", Capacity: 4 << 40},
	}
	for _, v := range shown {
		if IsOSPartition(v) {
			t.Errorf("%s (%s) should be shown", v.MountPoint, v.Label)
		}
	}
}

func TestLegacyMarkerIsRenamed(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, LegacyMarkerName), []byte(`{"id":"abc123","label":"Old"}`), 0o644)
	m, err := ReadMarker(root)
	if err != nil || m.ID != "abc123" {
		t.Fatalf("legacy marker not read: %+v %v", m, err)
	}
	if _, err := os.Stat(filepath.Join(root, MarkerName)); err != nil {
		t.Fatal("legacy marker was not renamed to " + MarkerName)
	}
	if _, err := os.Stat(filepath.Join(root, LegacyMarkerName)); !os.IsNotExist(err) {
		t.Fatal("old marker still there")
	}
}
