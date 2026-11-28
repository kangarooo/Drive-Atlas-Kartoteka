//! Times as the Go version writes them in JSON (RFC 3339 with the local
//! offset; the zero time is "0001-01-01T00:00:00Z").

use chrono::{DateTime, FixedOffset, Local, TimeZone, Timelike, Utc};
use serde::{Deserialize, Deserializer, Serialize, Serializer};

/// A point in time, or none (Go's zero time).
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, PartialOrd, Ord)]
pub struct GoTime(pub Option<DateTime<FixedOffset>>);

const ZERO: &str = "0001-01-01T00:00:00Z";

impl GoTime {
    pub fn now() -> Self {
        let now = Local::now();
        GoTime(Some(now.with_timezone(now.offset())))
    }
    /// "2006-01-02 15:04" in local time (empty for the zero time).
    pub fn local_short(&self) -> String {
        self.0.map(|t| t.with_timezone(&chrono::Local).format("%Y-%m-%d %H:%M").to_string()).unwrap_or_default()
    }
    pub fn is_zero(&self) -> bool {
        self.0.is_none()
    }
    pub fn unix(&self) -> i64 {
        self.0.map(|t| t.timestamp()).unwrap_or(0)
    }
    pub fn from_unix(secs: i64) -> Self {
        if secs == 0 {
            return GoTime(None);
        }
        GoTime(Local.timestamp_opt(secs, 0).single().map(|t| t.fixed_offset()))
    }
    /// A file time, in local time with nanoseconds.
    pub fn from_system(t: std::time::SystemTime) -> Self {
        let dt: DateTime<Local> = t.into();
        GoTime(Some(dt.fixed_offset()))
    }
    pub fn utc(&self) -> Option<DateTime<Utc>> {
        self.0.map(|t| t.with_timezone(&Utc))
    }
}

/// Go's RFC3339Nano: fraction without trailing zeros, "Z" for UTC.
fn go_rfc3339(t: &DateTime<FixedOffset>) -> String {
    let mut out = t.format("%Y-%m-%dT%H:%M:%S").to_string();
    let ns = t.nanosecond() % 1_000_000_000;
    if ns != 0 {
        out += format!(".{ns:09}").trim_end_matches('0');
    }
    let off = t.offset().local_minus_utc();
    if off == 0 {
        out.push('Z');
    } else {
        let sign = if off < 0 { '-' } else { '+' };
        let a = off.abs();
        out += &format!("{sign}{:02}:{:02}", a / 3600, a % 3600 / 60);
    }
    out
}

impl Serialize for GoTime {
    fn serialize<S: Serializer>(&self, s: S) -> Result<S::Ok, S::Error> {
        match self.0 {
            None => s.serialize_str(ZERO),
            Some(t) => s.serialize_str(&go_rfc3339(&t)),
        }
    }
}

impl<'de> Deserialize<'de> for GoTime {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        let s = Option::<String>::deserialize(d)?.unwrap_or_default();
        if s.is_empty() || s.starts_with("0001-01-01") {
            return Ok(GoTime(None));
        }
        DateTime::parse_from_rfc3339(&s).map(|t| GoTime(Some(t))).map_err(serde::de::Error::custom)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn round_trip() {
        for s in ["2026-11-27T22:45:13.62396456+02:00", "2024-06-01T10:00:00Z"] {
            let t: GoTime = serde_json::from_str(&format!("\"{s}\"")).unwrap();
            assert_eq!(serde_json::to_string(&t).unwrap(), format!("\"{s}\""));
        }
        let z: GoTime = serde_json::from_str("\"0001-01-01T00:00:00Z\"").unwrap();
        assert!(z.is_zero());
        assert_eq!(serde_json::to_string(&z).unwrap(), "\"0001-01-01T00:00:00Z\"");
    }
}
