package media

import (
	"image"
	"math/bits"
	"strconv"
)

// Fingerprint returns a 64-bit visual fingerprint of a picture (a
// "difference hash"): the picture is shrunk to 9×8 grey pixels and each bit
// says whether a pixel is brighter than its right neighbour. Resized,
// re-exported or slightly edited copies of a photo get fingerprints that
// differ in only a few bits.
func Fingerprint(img image.Image) uint64 {
	small := ResizeTo(img, 9, 8)
	var h uint64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if grey(small, x, y) > grey(small, x+1, y) {
				h |= 1 << uint(y*8+x)
			}
		}
	}
	return h
}

func grey(img *image.RGBA, x, y int) int {
	i := img.PixOffset(x, y)
	p := img.Pix[i : i+3 : i+3]
	return 299*int(p[0]) + 587*int(p[1]) + 114*int(p[2])
}

// FormatFingerprint writes a fingerprint as 16 hex digits.
func FormatFingerprint(h uint64) string {
	s := strconv.FormatUint(h, 16)
	for len(s) < 16 {
		s = "0" + s
	}
	return s
}

// ParseFingerprint reads a fingerprint written by FormatFingerprint.
func ParseFingerprint(s string) (uint64, bool) {
	h, err := strconv.ParseUint(s, 16, 64)
	return h, err == nil && len(s) == 16
}

// Distance is the number of differing bits between two fingerprints
// (0 = same picture, up to about 10 = very likely the same photo).
func Distance(a, b uint64) int { return bits.OnesCount64(a ^ b) }
