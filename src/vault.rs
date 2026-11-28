//! Encrypted backup files: AES-256-GCM in 1 MiB chunks, the key made from
//! a password with PBKDF2-HMAC-SHA256 (600 000 rounds). Each chunk carries
//! its number and a last-chunk mark, so chunks can't be dropped, reordered
//! or cut off unnoticed. The same file format as the Go version ("KARTVLT1").

use std::io::{self, Read, Write};

use aes_gcm::aead::{Aead, KeyInit, Payload};
use aes_gcm::{Aes256Gcm, Nonce};
use anyhow::{bail, Result};

const MAGIC: &[u8] = b"KARTVLT1";
const CHUNK: usize = 1 << 20;
const TAG: usize = 16;
/// OWASP's recommendation for PBKDF2-HMAC-SHA256.
pub const ITERATIONS: u32 = 600_000;
pub const WRONG_PASSWORD: &str = "wrong password, or the backup file is damaged";

fn cipher(password: &str, salt: &[u8], iter: u32) -> Aes256Gcm {
    let mut key = [0u8; 32];
    pbkdf2::pbkdf2_hmac::<sha2::Sha256>(password.as_bytes(), salt, iter, &mut key);
    Aes256Gcm::new(&key.into())
}

fn nonce(n: u64) -> [u8; 12] {
    let mut b = [0u8; 12];
    b[4..].copy_from_slice(&n.to_be_bytes());
    b
}

fn aad(n: u64, last: bool) -> [u8; 9] {
    let mut b = [0u8; 9];
    b[..8].copy_from_slice(&n.to_be_bytes());
    b[8] = last as u8;
    b
}

pub struct Writer<W: Write> {
    w: W,
    c: Aes256Gcm,
    buf: Vec<u8>,
    n: u64,
    closed: bool,
}

impl<W: Write> Writer<W> {
    pub fn new(w: W, password: &str) -> Result<Self> {
        Self::with_iterations(w, password, ITERATIONS)
    }

    pub fn with_iterations(mut w: W, password: &str, iter: u32) -> Result<Self> {
        if password.len() < 8 {
            bail!("use a password of at least 8 characters");
        }
        let mut salt = [0u8; 16];
        getrandom::fill(&mut salt).map_err(|e| anyhow::anyhow!("{e}"))?;
        w.write_all(MAGIC)?;
        w.write_all(&salt)?;
        w.write_all(&iter.to_be_bytes())?;
        Ok(Writer { w, c: cipher(password, &salt, iter), buf: Vec::with_capacity(CHUNK), n: 0, closed: false })
    }

    fn flush_chunk(&mut self, last: bool) -> io::Result<()> {
        let sealed = self
            .c
            .encrypt(Nonce::from_slice(&nonce(self.n)), Payload { msg: &self.buf, aad: &aad(self.n, last) })
            .map_err(|_| io::Error::other("encryption failed"))?;
        let mut hdr = (self.buf.len() as u32).to_be_bytes();
        if last {
            hdr[0] |= 0x80; // top bit marks the last chunk (chunks are ≤ 1 MiB)
        }
        self.w.write_all(&hdr)?;
        self.w.write_all(&sealed)?;
        self.n += 1;
        self.buf.clear();
        Ok(())
    }

    /// Writes the last chunk; the file is incomplete without it.
    pub fn finish(mut self) -> io::Result<W> {
        self.closed = true;
        self.flush_chunk(true)?;
        self.w.flush()?;
        Ok(self.w)
    }
}

impl<W: Write> Write for Writer<W> {
    fn write(&mut self, mut p: &[u8]) -> io::Result<usize> {
        if self.closed {
            return Err(io::Error::other("closed"));
        }
        let total = p.len();
        while !p.is_empty() {
            let take = (CHUNK - self.buf.len()).min(p.len());
            self.buf.extend_from_slice(&p[..take]);
            p = &p[take..];
            if self.buf.len() == CHUNK && !p.is_empty() {
                self.flush_chunk(false)?;
            }
        }
        Ok(total)
    }
    fn flush(&mut self) -> io::Result<()> {
        Ok(()) // chunks are written whole; finish() writes the last one
    }
}

