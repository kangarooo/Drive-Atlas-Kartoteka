package vault

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"testing"
)

func roundTrip(t *testing.T, data []byte) []byte {
	var enc bytes.Buffer
	w, err := newWriter(&enc, "correct horse", 2000)
	if err != nil {
		t.Fatal(err)
	}
	// Write in odd pieces.
	for p := data; len(p) > 0; {
		n := 777777
		if n > len(p) {
			n = len(p)
		}
		w.Write(p[:n])
		p = p[n:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return enc.Bytes()
}

func TestRoundTripAndTampering(t *testing.T) {
	for _, size := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 12345} {
		data := make([]byte, size)
		rand.Read(data)
		enc := roundTrip(t, data)
		r, err := NewReader(bytes.NewReader(enc), "correct horse")
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("size %d: round trip failed (%v)", size, err)
		}
		if size > 0 && bytes.Contains(enc, data[:min(len(data), 64)]) && size >= 64 {
			t.Fatal("plaintext visible")
		}
	}
	data := make([]byte, 2*chunkSize+10)
	rand.Read(data)
	enc := roundTrip(t, data)
	if _, err := NewReader(bytes.NewReader(enc), "wrong horse!"); !errors.Is(err, ErrPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	read := func(b []byte) error {
		r, err := NewReader(bytes.NewReader(b), "correct horse")
		if err != nil {
			return err
		}
		_, err = io.ReadAll(r)
		return err
	}
	flipped := append([]byte(nil), enc...)
	flipped[len(flipped)/2] ^= 1
	if read(flipped) == nil {
		t.Fatal("a changed byte went unnoticed")
	}
	if read(enc[:len(enc)-100]) == nil {
		t.Fatal("a cut-off file went unnoticed")
	}
	// Dropping the last chunk entirely (stream ends on a full chunk).
	first := 8 + 16 + 4 + 4 + chunkSize + 16
	if read(enc[:first+4+chunkSize+16]) == nil {
		t.Fatal("missing last chunk went unnoticed")
	}
	if _, err := NewWriter(io.Discard, "short"); err == nil {
		t.Fatal("short passwords must be refused")
	}
}
