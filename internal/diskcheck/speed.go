package diskcheck

import (
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/format"
)

const (
	chunk = 4 << 20 // 4 MB per write/read
	align = 4096
)

// SpeedFile is the temporary file a speed test writes (and deletes).
const SpeedFile = ".drive-atlas-speedtest.tmp"

// alignedBuf returns a buffer whose start is aligned for direct I/O.
func alignedBuf(n int) []byte {
	b := make([]byte, n+align)
	off := 0
	if r := int(uintptr(unsafe.Pointer(&b[0])) & (align - 1)); r != 0 {
		off = align - r
	}
	return b[off : off+n]
}

// SpeedTest writes sizeMB to a file on the drive, reads it back and does
// random 4 KB reads for a few seconds, bypassing the system's cache where it
// can, then deletes the file. progress gets the phase and how far it is (0–1).
func SpeedTest(root string, free uint64, sizeMB int, progress func(phase string, done float64)) (Speed, error) {
	if sizeMB <= 0 {
		sizeMB = 256
	}
	sizeMB = (sizeMB + 3) / 4 * 4
	need := uint64(sizeMB)<<20 + 64<<20
	if free > 0 && free < need {
		return Speed{}, fmt.Errorf("not enough free space: the test needs %s", format.USize(need))
	}
	if progress == nil {
		progress = func(string, float64) {}
	}
	p := filepath.Join(root, SpeedFile)
	defer os.Remove(p)
	sp := Speed{SizeMB: sizeMB}
	buf := alignedBuf(chunk)
	rand.New(rand.NewSource(time.Now().UnixNano())).Read(buf) // not zeros: some disks compress those
	n := sizeMB / 4

	// Write.
	f, direct, err := openDirect(p, true)
	if err != nil {
		return sp, fmt.Errorf("can't write to the drive: %w", err)
	}
	sp.Direct = direct
	start := time.Now()
	for i := 0; i < n; i++ {
		buf[0], buf[1] = byte(i), byte(i>>8)
		if _, err := f.Write(buf); err != nil {
			f.Close()
			return sp, fmt.Errorf("writing failed after %d MB: %w", i*4, err)
		}
		progress("write", float64(i+1)/float64(n))
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return sp, fmt.Errorf("the drive didn't confirm the write: %w", err)
	}
	f.Close()
	sp.WriteMBs = float64(sizeMB) / time.Since(start).Seconds()

	// Read it back.
	if !direct {
		dropCache(p)
	}
	f, rdirect, err := openDirect(p, false)
	if err != nil {
		return sp, err
	}
	sp.Direct = sp.Direct && rdirect
	start = time.Now()
	read := 0
	for {
		m, err := io.ReadFull(f, buf)
		read += m
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			f.Close()
			return sp, fmt.Errorf("reading failed after %d MB: %w", read>>20, err)
		}
		progress("read", float64(read)/float64(sizeMB<<20))
	}
	sp.ReadMBs = float64(read>>20) / time.Since(start).Seconds()
	if read != sizeMB<<20 {
		f.Close()
		return sp, errors.New("read back less than was written – the drive lost data")
	}

	// Random 4 KB reads, as when opening many small files.
	small := alignedBuf(align)
	rnd := rand.New(rand.NewSource(1))
	blocks := int64(sizeMB<<20) / align
	start = time.Now()
	ops := 0
	for time.Since(start) < 3*time.Second && ops < 200000 {
		if _, err := f.ReadAt(small, rnd.Int63n(blocks)*align); err != nil && err != io.EOF {
			break
		}
		ops++
		if ops%64 == 0 {
			progress("random", time.Since(start).Seconds()/3)
		}
	}
	f.Close()
	if el := time.Since(start).Seconds(); el > 0 && ops > 0 {
		sp.RandomIOPS = float64(ops) / el
	}
	if !sp.Direct {
		sp.Note = "the system's cache could not be bypassed on this file system, so the read speed may be too high"
		if sizeMB < 1024 {
			sp.Note += " – a 1 GB or 4 GB test is closer to the truth"
		}
	}
	progress("done", 1)
	return sp, nil
}

// Judge says what a speed test means.
func Judge(sp Speed) Item {
	it := Item{ID: "speed", Name: "Speed", Level: OK,
		Text: fmt.Sprintf("write %.0f MB/s, read %.0f MB/s", sp.WriteMBs, sp.ReadMBs)}
	if sp.RandomIOPS > 0 {
		it.Text += fmt.Sprintf(", %.0f small reads/s", sp.RandomIOPS)
	}
	slow := sp.WriteMBs
	if sp.ReadMBs < slow {
		slow = sp.ReadMBs
	}
	switch {
	case slow < 5:
		it.Level, it.Text = Warn, it.Text+" – very slow: a failing drive, a USB 1/2 port, or a cheap memory card"
	case slow < 25:
		it.Level, it.Text = Info, it.Text+" – USB 2 speed or a slow card/stick"
	}
	return it
}
