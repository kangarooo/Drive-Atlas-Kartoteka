//! Helper programs run without flashing a console window on Windows
//! (smartctl, PowerShell, opening files) – the Go version's hidecmd.

use std::process::Command;

/// A Command that opens no console window on Windows.
pub fn command(program: &str) -> Command {
    #[allow(unused_mut)]
    let mut c = Command::new(program);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        c.creation_flags(CREATE_NO_WINDOW);
    }
    c
}
