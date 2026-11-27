package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"strings"
)

// Full returns the picture at full quality, scaled down to at most maxPx on
// its long side (0 = original size) and turned upright. JPEG, PNG and GIF
// files are decoded themselves; RAW files give their largest embedded
// preview, which is usually the full size or close to it.
func Full(path, ext string, maxPx int) (*image.RGBA, Meta, error) {
	ext = strings.ToLower(ext)
	switch ext {
	case "jpg", "jpeg", "jpe", "png", "gif":
		f, err := os.Open(path)
		if err != nil {
			return nil, Meta{}, err
		}
		defer f.Close()
		st, _ := f.Stat()
		meta, _ := readMeta(f, st.Size())
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, meta, err
		}
		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return nil, meta, err
		}
		if cfg.Width*cfg.Height > MaxDecodePixels {
			return nil, meta, errors.New("image too large")
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, meta, err
		}
		img, _, err := image.Decode(f)
		if err != nil {
			return nil, meta, err
		}
		long := maxPx
		if long <= 0 {
			long = cfg.Width
			if cfg.Height > long {
				long = cfg.Height
			}
		}
		return Orient(Resize(img, long), meta.Orientation), meta, nil
	}
	if maxPx <= 0 {
		maxPx = 1 << 20 // the largest preview there is
	}
	return Preview(path, ext, maxPx)
}

// ExportExif returns the EXIF block (APP1 payload, starting with
// "Exif\0\0") of a JPEG file, made safe to publish: the GPS location is
// removed (unless keepGPS), the orientation is set to "upright" because the
// exported pixels are already turned, and the embedded thumbnail (which
// would still show the original) is dropped. It returns nil if the file has
// no EXIF.
func ExportExif(path string, keepGPS bool) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var hdr [2]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil || hdr != [2]byte{0xFF, 0xD8} {
		return nil, nil // not a JPEG
	}
	for {
		var m [4]byte
		if _, err := io.ReadFull(f, m[:]); err != nil {
			return nil, nil
		}
		if m[0] != 0xFF {
			return nil, nil
		}
		n := int(binary.BigEndian.Uint16(m[2:])) - 2
		if n < 0 {
			return nil, nil
		}
		if m[1] == 0xDA || m[1] == 0xD9 {
			return nil, nil // image data: no EXIF before it
		}
		seg := make([]byte, n)
		if _, err := io.ReadFull(f, seg); err != nil {
			return nil, nil
		}
		if m[1] == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			if err := cleanExif(seg[6:], keepGPS); err != nil {
				return nil, nil // unreadable EXIF: leave it out rather than risk leaking
			}
			return seg, nil
		}
	}
}

// cleanExif edits a TIFF structure in place.
func cleanExif(t []byte, keepGPS bool) error {
	if len(t) < 8 {
		return errors.New("short")
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return errors.New("bad byte order")
	}
	ifd0 := int(bo.Uint32(t[4:]))
	if ifd0 < 8 || ifd0+2 > len(t) {
		return errors.New("bad IFD")
	}
	count := int(bo.Uint16(t[ifd0:]))
	end := ifd0 + 2 + count*12
	if end+4 > len(t) {
		return errors.New("bad IFD size")
	}
	for i := 0; i < count; i++ {
		e := ifd0 + 2 + i*12
		tag := bo.Uint16(t[e:])
		switch tag {
		case 0x0112: // Orientation (SHORT, inline)
			bo.PutUint16(t[e+8:], 1)
		case 0x8825: // GPS IFD pointer
			if keepGPS {
				continue
			}
			gps := int(bo.Uint32(t[e+8:]))
			wipeIFD(t, gps, bo)
			// Point the tag at nothing and give it a harmless number so
			// readers skip it.
			bo.PutUint32(t[e+8:], 0)
			bo.PutUint16(t[e:], 0xC6FD) // unused private tag
		}
	}
	// Drop IFD1 (the embedded thumbnail) and wipe the thumbnail bytes, which
	// would otherwise still show the original picture.
	if ifd1 := int(bo.Uint32(t[end:])); ifd1 >= 8 && ifd1+2 <= len(t) {
		n := int(bo.Uint16(t[ifd1:]))
		var thOff, thLen int
		for i := 0; i < n; i++ {
			e := ifd1 + 2 + i*12
			if e+12 > len(t) {
				break
			}
			switch bo.Uint16(t[e:]) {
			case 0x0201:
				thOff = int(bo.Uint32(t[e+8:]))
			case 0x0202:
				thLen = int(bo.Uint32(t[e+8:]))
			}
		}
		if thOff >= 8 && thLen > 0 && thOff+thLen <= len(t) {
			for j := thOff; j < thOff+thLen; j++ {
				t[j] = 0
			}
		}
		wipeIFD(t, ifd1, bo)
	}
	bo.PutUint32(t[end:], 0)
	return nil
}

// wipeIFD zeroes every value of an IFD and the data its entries point to.
func wipeIFD(t []byte, off int, bo binary.ByteOrder) {
	if off < 8 || off+2 > len(t) {
		return
	}
	count := int(bo.Uint16(t[off:]))
	sizes := map[uint16]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8}
	for i := 0; i < count; i++ {
		e := off + 2 + i*12
		if e+12 > len(t) {
			return
		}
		typ := bo.Uint16(t[e+2:])
		n := int(bo.Uint32(t[e+4:]))
		size := sizes[typ] * n
		if size > 4 {
			p := int(bo.Uint32(t[e+8:]))
			if p >= 0 && p+size <= len(t) {
				for j := p; j < p+size; j++ {
					t[j] = 0
				}
			}
		}
		for j := e + 8; j < e+12; j++ {
			t[j] = 0
		}
	}
}
