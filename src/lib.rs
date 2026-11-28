//! Drive Atlas – a card index for all your drives.
//!
//! This is the Rust version. It reads and writes the same catalog as the Go
//! version (drives.json, files/<id>.jsonl.gz, favorites.json, the
//! `.drive-atlas-id` marker), so both can be used on the same drives.

pub mod catalog;
pub mod cull;
pub mod diff;
pub mod drives;
pub mod dupes;
pub mod folderstore;
pub mod format;
pub mod gotime;
pub mod hash;
pub mod lrcat;
pub mod media;
pub mod ops;
pub mod organize;
pub mod query;
pub mod scan;
pub mod similar;
pub mod tidy;
pub mod versions;
pub mod xmp;
