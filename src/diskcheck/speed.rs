//! Read and write speed: a test file written and read past the system's
//! cache (O_DIRECT, F_NOCACHE, FILE_FLAG_NO_BUFFERING), then random 4 KB reads.

use std::fs::{File, OpenOptions};
use std::io::{Read, Seek, SeekFrom, Write};
use std::path::Path;
use std::time::Instant;

use anyhow::{anyhow, bail, Result};
use rand::{Rng, SeedableRng};

use super::{item, Item, Speed, INFO, OK, WARN};
use crate::format;

/// 4 MB per write/read.
const CHUNK: usize = 4 << 20;
const ALIGN: usize = 4096;
pub const SPEED_FILE: &str = ".drive-atlas-speedtest.tmp";

/// A buffer whose start is aligned for direct I/O.
struct Aligned {
    v: Vec<u8>,
    off: usize,
    n: usize,
}

impl Aligned {
    fn new(n: usize) -> Self {
        let v = vec![0u8; n + ALIGN];
        let r = v.as_ptr() as usize & (ALIGN - 1);
        let off = if r == 0 { 0 } else { ALIGN - r };
        Aligned { v, off, n }
    }
    fn buf(&mut self) -> &mut [u8] {
        &mut self.v[self.off..self.off + self.n]
    }
}

fn open_direct(p: &Path, write: bool) -> std::io::Result<(File, bool)> {
    let mut o = OpenOptions::new();
    if write {
        o.write(true).create(true).truncate(true);
    } else {
        o.read(true);
    }
    #[cfg(target_os = "linux")]
    {
        use std::os::unix::fs::OpenOptionsExt;
        let mut d = o.clone();
        d.custom_flags(libc::O_DIRECT);
        if let Ok(f) = d.open(p) {
            return Ok((f, true));
        }
        // FUSE file systems (ntfs-3g, exfat-fuse) refuse O_DIRECT.
        o.open(p).map(|f| (f, false))
    }
    #[cfg(target_os = "macos")]
    {
        use std::os::unix::io::AsRawFd;
        let f = o.open(p)?;
        let ok = unsafe { libc::fcntl(f.as_raw_fd(), libc::F_NOCACHE, 1) } == 0;
        Ok((f, ok))
    }
    #[cfg(windows)]
    {
        use std::os::windows::fs::OpenOptionsExt;
        const NO_BUFFERING: u32 = 0x2000_0000;
        const WRITE_THROUGH: u32 = 0x8000_0000;
        let mut d = o.clone();
        d.custom_flags(NO_BUFFERING | WRITE_THROUGH);
        if let Ok(f) = d.open(p) {
            return Ok((f, true));
        }
        o.open(p).map(|f| (f, false))
    }
    #[cfg(not(any(target_os = "linux", target_os = "macos", windows)))]
    {
        o.open(p).map(|f| (f, false))
    }
}

/// Asks the system to forget a file's cached pages (Linux).
fn drop_cache(_p: &Path) {
    #[cfg(target_os = "linux")]
    if let Ok(f) = File::open(_p) {
        use std::os::unix::io::AsRawFd;
        unsafe {
            libc::posix_fadvise(f.as_raw_fd(), 0, 0, libc::POSIX_FADV_DONTNEED);
        }
    }
}

/// Writes and reads `size_mb` MB on the drive (default 256) and measures it.
pub fn speed_test(root: &Path, free: u64, size_mb: u64, progress: &mut dyn FnMut(&str, f64)) -> Result<Speed> {
    let size_mb = if size_mb == 0 { 256 } else { size_mb.div_ceil(4) * 4 };
    let need = (size_mb << 20) + (64 << 20);
    if free > 0 && free < need {
        bail!("not enough free space: the test needs {}", format::usize_fmt(need));
    }
    let p = root.join(SPEED_FILE);
    struct Cleanup<'a>(&'a Path);
    impl Drop for Cleanup<'_> {
        fn drop(&mut self) {
            let _ = std::fs::remove_file(self.0);
        }
    }
    let _cleanup = Cleanup(&p);
    let mut sp = Speed { size_mb, ..Default::default() };
    let mut a = Aligned::new(CHUNK);
    rand::rng().fill(a.buf()); // not zeros: some disks compress those
    let n = size_mb / 4;
    let (mut f, direct) = open_direct(&p, true).map_err(|e| anyhow!("can't write to the drive: {e}"))?;
    sp.direct = direct;
    let start = Instant::now();
    for i in 0..n {
        let b = a.buf();
        (b[0], b[1]) = (i as u8, (i >> 8) as u8);
        f.write_all(a.buf()).map_err(|e| anyhow!("writing failed after {} MB: {e}", i * 4))?;
        progress("write", (i + 1) as f64 / n as f64);
    }
    f.sync_all().map_err(|e| anyhow!("the drive didn't confirm the write: {e}"))?;
    drop(f);
    sp.write_mbs = size_mb as f64 / start.elapsed().as_secs_f64();
    if !direct {
        drop_cache(&p);
    }
    let (mut f, rdirect) = open_direct(&p, false)?;
    sp.direct = sp.direct && rdirect;
    let start = Instant::now();
    let mut read = 0u64;
    loop {
        let mut got = 0;
        let b = a.buf();
        while got < b.len() {
            match f.read(&mut b[got..]) {
                Ok(0) => break,
                Ok(k) => got += k,
                Err(e) => bail!("reading failed after {} MB: {e}", read >> 20),
            }
        }
        read += got as u64;
        if got < CHUNK {
            break;
        }
        progress("read", read as f64 / (size_mb << 20) as f64);
    }
    sp.read_mbs = (read >> 20) as f64 / start.elapsed().as_secs_f64();
    if read != size_mb << 20 {
        bail!("read back less than was written – the drive lost data");
    }
    let mut small = Aligned::new(ALIGN);
    let mut rnd = rand::rngs::StdRng::seed_from_u64(1);
    let blocks = (size_mb << 20) / ALIGN as u64;
    let start = Instant::now();
    let mut ops = 0u64;
    while start.elapsed().as_secs_f64() < 3.0 && ops < 200_000 {
        if f.seek(SeekFrom::Start(rnd.random_range(0..blocks) * ALIGN as u64)).is_err() || f.read(small.buf()).is_err() {
            break;
        }
        ops += 1;
        if ops % 64 == 0 {
            progress("random", start.elapsed().as_secs_f64() / 3.0);
        }
    }
    drop(f);
    let el = start.elapsed().as_secs_f64();
    if el > 0.0 && ops > 0 {
        sp.random_iops = ops as f64 / el;
    }
    if !sp.direct {
        sp.note = "the system's cache could not be bypassed on this file system, so the read speed may be too high".into();
        if size_mb < 1024 {
            sp.note += " – a 1 GB or 4 GB test is closer to the truth";
        }
    }
    progress("done", 1.0);
    Ok(sp)
}

/// Speed in plain words.
pub fn judge(sp: &Speed) -> Item {
    let mut text = format!("write {:.0} MB/s, read {:.0} MB/s", sp.write_mbs, sp.read_mbs);
    if sp.random_iops > 0.0 {
        text += &format!(", {:.0} small reads/s", sp.random_iops);
    }
    let slow = sp.write_mbs.min(sp.read_mbs);
    let level = if slow < 5.0 {
        text += " – very slow: a failing drive, a USB 1/2 port, or a cheap memory card";
        WARN
    } else if slow < 25.0 {
        text += " – USB 2 speed or a slow card/stick";
        INFO
    } else {
        OK
    };
    item("speed", "Speed", level, text)
}
