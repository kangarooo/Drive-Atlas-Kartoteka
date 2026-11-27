// Package media knows about file kinds, photo metadata (EXIF), embedded
// previews in RAW files and thumbnail generation.
package media

import "strings"

// Kind is a coarse file category.
type Kind string

const (
	KindImage   Kind = "image"
	KindRaw     Kind = "raw"
	KindVideo   Kind = "video"
	KindAudio   Kind = "audio"
	KindDoc     Kind = "doc"
	KindArchive Kind = "archive"
	KindOther   Kind = "other"
)

var kinds = map[string]Kind{}

func reg(k Kind, exts string) {
	for _, e := range strings.Fields(exts) {
		kinds[e] = k
	}
}

func init() {
	reg(KindImage, "jpg jpeg jpe png gif webp heic heif avif tif tiff bmp psd psb jxl")
	reg(KindRaw, "cr2 cr3 crw nef nrw arw srf sr2 dng raf orf rw2 pef srw x3f 3fr iiq rwl erf mef mos kdc dcr")
	reg(KindVideo, "mp4 m4v mov avi mkv mts m2ts mxf r3d braw insv 3gp webm wmv mpg mpeg")
	reg(KindAudio, "wav mp3 flac aac m4a ogg opus aif aiff wma")
	reg(KindDoc, "pdf doc docx odt rtf txt md xls xlsx ods csv ppt pptx odp pages numbers key epub html htm")
	reg(KindArchive, "zip rar 7z tar gz tgz bz2 xz zst")
}

// KindOf returns the kind for a lower-case extension without the dot.
func KindOf(ext string) Kind {
	if k, ok := kinds[strings.ToLower(ext)]; ok {
		return k
	}
	return KindOther
}

// IsPhoto reports whether the extension is a still image or RAW file.
func IsPhoto(ext string) bool {
	k := KindOf(ext)
	return k == KindImage || k == KindRaw
}

// Decodable reports whether a thumbnail can be produced for the extension
// with the standard library (directly, or from an embedded JPEG preview).
func Decodable(ext string) bool {
	switch strings.ToLower(ext) {
	case "jpg", "jpeg", "jpe", "png", "gif":
		return true
	}
	return hasTIFFLayout(ext)
}

// hasTIFFLayout: RAW formats built on TIFF that usually carry a JPEG preview.
func hasTIFFLayout(ext string) bool {
	switch strings.ToLower(ext) {
	case "cr2", "nef", "nrw", "arw", "srf", "sr2", "dng", "pef", "srw", "3fr", "iiq", "erf", "mef", "mos", "kdc", "dcr", "tif", "tiff", "rwl", "orf", "rw2":
		return true
	}
	return false
}
