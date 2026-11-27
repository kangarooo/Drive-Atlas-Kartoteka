//go:build !linux && !darwin && !windows

package drives

import "errors"

func listVolumes() ([]Volume, error) {
	return nil, errors.New("listing drives is not supported on this OS yet; use `drive-atlas add <path>`")
}

func hideFile(string) {}

func isCaseInsensitiveFS() bool { return false }
