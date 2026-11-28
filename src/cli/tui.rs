//! drive-atlas ui: the terminal browser.
use anyhow::Result;
use atlas::catalog::Store;

pub fn run(st: &Store) -> Result<()> {
    atlas::tui::run(st)
}
