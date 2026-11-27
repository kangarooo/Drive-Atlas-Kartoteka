package term

import (
	"reflect"
	"testing"
)

func TestParseKeys(t *testing.T) {
	cases := map[string][]string{
		"\x1b[A":    {KeyUp},
		"\x1bOB":    {KeyDown},
		"\x1b[5~":   {KeyPgUp},
		"\x1b":      {KeyEsc},
		"\r":        {KeyEnter},
		"\x7f":      {KeyBackspace},
		"jk/":       {"j", "k", "/"},
		"ā":         {"ā"},
		"\x1b[Bq":   {KeyDown, "q"},
		"\x03":      {KeyCtrlC},
		"\x1b[1;5C": {}, // unknown modified arrow is ignored
	}
	for in, want := range cases {
		got := ParseKeys([]byte(in))
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ParseKeys(%q) = %q, want %q", in, got, want)
		}
	}
}
