//! Star ratings, colour labels and keywords in XMP sidecar files, the way
//! Lightroom, Capture One, darktable and Bridge read them. Only those three
//! things are touched; everything else in a sidecar is kept as it was.

use std::path::{Path, PathBuf};
use std::sync::LazyLock;

use anyhow::{bail, Result};
use regex::Regex;

#[derive(Clone, Debug, Default, PartialEq)]
pub struct Meta {
    /// 0 none, 1–5 stars, -1 rejected.
    pub rating: i32,
    /// Colour label: Red, Yellow, Green, Blue, Purple.
    pub label: String,
    /// dc:subject; None leaves the keywords as they are.
    pub keywords: Option<Vec<String>>,
}

pub const LABELS: &[&str] = &["Red", "Yellow", "Green", "Blue", "Purple"];

/// photo.CR3 → photo.CR3.xmp if that exists, else photo.xmp (or .XMP).
pub fn sidecar_path(photo: &Path) -> PathBuf {
    let long = PathBuf::from(format!("{}.xmp", photo.display()));
    if long.exists() {
        return long;
    }
    for ext in ["xmp", "XMP"] {
        let p = photo.with_extension(ext);
        if p.exists() {
            return p;
        }
    }
    photo.with_extension("xmp")
}

fn re(s: &str) -> Regex {
    Regex::new(s).unwrap()
}

