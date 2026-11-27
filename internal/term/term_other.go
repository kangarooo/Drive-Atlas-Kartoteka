//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package term

import (
	"errors"
	"os"
)

func makeRaw(_, _ *os.File) (*State, error) {
	return nil, errors.New("interactive mode is not supported on this OS")
}

func size(*os.File) (int, int, error) { return 80, 24, nil }

func isTerminal(*os.File) bool { return false }
