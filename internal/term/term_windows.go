//go:build windows

package term

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode             = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode             = kernel32.NewProc("SetConsoleMode")
	procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procSetConsoleOutputCP         = kernel32.NewProc("SetConsoleOutputCP")
	procGetConsoleOutputCP         = kernel32.NewProc("GetConsoleOutputCP")
)

const (
	enableProcessedInput         = 0x0001
	enableLineInput              = 0x0002
	enableEchoInput              = 0x0004
	enableVirtualTerminalInput   = 0x0200
	enableProcessedOutput        = 0x0001
	enableVirtualTerminalProcess = 0x0004
	cpUTF8                       = 65001
)

func getMode(f *os.File) (uint32, error) {
	var m uint32
	r, _, e := procGetConsoleMode.Call(f.Fd(), uintptr(unsafe.Pointer(&m)))
	if r == 0 {
		return 0, e
	}
	return m, nil
}

func setMode(f *os.File, m uint32) error {
	r, _, e := procSetConsoleMode.Call(f.Fd(), uintptr(m))
	if r == 0 {
		return e
	}
	return nil
}

func makeRaw(in, out *os.File) (*State, error) {
	inMode, err := getMode(in)
	if err != nil {
		return nil, err
	}
	outMode, err := getMode(out)
	if err != nil {
		return nil, err
	}
	oldCP, _, _ := procGetConsoleOutputCP.Call()
	raw := inMode &^ (enableEchoInput | enableLineInput | enableProcessedInput)
	raw |= enableVirtualTerminalInput
	if err := setMode(in, raw); err != nil {
		return nil, err
	}
	if err := setMode(out, outMode|enableProcessedOutput|enableVirtualTerminalProcess); err != nil {
		_ = setMode(in, inMode)
		return nil, errors.New("this console does not support ANSI colours; use Windows Terminal")
	}
	procSetConsoleOutputCP.Call(cpUTF8)
	return &State{restore: func() error {
		procSetConsoleOutputCP.Call(oldCP)
		_ = setMode(out, outMode)
		return setMode(in, inMode)
	}}, nil
}

type coord struct{ X, Y int16 }
type smallRect struct{ Left, Top, Right, Bottom int16 }
type screenBufferInfo struct {
	Size              coord
	CursorPosition    coord
	Attributes        uint16
	Window            smallRect
	MaximumWindowSize coord
}

func size(f *os.File) (int, int, error) {
	var info screenBufferInfo
	r, _, e := procGetConsoleScreenBufferInfo.Call(f.Fd(), uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return 0, 0, e
	}
	return int(info.Window.Right-info.Window.Left) + 1, int(info.Window.Bottom-info.Window.Top) + 1, nil
}

func isTerminal(f *os.File) bool {
	_, err := getMode(f)
	return err == nil
}
