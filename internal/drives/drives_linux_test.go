//go:build linux

package drives

import "testing"

func TestSubvolumeRootsAreVolumes(t *testing.T) {
	for _, c := range []struct {
		fs, mp string
		want   bool
	}{
		{"btrfs", "/", true},        // Fedora: / is subvolume "/root"
		{"btrfs", "/home", true},    // and /home is "/home" or "/@home"
		{"ext4", "/", true},         // container / WSL root
		{"ext4", "/media/x", false}, // a bind mount of a sub-folder
		{"ext4", "/home/j/data", false},
	} {
		if got := subvolumeRoot(c.fs, c.mp); got != c.want {
			t.Errorf("subvolumeRoot(%q, %q) = %v, want %v", c.fs, c.mp, got, c.want)
		}
	}
}
