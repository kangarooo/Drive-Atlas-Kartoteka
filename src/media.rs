//! File kinds and photo metadata (capture time and camera from EXIF).

use std::path::Path;

use chrono::{Local, NaiveDateTime, TimeZone};

/// A coarse file category, as used by `type:` in searches.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Kind {
    Image,
    Raw,
    Video,
    Audio,
    Doc,
    Archive,
    Other,
}

impl Kind {
    pub fn as_str(self) -> &'static str {
        match self {
            Kind::Image => "image",
            Kind::Raw => "raw",
            Kind::Video => "video",
            Kind::Audio => "audio",
            Kind::Doc => "doc",
            Kind::Archive => "archive",
            Kind::Other => "other",
        }
    }
}

const KINDS: &[(Kind, &str)] = &[
    (Kind::Image, "jpg jpeg jpe png gif webp heic heif avif tif tiff bmp psd psb jxl"),
    (Kind::Raw, "cr2 cr3 crw nef nrw arw srf sr2 dng raf orf rw2 pef srw x3f 3fr iiq rwl erf mef mos kdc dcr"),
    (Kind::Video, "mp4 m4v mov avi mkv mts m2ts mxf r3d braw insv 3gp webm wmv mpg mpeg"),
    (Kind::Audio, "wav mp3 flac aac m4a ogg opus aif aiff wma"),
    (Kind::Doc, "pdf doc docx odt rtf txt md xls xlsx ods csv ppt pptx odp pages numbers key epub html htm"),
    (Kind::Archive, "zip rar 7z tar gz tgz bz2 xz zst"),
];

/// The kind for a lower-case extension without the dot.
pub fn kind_of(ext: &str) -> Kind {
    let ext = ext.to_lowercase();
    for (k, list) in KINDS {
        if list.split(' ').any(|e| e == ext) {
            return *k;
        }
    }
    Kind::Other
}

/// A still image or RAW file.
pub fn is_photo(ext: &str) -> bool {
    matches!(kind_of(ext), Kind::Image | Kind::Raw)
}

/// What EXIF says about a photo.
#[derive(Debug, Default, Clone)]
pub struct Meta {
    /// Capture time, unix seconds (EXIF times are local time).
    pub taken: i64,
    pub make: String,
    pub model: String,
}

impl Meta {
    /// "Make Model" without the maker's name twice ("Canon Canon EOS R5" → "Canon EOS R5").
    pub fn camera(&self) -> String {
        let mk = self.make.trim();
        let md = self.model.trim();
        if let Some(first) = mk.split_whitespace().next() {
            if md.to_lowercase().starts_with(&first.to_lowercase()) {
                return md.to_string();
            }
        }
        format!("{mk} {md}").trim().to_string()
    }
}

/// Reads capture time and camera from a JPEG, HEIC, PNG, WebP or TIFF-based RAW file.
pub fn read_meta(path: &Path) -> Option<Meta> {
    let f = std::fs::File::open(path).ok()?;
    let mut r = std::io::BufReader::new(f);
    let ex = exif::Reader::new().read_from_container(&mut r).ok()?;
    let text = |tag| {
        ex.get_field(tag, exif::In::PRIMARY)
            .map(|f| {
                f.display_value()
                    .to_string()
                    .trim_matches('"')
                    .trim()
                    .to_string()
            })
            .unwrap_or_default()
    };
    let mut m = Meta {
        make: text(exif::Tag::Make),
        model: text(exif::Tag::Model),
        ..Default::default()
    };
    for tag in [
        exif::Tag::DateTimeOriginal,
        exif::Tag::DateTimeDigitized,
        exif::Tag::DateTime,
    ] {
        if let Some(f) = ex.get_field(tag, exif::In::PRIMARY) {
            if let exif::Value::Ascii(ref v) = f.value {
                if let Some(s) = v.first().and_then(|b| std::str::from_utf8(b).ok()) {
                    if let Some(t) = parse_exif_time(s) {
                        m.taken = t;
                        break;
                    }
                }
            }
        }
    }
    Some(m)
}

/// "2024:06:14 18:30:05" (local time) → unix seconds.
pub fn parse_exif_time(s: &str) -> Option<i64> {
    let s = s.get(..19)?;
    let t = NaiveDateTime::parse_from_str(s, "%Y:%m:%d %H:%M:%S").ok()?;
    Local
        .from_local_datetime(&t)
        .earliest()
        .map(|t| t.timestamp())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn kinds() {
        assert_eq!(kind_of("CR3"), Kind::Raw);
        assert_eq!(kind_of("jpg"), Kind::Image);
        assert_eq!(kind_of("xyz"), Kind::Other);
        assert!(is_photo("dng"));
    }

    #[test]
    fn camera_names() {
        let m = Meta {
            make: "Canon".into(),
            model: "Canon EOS R5".into(),
            taken: 0,
        };
        assert_eq!(m.camera(), "Canon EOS R5");
        let m = Meta {
            make: "NIKON CORPORATION".into(),
            model: "Z 6".into(),
            taken: 0,
        };
        assert_eq!(m.camera(), "NIKON CORPORATION Z 6");
        assert!(parse_exif_time("2024:06:14 18:30:05").is_some());
    }
}
