// Package vault encrypts a stream with a password, so a backup can be kept
// on a drive or online storage that others can read.
//
// Format (all numbers big-endian):
//
//	"KARTVLT1" | salt (16 bytes) | PBKDF2 iterations (uint32)
//	chunks: plaintext length (uint32) | AES-256-GCM sealed chunk
//
// The key comes from the password with PBKDF2-HMAC-SHA256. Each chunk holds
// up to 1 MiB; its nonce is the chunk number, and the chunk number and an
// end flag are authenticated with it, so chunks can't be reordered, dropped
// or the stream cut short without the reader noticing. A wrong password or
// any changed byte makes reading fail.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
)

const (
	magic      = "KARTVLT1"
	chunkSize  = 1 << 20
	Iterations = 600_000 // OWASP's recommendation for PBKDF2-HMAC-SHA256
)

// ErrPassword is returned for a wrong password (or a damaged file).
var ErrPassword = errors.New("wrong password, or the backup file is damaged")

func gcmFor(password string, salt []byte, iter int) (cipher.AEAD, error) {
	key, err := pbkdf2.Key(sha256.New, password, salt, iter, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonce(n uint64, size int) []byte {
	b := make([]byte, size)
	binary.BigEndian.PutUint64(b[size-8:], n)
	return b
}

func aad(n uint64, last bool) []byte {
	b := make([]byte, 9)
	binary.BigEndian.PutUint64(b, n)
	if last {
		b[8] = 1
	}
	return b
}

// Writer encrypts what is written to it. Close must be called to write the
// final chunk.
type Writer struct {
	w    io.Writer
	aead cipher.AEAD
	buf  []byte
	n    uint64
	err  error
}

// NewWriter starts an encrypted stream on w.
func NewWriter(w io.Writer, password string) (*Writer, error) {
	return newWriter(w, password, Iterations)
}

func newWriter(w io.Writer, password string, iter int) (*Writer, error) {
	if len(password) < 8 {
		return nil, errors.New("use a password of at least 8 characters")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	aead, err := gcmFor(password, salt, iter)
	if err != nil {
		return nil, err
	}
	hdr := append([]byte(magic), salt...)
	hdr = binary.BigEndian.AppendUint32(hdr, uint32(iter))
	if _, err := w.Write(hdr); err != nil {
		return nil, err
	}
	return &Writer{w: w, aead: aead, buf: make([]byte, 0, chunkSize)}, nil
}

func (v *Writer) Write(p []byte) (int, error) {
	if v.err != nil {
		return 0, v.err
	}
	total := len(p)
	for len(p) > 0 {
		room := chunkSize - len(v.buf)
		take := room
		if len(p) < take {
			take = len(p)
		}
		v.buf = append(v.buf, p[:take]...)
		p = p[take:]
		if len(v.buf) == chunkSize && len(p) > 0 {
			if v.err = v.flush(false); v.err != nil {
				return total - len(p), v.err
			}
		}
	}
	return total, nil
}

func (v *Writer) flush(last bool) error {
	sealed := v.aead.Seal(nil, nonce(v.n, v.aead.NonceSize()), v.buf, aad(v.n, last))
	hdr := binary.BigEndian.AppendUint32(nil, uint32(len(v.buf)))
	if last {
		hdr[0] |= 0x80 // top bit marks the last chunk (chunks are ≤ 1 MiB)
	}
	if _, err := v.w.Write(hdr); err != nil {
		return err
	}
	if _, err := v.w.Write(sealed); err != nil {
		return err
	}
	v.n++
	v.buf = v.buf[:0]
	return nil
}

// Close writes the last chunk.
func (v *Writer) Close() error {
	if v.err != nil {
		return v.err
	}
	v.err = errors.New("closed")
	return v.flush(true)
}

// Reader decrypts a stream made by Writer.
type Reader struct {
	r    io.Reader
	aead cipher.AEAD
	buf  []byte
	n    uint64
	done bool
}

// NewReader checks the header and the password (by opening the first chunk).
func NewReader(r io.Reader, password string) (*Reader, error) {
	hdr := make([]byte, len(magic)+16+4)
	if _, err := io.ReadFull(r, hdr); err != nil || string(hdr[:len(magic)]) != magic {
		return nil, errors.New("not a Drive Atlas encrypted backup")
	}
	iter := int(binary.BigEndian.Uint32(hdr[len(magic)+16:]))
	if iter < 1000 || iter > 50_000_000 {
		return nil, errors.New("not a Drive Atlas encrypted backup")
	}
	aead, err := gcmFor(password, hdr[len(magic):len(magic)+16], iter)
	if err != nil {
		return nil, err
	}
	v := &Reader{r: r, aead: aead}
	if err := v.next(); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *Reader) next() error {
	var lb [4]byte
	if _, err := io.ReadFull(v.r, lb[:]); err != nil {
		return errors.New("the backup file is cut short")
	}
	last := lb[0]&0x80 != 0
	lb[0] &^= 0x80
	n := int(binary.BigEndian.Uint32(lb[:]))
	if n > chunkSize {
		return ErrPassword
	}
	sealed := make([]byte, n+v.aead.Overhead())
	if _, err := io.ReadFull(v.r, sealed); err != nil {
		return errors.New("the backup file is cut short")
	}
	plain, err := v.aead.Open(sealed[:0], nonce(v.n, v.aead.NonceSize()), sealed, aad(v.n, last))
	if err != nil {
		return ErrPassword
	}
	v.n++
	v.buf = plain
	v.done = last
	return nil
}

func (v *Reader) Read(p []byte) (int, error) {
	for len(v.buf) == 0 {
		if v.done {
			return 0, io.EOF
		}
		if err := v.next(); err != nil {
			return 0, err
		}
	}
	n := copy(p, v.buf)
	v.buf = v.buf[n:]
	return n, nil
}
