//! Content hashes, identical to the Go version's, so duplicates are found
//! across catalogs made by either.

use std::fs::File;
use std::io::{Read, Seek, SeekFrom};
use std::path::Path;

use sha2::{Digest, Sha256};

const QUICK_CHUNK: u64 = 64 * 1024;

/// Hash of the size and the first and last 64 KiB: "q" + 24 hex digits.
pub fn quick_hash(path: &Path, size: u64) -> std::io::Result<String> {
    let mut f = File::open(path)?;
    let mut h = Sha256::new();
    h.update(size.to_le_bytes());
    let mut buf = vec![0u8; QUICK_CHUNK as usize];
    let n = read_full(&mut f, &mut buf)?;
    h.update(&buf[..n]);
    if size > 2 * QUICK_CHUNK {
        f.seek(SeekFrom::Start(size - QUICK_CHUNK))?;
        let n = read_full(&mut f, &mut buf)?;
        h.update(&buf[..n]);
    } else if size > QUICK_CHUNK {
        let mut rest = Vec::new();
        f.read_to_end(&mut rest)?;
        h.update(&rest);
    }
    Ok(format!("q{}", hex::encode(&h.finalize()[..12])))
}

/// SHA-256 of the whole file, hex.
pub fn full_hash(path: &Path) -> std::io::Result<String> {
    let mut f = File::open(path)?;
    let mut h = Sha256::new();
    let mut buf = vec![0u8; 1 << 20];
    loop {
        let n = f.read(&mut buf)?;
        if n == 0 {
            break;
        }
        h.update(&buf[..n]);
    }
    Ok(hex::encode(h.finalize()))
}

pub(crate) fn sha1(b: &[u8]) -> [u8; 20] {
    use sha1::Digest as _;
    sha1::Sha1::digest(b).into()
}

fn read_full(f: &mut File, buf: &mut [u8]) -> std::io::Result<usize> {
    let mut n = 0;
    while n < buf.len() {
        match f.read(&mut buf[n..])? {
            0 => break,
            k => n += k,
        }
    }
    Ok(n)
}
