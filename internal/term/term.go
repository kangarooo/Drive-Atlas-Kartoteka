// Package term puts the terminal into raw mode, reports its size and turns
// key presses into named keys. It uses only the standard library so the
// program builds anywhere without fetching dependencies.
package term

import (
	"errors"
	"os"
	"unicode/utf8"
)

// State holds what is needed to restore the terminal.
type State struct{ restore func() error }

// Restore puts the terminal back the way it was.
func (s *State) Restore() error {
	if s == nil || s.restore == nil {
		return nil
	}
	return s.restore()
}

// MakeRaw switches stdin to raw mode (no echo, no line buffering) and, on
// Windows, enables ANSI escape processing on stdout.
func MakeRaw() (*State, error) { return makeRaw(os.Stdin, os.Stdout) }

// Size returns the terminal width and height (80x24 if unknown).
func Size() (int, int) {
	w, h, err := size(os.Stdout)
	if err != nil || w <= 0 || h <= 0 {
		return 80, 24
	}
	return w, h
}

// IsTerminal reports whether stdout is an interactive terminal.
func IsTerminal() bool { return isTerminal(os.Stdout) }

// Key names produced by ReadKeys.
const (
	KeyUp        = "up"
	KeyDown      = "down"
	KeyLeft      = "left"
	KeyRight     = "right"
	KeyEnter     = "enter"
	KeyEsc       = "esc"
	KeyBackspace = "backspace"
	KeyTab       = "tab"
	KeyBackTab   = "shift+tab"
	KeyPgUp      = "pgup"
	KeyPgDn      = "pgdn"
	KeyHome      = "home"
	KeyEnd       = "end"
	KeyDelete    = "delete"
	KeyCtrlC     = "ctrl+c"
	KeyCtrlU     = "ctrl+u"
	KeyCtrlW     = "ctrl+w"
)

var escSeqs = map[string]string{
	"[A": KeyUp, "[B": KeyDown, "[C": KeyRight, "[D": KeyLeft,
	"OA": KeyUp, "OB": KeyDown, "OC": KeyRight, "OD": KeyLeft,
	"[H": KeyHome, "[F": KeyEnd, "OH": KeyHome, "OF": KeyEnd,
	"[1~": KeyHome, "[4~": KeyEnd, "[7~": KeyHome, "[8~": KeyEnd,
	"[5~": KeyPgUp, "[6~": KeyPgDn, "[3~": KeyDelete, "[Z": KeyBackTab,
}

// ParseKeys splits raw input bytes into key names. Printable characters are
// returned as themselves ("a", "ā", "/").
func ParseKeys(b []byte) []string {
	var keys []string
	for len(b) > 0 {
		c := b[0]
		switch {
		case c == 0x1b:
			if len(b) == 1 {
				keys = append(keys, KeyEsc)
				b = b[1:]
				continue
			}
			// Find the end of a CSI / SS3 sequence.
			if b[1] == '[' || b[1] == 'O' {
				j := 2
				for j < len(b) && !(b[j] >= 0x40 && b[j] <= 0x7e) {
					j++
				}
				if j < len(b) {
					seq := string(b[1 : j+1])
					if k, ok := escSeqs[seq]; ok {
						keys = append(keys, k)
					}
					b = b[j+1:]
					continue
				}
			}
			// Alt+key or lone ESC followed by something else.
			keys = append(keys, KeyEsc)
			b = b[1:]
		case c == '\r' || c == '\n':
			keys = append(keys, KeyEnter)
			b = b[1:]
		case c == '\t':
			keys = append(keys, KeyTab)
			b = b[1:]
		case c == 0x7f || c == 0x08:
			keys = append(keys, KeyBackspace)
			b = b[1:]
		case c == 0x03:
			keys = append(keys, KeyCtrlC)
			b = b[1:]
		case c == 0x15:
			keys = append(keys, KeyCtrlU)
			b = b[1:]
		case c == 0x17:
			keys = append(keys, KeyCtrlW)
			b = b[1:]
		case c < 0x20:
			b = b[1:] // other control characters are ignored
		default:
			r, n := utf8.DecodeRune(b)
			if r == utf8.RuneError && n <= 1 {
				b = b[1:]
				continue
			}
			keys = append(keys, string(r))
			b = b[n:]
		}
	}
	return keys
}

// ReadKeys reads from stdin until it fails, sending parsed keys to ch.
func ReadKeys(ch chan<- string) {
	buf := make([]byte, 256)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			close(ch)
			return
		}
		for _, k := range ParseKeys(buf[:n]) {
			ch <- k
		}
	}
}

// ReadPassword asks for a password on the terminal without showing it.
func ReadPassword(prompt string) (string, error) {
	if !isTerminal(os.Stdin) {
		return "", errors.New("no terminal to ask for a password")
	}
	os.Stdout.WriteString(prompt)
	st, err := MakeRaw()
	if err != nil {
		return "", err
	}
	defer func() {
		st.Restore()
		os.Stdout.WriteString("\r\n")
	}()
	var pw []rune
	buf := make([]byte, 64)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return "", err
		}
		for _, r := range string(buf[:n]) {
			switch r {
			case '\r', '\n':
				return string(pw), nil
			case 3: // Ctrl+C
				return "", errors.New("cancelled")
			case 127, 8:
				if len(pw) > 0 {
					pw = pw[:len(pw)-1]
				}
			default:
				if r >= 32 {
					pw = append(pw, r)
				}
			}
		}
	}
}
