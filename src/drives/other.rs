//! Other systems: no drive list yet.

use std::path::Path;

use anyhow::Result;

use super::Volume;

pub const CASE_INSENSITIVE: bool = false;

pub fn list_volumes() -> Result<Vec<Volume>> {
    Ok(Vec::new())
}

pub fn hide_file(_: &Path) {}

pub fn hostname() -> String {
    std::env::var("HOSTNAME").unwrap_or_default()
}