static RATING_ATTR: LazyLock<Regex> = LazyLock::new(|| re(r#"xmp:Rating\s*=\s*"(-?\d+)""#));
static RATING_ELEM: LazyLock<Regex> = LazyLock::new(|| re(r"<xmp:Rating>\s*(-?\d+)\s*</xmp:Rating>"));
static LABEL_ATTR: LazyLock<Regex> = LazyLock::new(|| re(r#"xmp:Label\s*=\s*"([^"]*)""#));
static LABEL_ELEM: LazyLock<Regex> = LazyLock::new(|| re(r"<xmp:Label>([^<]*)</xmp:Label>"));
static SUBJECT: LazyLock<Regex> = LazyLock::new(|| re(r"(?s)<dc:subject>\s*<rdf:Bag>(.*?)</rdf:Bag>\s*</dc:subject>"));
static SUBJECT_EMPTY: LazyLock<Regex> = LazyLock::new(|| re(r"(?s)<dc:subject>\s*<rdf:Bag\s*/>\s*</dc:subject>"));
static LI: LazyLock<Regex> = LazyLock::new(|| re(r"(?s)<rdf:li>(.*?)</rdf:li>"));
static DESC_OPEN: LazyLock<Regex> = LazyLock::new(|| re(r"(?s)<rdf:Description\b([^>]*?)(/?)>"));
static SPACES: LazyLock<Regex> = LazyLock::new(|| re(r"[ \t]+\n"));

pub fn unescape(s: &str) -> String {
    if !s.contains('&') {
        return s.to_string();
    }
    let mut out = String::new();
    let mut rest = s;
    while let Some(i) = rest.find('&') {
        out += &rest[..i];
        rest = &rest[i..];
        let Some(end) = rest[..rest.len().min(12)].find(';') else {
            out.push('&');
            rest = &rest[1..];
            continue;
        };
        let ent = &rest[1..end];
        let c = match ent {
            "amp" => Some('&'),
            "lt" => Some('<'),
            "gt" => Some('>'),
            "quot" => Some('"'),
            "apos" => Some('\''),
            "nbsp" => Some('\u{a0}'),
            _ if ent.starts_with("#x") || ent.starts_with("#X") => u32::from_str_radix(&ent[2..], 16).ok().and_then(char::from_u32),
            _ if ent.starts_with('#') => ent[1..].parse().ok().and_then(char::from_u32),
            _ => None,
        };
        match c {
            Some(c) => {
                out.push(c);
                rest = &rest[end + 1..];
            }
            None => {
                out.push('&');
                rest = &rest[1..];
            }
        }
    }
    out + rest
}

/// Like Go's html.EscapeString.
pub fn escape(s: &str) -> String {
    let mut o = String::with_capacity(s.len());
    for c in s.chars() {
        match c {
            '&' => o += "&amp;",
            '\'' => o += "&#39;",
            '<' => o += "&lt;",
            '>' => o += "&gt;",
            '"' => o += "&#34;",
            c => o.push(c),
        }
    }
    o
}

fn first_match(s: &str, res: &[&Regex]) -> Option<String> {
    res.iter().find_map(|r| r.captures(s).map(|c| c[1].to_string()))
}

pub fn parse(s: &str) -> Meta {
    let mut m = Meta {
        rating: first_match(s, &[&RATING_ATTR, &RATING_ELEM]).and_then(|r| r.parse().ok()).unwrap_or(0),
        label: unescape(&first_match(s, &[&LABEL_ATTR, &LABEL_ELEM]).unwrap_or_default()),
        keywords: None,
    };
    if let Some(c) = SUBJECT.captures(s) {
        let ks: Vec<String> = LI.captures_iter(&c[1]).map(|l| unescape(&l[1]).trim().to_string()).filter(|k| !k.is_empty()).collect();
        if !ks.is_empty() {
            m.keywords = Some(ks);
        }
    }
    m
}

/// The sidecar's rating, label and keywords (nothing if there is no sidecar).
pub fn read(photo: &Path) -> Result<Meta> {
    match std::fs::read(sidecar_path(photo)) {
        Ok(b) => Ok(parse(&String::from_utf8_lossy(&b))),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(Meta::default()),
        Err(e) => Err(e.into()),
    }
}

const TEMPLATE: &str = "<?xpacket begin=\"\u{feff}\" id=\"W5M0MpCehiHzreSzNTczkc9d\"?>
<x:xmpmeta xmlns:x=\"adobe:ns:meta/\" x:xmptk=\"Drive Atlas\">
 <rdf:RDF xmlns:rdf=\"http://www.w3.org/1999/02/22-rdf-syntax-ns#\">
  <rdf:Description rdf:about=\"\"
    xmlns:xmp=\"http://ns.adobe.com/xap/1.0/\"
    xmlns:dc=\"http://purl.org/dc/elements/1.1/\">
  </rdf:Description>
 </rdf:RDF>
</x:xmpmeta>
<?xpacket end=\"w\"?>
";

fn tidy_attrs(a: &str) -> String {
    let mut a = SPACES.replace_all(a, "\n").into_owned();
    while a.contains("\n\n") {
        a = a.replace("\n\n", "\n");
    }
    a.trim_end_matches([' ', '\n']).to_string()
}

/// Sets rating, label (and keywords, when given) in sidecar text.
pub fn update(s: &str, m: &Meta) -> Result<String> {
    let mut s = if s.trim().is_empty() { TEMPLATE.to_string() } else { s.to_string() };
    if !DESC_OPEN.is_match(&s) {
        bail!("the sidecar has no rdf:Description; not changing it");
    }
    for r in [&*RATING_ATTR, &*RATING_ELEM, &*LABEL_ATTR, &*LABEL_ELEM] {
        s = r.replace_all(&s, "").into_owned();
    }
    let c = DESC_OPEN.captures(&s).unwrap();
    let (whole, mut attrs, self_closing) = (c.get(0).unwrap(), c[1].to_string(), &c[2] == "/");
    if !attrs.contains("xmlns:xmp=") {
        attrs += "\n    xmlns:xmp=\"http://ns.adobe.com/xap/1.0/\"";
    }
    if m.keywords.is_some() && !attrs.contains("xmlns:dc=") && !s.contains("xmlns:dc=") {
        attrs += "\n    xmlns:dc=\"http://purl.org/dc/elements/1.1/\"";
    }
    if m.rating != 0 {
        attrs += &format!("\n    xmp:Rating=\"{}\"", m.rating);
    }
    if !m.label.is_empty() {
        attrs += &format!("\n    xmp:Label=\"{}\"", escape(&m.label));
    }
    let open = format!("<rdf:Description{}>", tidy_attrs(&attrs));
    let mut rest = s[whole.end()..].to_string();
    if self_closing {
        rest = format!("\n  </rdf:Description>{rest}");
    }
    s = format!("{}{open}{rest}", &s[..whole.start()]);
    if let Some(ks) = &m.keywords {
        let mut bag = String::from("<dc:subject>\n    <rdf:Bag>\n");
        for k in ks {
            bag += &format!("     <rdf:li>{}</rdf:li>\n", escape(k));
        }
        bag += "    </rdf:Bag>\n   </dc:subject>";
        if SUBJECT.is_match(&s) {
            s = SUBJECT.replace_all(&s, regex::NoExpand(&bag)).into_owned();
        } else if SUBJECT_EMPTY.is_match(&s) {
            s = SUBJECT_EMPTY.replace_all(&s, regex::NoExpand(&bag)).into_owned();
        } else {
            let i = s.find(&open).unwrap() + open.len();
            s = format!("{}\n   {bag}{}", &s[..i], &s[i..]);
        }
    }
    Ok(s)
}

/// Writes the sidecar next to a photo; returns its path and the old text (for undo).
pub fn write(photo: &Path, m: &Meta) -> Result<(PathBuf, String)> {
    let p = sidecar_path(photo);
    let old = match std::fs::read(&p) {
        Ok(b) => String::from_utf8_lossy(&b).into_owned(),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => String::new(),
        Err(e) => return Err(e.into()),
    };
    let s = update(&old, m)?;
    let tmp = PathBuf::from(format!("{}.drive-atlas-part", p.display()));
    std::fs::write(&tmp, s)?;
    if let Err(e) = std::fs::rename(&tmp, &p) {
        let _ = std::fs::remove_file(&tmp);
        return Err(e.into());
    }
    Ok((p, old))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn round_trip_keeps_other_data() {
        let lr = r#"<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about="" xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/" xmlns:xmp="http://ns.adobe.com/xap/1.0/"
   crs:Exposure2012="+0.35" xmp:Rating="2" xmp:Label="Red"/>
 </rdf:RDF></x:xmpmeta>"#;
        assert_eq!(parse(lr).rating, 2);
        let m = Meta { rating: 5, label: "Green".into(), keywords: Some(vec!["Rīga & co".into()]) };
        let out = update(lr, &m).unwrap();
        assert!(out.contains(r#"crs:Exposure2012="+0.35""#), "{out}");
        assert_eq!(parse(&out), m);
        let fresh = update("", &Meta { rating: -1, ..Default::default() }).unwrap();
        assert_eq!(parse(&fresh).rating, -1);
    }
}
