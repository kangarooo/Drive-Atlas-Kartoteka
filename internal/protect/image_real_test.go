package protect

import (
	"os"
	"strings"
	"testing"
)

// TestRealImage opens a real disk image with the system's tools. CI makes
// the image (ext4 on Linux, FAT32 on macOS, NTFS VHDX on Windows) and sets
// DRIVE_ATLAS_IMAGE_TEST to its path and DRIVE_ATLAS_IMAGE_USER to the user folder in it.
func TestRealImage(t *testing.T) {
	img := os.Getenv("DRIVE_ATLAS_IMAGE_TEST")
	if img == "" {
		t.Skip("set DRIVE_ATLAS_IMAGE_TEST (done in CI)")
	}
	m, err := MountImage(img)
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	defer func() {
		if err := UnmountImage(m); err != nil {
			t.Errorf("unmount: %v", err)
		}
	}()
	t.Logf("mounted %s at %v", m.Device, m.Volumes)
	var homes []OldHome
	for _, v := range m.Volumes {
		homes = append(homes, FindHomes(v)...)
	}
	want := os.Getenv("DRIVE_ATLAS_IMAGE_USER")
	var found *OldHome
	for i, h := range homes {
		if strings.EqualFold(h.User, want) {
			found = &homes[i]
		}
	}
	if found == nil {
		t.Fatalf("user %q not found in %+v", want, homes)
	}
	res, err := ImportHome(found.Path, t.TempDir(), nil, true, nil)
	if err != nil || res.Copied == 0 {
		t.Fatalf("import dry run: %+v %v", res, err)
	}
	t.Logf("would import %d files (%d bytes) from %s", res.Copied, res.Bytes, found.Path)
}
