package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif" // register decoders
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"sort"
	"strings"
)

// MaxDecodePixels guards against decoding gigantic images into memory.
const MaxDecodePixels = 120_000_000

// Thumbnail produces a JPEG thumbnail no larger than maxPx on its long side.
// Embedded previews (EXIF thumbnails, RAW previews) are used when they are big
// enough, which is far faster than decoding the full image.
func Thumbnail(path, ext string, maxPx int) ([]byte, Meta, error) {
	b, m, _, err := ThumbnailHash(path, ext, maxPx)
	return b, m, err
}

// ThumbnailHash is Thumbnail that also returns the picture's visual
// fingerprint (see Fingerprint).
func ThumbnailHash(path, ext string, maxPx int) ([]byte, Meta, uint64, error) {
	b, m, h, _, err := ThumbnailInfo(path, ext, maxPx)
	return b, m, h, err
}

// ThumbnailInfo is Thumbnail that also returns the visual fingerprint and
// the colour tags (see ColourTags).
func ThumbnailInfo(path, ext string, maxPx int) ([]byte, Meta, uint64, []string, error) {
	small, meta, err := Preview(path, ext, maxPx)
	if err != nil {
		return nil, meta, 0, nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, small, &jpeg.Options{Quality: 80}); err != nil {
		return nil, meta, 0, nil, err
	}
	return out.Bytes(), meta, Fingerprint(small), ColourTags(small), nil
}

// Preview returns the picture scaled to at most maxPx on its long side and
// turned upright.
func Preview(path, ext string, maxPx int) (*image.RGBA, Meta, error) {
	ext = strings.ToLower(ext)
	f, err := os.Open(path)
	if err != nil {
		return nil, Meta{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, Meta{}, err
	}
	meta, _ := readMeta(f, st.Size())

	var img image.Image
	// 1. Embedded previews, smallest that is big enough first.
	cands := append([]span(nil), meta.previews...)
	sort.Slice(cands, func(i, j int) bool { return cands[i].n < cands[j].n })
	for _, c := range cands {
		if c.n < 2048 || c.n > 12<<20 {
			continue
		}
		buf := make([]byte, c.n)
		if _, err := f.ReadAt(buf, c.off); err != nil {
			continue
		}
		if len(buf) < 2 || buf[0] != 0xFF || buf[1] != 0xD8 {
			continue
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(buf))
		if err != nil || cfg.Width*cfg.Height > MaxDecodePixels {
			continue
		}
		long := cfg.Width
		if cfg.Height > long {
			long = cfg.Height
		}
		if long*10 < maxPx*6 && c != cands[len(cands)-1] { // too small; try a bigger one
			continue
		}
		if im, err := jpeg.Decode(bytes.NewReader(buf)); err == nil {
			img = im
			break
		}
	}
	// 2. Decode the file itself.
	if img == nil {
		switch ext {
		case "jpg", "jpeg", "jpe", "png", "gif":
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return nil, meta, err
			}
			cfg, _, err := image.DecodeConfig(f)
			if err != nil {
				return nil, meta, err
			}
			if cfg.Width*cfg.Height > MaxDecodePixels {
				return nil, meta, fmt.Errorf("image too large (%dx%d)", cfg.Width, cfg.Height)
			}
			if meta.Width == 0 {
				meta.Width, meta.Height = cfg.Width, cfg.Height
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return nil, meta, err
			}
			img, _, err = image.Decode(f)
			if err != nil {
				return nil, meta, err
			}
		default:
			return nil, meta, errors.New("no preview available")
		}
	}
	small := Resize(img, maxPx)
	return Orient(small, meta.Orientation), meta, nil
}

// Resize scales img so its long side is at most maxPx, averaging the source
// pixels under each destination pixel (good quality for big reductions).
func Resize(img image.Image, maxPx int) *image.RGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw == 0 || sh == 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	dw, dh := sw, sh
	if sw > maxPx || sh > maxPx {
		if sw >= sh {
			dw, dh = maxPx, sh*maxPx/sw
		} else {
			dw, dh = sw*maxPx/sh, maxPx
		}
	}
	return ResizeTo(img, dw, dh)
}

// ResizeTo scales img to exactly dw x dh pixels (box filter).
func ResizeTo(img image.Image, dw, dh int) *image.RGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	if sw == 0 || sh == 0 {
		return dst
	}
	get := pixelGetter(img)
	for y := 0; y < dh; y++ {
		sy0 := b.Min.Y + y*sh/dh
		sy1 := b.Min.Y + (y+1)*sh/dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < dw; x++ {
			sx0 := b.Min.X + x*sw/dw
			sx1 := b.Min.X + (x+1)*sw/dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			// Sample at most 4x4 points per block to stay fast on huge images.
			stepX := (sx1 - sx0 + 3) / 4
			stepY := (sy1 - sy0 + 3) / 4
			if stepX < 1 {
				stepX = 1
			}
			if stepY < 1 {
				stepY = 1
			}
			var r, g, bl, n uint32
			for sy := sy0; sy < sy1; sy += stepY {
				for sx := sx0; sx < sx1; sx += stepX {
					cr, cg, cb := get(sx, sy)
					r += uint32(cr)
					g += uint32(cg)
					bl += uint32(cb)
					n++
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i] = uint8(r / n)
			dst.Pix[i+1] = uint8(g / n)
			dst.Pix[i+2] = uint8(bl / n)
			dst.Pix[i+3] = 255
		}
	}
	return dst
}

func pixelGetter(img image.Image) func(x, y int) (uint8, uint8, uint8) {
	switch im := img.(type) {
	case *image.YCbCr:
		return func(x, y int) (uint8, uint8, uint8) {
			yi := im.YOffset(x, y)
			ci := im.COffset(x, y)
			return color.YCbCrToRGB(im.Y[yi], im.Cb[ci], im.Cr[ci])
		}
	case *image.RGBA:
		return func(x, y int) (uint8, uint8, uint8) {
			i := im.PixOffset(x, y)
			return im.Pix[i], im.Pix[i+1], im.Pix[i+2]
		}
	case *image.NRGBA:
		return func(x, y int) (uint8, uint8, uint8) {
			i := im.PixOffset(x, y)
			return im.Pix[i], im.Pix[i+1], im.Pix[i+2]
		}
	case *image.Gray:
		return func(x, y int) (uint8, uint8, uint8) {
			v := im.Pix[im.PixOffset(x, y)]
			return v, v, v
		}
	}
	return func(x, y int) (uint8, uint8, uint8) {
		r, g, b, _ := img.At(x, y).RGBA()
		return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
	}
}

// Orient rotates/flips according to the EXIF orientation tag.
func Orient(src *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.RGBA
	if o >= 5 {
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
	} else {
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			si := src.PixOffset(x, y)
			di := dst.PixOffset(dx, dy)
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}
