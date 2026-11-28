//! Human-readable sizes and times, as the Go version shows them.

use chrono::{DateTime, Local};

/// 1536 → "1.5 KB" (powers of 1024, like the Go version).
pub fn size(n: i64) -> String {
    usize_fmt(n.max(0) as u64)
}

pub fn usize_fmt(n: u64) -> String {
    const UNITS: [&str; 6] = ["B", "KB", "MB", "GB", "TB", "PB"];
    if n < 1024 {
        return format!("{n} B");
    }
    let mut v = n as f64;
    let mut i = 0;
    while v >= 1024.0 && i < UNITS.len() - 1 {
        v /= 1024.0;
        i += 1;
    }
    if v >= 100.0 {
        format!("{v:.0} {}", UNITS[i])
    } else {
        format!("{v:.1} {}", UNITS[i])
    }
}

/// 1234567 → "1 234 567".
pub fn int(n: i64) -> String {
    let s = n.abs().to_string();
    let mut out = String::new();
    for (i, c) in s.chars().enumerate() {
        if i > 0 && (s.len() - i) % 3 == 0 {
            out.push(' ');
        }
        out.push(c);
    }
    if n < 0 {
        format!("-{out}")
    } else {
        out
    }
}

/// "just now", "5 minutes ago", "3 days ago", or a date.
pub fn ago(t: Option<DateTime<chrono::FixedOffset>>) -> String {
    let Some(t) = t else { return "never".into() };
    let s = Local::now().signed_duration_since(t).num_seconds();
    let (h, d) = (s / 3600, s / 86_400);
    match s {
        i64::MIN..=59 => "just now".into(),
        60..=3599 => format!("{} min ago", s / 60),
        3600..=86_399 => format!("{} ago", plural(h, "hour")),
        86_400..=2_591_999 => format!("{} ago", plural(d, "day")),
        2_592_000..=31_535_999 => format!("{} ago", plural(d / 30, "month")),
        _ => format!("{} ago", plural(d / 365, "year")),
    }
}

fn plural(n: i64, w: &str) -> String {
    if n == 1 {
        format!("1 {w}")
    } else {
        format!("{n} {w}s")
    }
}

/// An I/O error worded like Go's ("no such file or directory"), without "(os error 2)".
pub fn io_error(e: &std::io::Error) -> String {
    let s = e.to_string();
    let s = s.split(" (os error").next().unwrap_or(&s);
    let mut c = s.chars();
    match c.next() {
        Some(f) => f.to_lowercase().collect::<String>() + c.as_str(),
        None => String::new(),
    }
}

#[cfg(test)]
mod tests {
    #[test]
    fn sizes() {
        assert_eq!(super::size(512), "512 B");
        assert_eq!(super::size(1536), "1.5 KB");
        assert_eq!(super::int(30746), "30 746");
    }
}
