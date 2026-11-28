//! Keeping files safe: card offloads to two drives, which shoots exist on
//! one drive only, drive warnings, and everything before reinstalling a
//! computer – backups (folder, tar, compressed, encrypted), restores,
//! installed programs and their settings, system settings, disk images.

pub mod appsreport;
pub mod archive;
pub mod image;
pub mod kb;
pub mod offload;
pub mod places;
pub mod reinstall;
pub mod status;
pub mod sysconfig;

pub const NOTHING_TO_SAVE: &str =
    "nothing to save: other drives already have all these files (choose “all my files” to save everything anyway)";

#[cfg(test)]
mod tests;