pub struct Reader<R: Read> {
    r: R,
    c: Aes256Gcm,
    buf: Vec<u8>,
    pos: usize,
    n: u64,
    done: bool,
}

impl<R: Read> Reader<R> {
    pub fn new(mut r: R, password: &str) -> Result<Self> {
        let mut hdr = [0u8; 8 + 16 + 4];
        if r.read_exact(&mut hdr).is_err() || &hdr[..8] != MAGIC {
            bail!("not a Drive Atlas encrypted backup");
        }
        let iter = u32::from_be_bytes(hdr[24..28].try_into().unwrap());
        if !(1000..=50_000_000).contains(&iter) {
            bail!("not a Drive Atlas encrypted backup");
        }
        let mut v = Reader { r, c: cipher(password, &hdr[8..24], iter), buf: Vec::new(), pos: 0, n: 0, done: false };
        v.next_chunk().map_err(|e| anyhow::anyhow!("{e}"))?;
        Ok(v)
    }

    fn next_chunk(&mut self) -> io::Result<()> {
        let short = || io::Error::new(io::ErrorKind::UnexpectedEof, "the backup file is cut short");
        let mut lb = [0u8; 4];
        self.r.read_exact(&mut lb).map_err(|_| short())?;
        let last = lb[0] & 0x80 != 0;
        lb[0] &= 0x7f;
        let n = u32::from_be_bytes(lb) as usize;
        if n > CHUNK {
            return Err(io::Error::other(WRONG_PASSWORD));
        }
        let mut sealed = vec![0u8; n + TAG];
        self.r.read_exact(&mut sealed).map_err(|_| short())?;
        let plain = self
            .c
            .decrypt(Nonce::from_slice(&nonce(self.n)), Payload { msg: &sealed, aad: &aad(self.n, last) })
            .map_err(|_| io::Error::other(WRONG_PASSWORD))?;
        self.n += 1;
        self.buf = plain;
        self.pos = 0;
        self.done = last;
        Ok(())
    }
}

impl<R: Read> Read for Reader<R> {
    fn read(&mut self, p: &mut [u8]) -> io::Result<usize> {
        while self.pos == self.buf.len() {
            if self.done {
                return Ok(0);
            }
            self.next_chunk()?;
        }
        let n = (self.buf.len() - self.pos).min(p.len());
        p[..n].copy_from_slice(&self.buf[self.pos..self.pos + n]);
        self.pos += n;
        Ok(n)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn round_trip_and_tampering() {
        let data: Vec<u8> = (0..(CHUNK * 2 + 123)).map(|i| (i * 7) as u8).collect();
        let mut w = Writer::with_iterations(Vec::new(), "correct horse", 1000).unwrap();
        w.write_all(&data).unwrap();
        let file = w.finish().unwrap();
        let mut back = Vec::new();
        Reader::new(&file[..], "correct horse").unwrap().read_to_end(&mut back).unwrap();
        assert_eq!(back, data);
        assert!(Reader::new(&file[..], "wrong password").is_err());
        let cut = &file[..file.len() - 100];
        assert!(Reader::new(cut, "correct horse").unwrap().read_to_end(&mut Vec::new()).is_err(), "a cut-off file is noticed");
        assert!(Writer::new(Vec::new(), "short").is_err());
    }

    #[test]
    fn reads_go_files() {
        // Made by the Go version: vault.NewWriter(f, "correct horse battery") with "hello from Go\n".
        if let Ok(b) = std::fs::read("/tmp/go-vault.bin") {
            let mut s = String::new();
            Reader::new(&b[..], "correct horse battery").unwrap().read_to_string(&mut s).unwrap();
            assert_eq!(s, "hello from Go\n");
        }
    }
}
