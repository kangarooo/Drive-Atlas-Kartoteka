//! A tiny HTTP/1.1 client for plain-http services on this computer (Ollama).
//! Pages on the internet are reached through other programs (rclone, curl).

use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpStream, ToSocketAddrs};
use std::path::Path;
use std::time::Duration;

use anyhow::{anyhow, bail, Context, Result};

pub struct Response {
    pub status: u16,
    pub body: Vec<u8>,
}

/// GET or POST `url` ("http://host:port/path") with an optional JSON body.
pub fn request(method: &str, url: &str, json: Option<&[u8]>, timeout: Duration) -> Result<Response> {
    let rest = url.strip_prefix("http://").ok_or_else(|| anyhow!("only http:// addresses are supported here: {url}"))?;
    let (host, path) = match rest.find('/') {
        Some(i) => (&rest[..i], &rest[i..]),
        None => (rest, "/"),
    };
    let addr_s = if host.contains(':') && !host.ends_with(']') { host.to_string() } else { format!("{host}:80") };
    let addr = addr_s.to_socket_addrs()?.next().ok_or_else(|| anyhow!("can't resolve {host}"))?;
    let mut s = TcpStream::connect_timeout(&addr, timeout.min(Duration::from_secs(5))).with_context(|| format!("connecting to {host}"))?;
    s.set_read_timeout(Some(timeout))?;
    s.set_write_timeout(Some(timeout))?;
    let mut head = format!("{method} {path} HTTP/1.1\r\nHost: {host}\r\nConnection: close\r\nUser-Agent: drive-atlas\r\n");
    if let Some(b) = json {
        head += &format!("Content-Type: application/json\r\nContent-Length: {}\r\n", b.len());
    }
    head += "\r\n";
    s.write_all(head.as_bytes())?;
    if let Some(b) = json {
        s.write_all(b)?;
    }
    let mut r = BufReader::new(s);
    let mut line = String::new();
    r.read_line(&mut line)?;
    let status: u16 = line.split_whitespace().nth(1).and_then(|c| c.parse().ok()).ok_or_else(|| anyhow!("bad reply from {host}"))?;
    let (mut len, mut chunked) = (None, false);
    loop {
        line.clear();
        r.read_line(&mut line)?;
        let l = line.trim_end();
        if l.is_empty() {
            break;
        }
        if let Some((k, v)) = l.split_once(':') {
            match k.trim().to_ascii_lowercase().as_str() {
                "content-length" => len = v.trim().parse::<usize>().ok(),
                "transfer-encoding" => chunked = v.to_ascii_lowercase().contains("chunked"),
                _ => {}
            }
        }
    }
    let mut body = Vec::new();
    if chunked {
        loop {
            line.clear();
            r.read_line(&mut line)?;
            let n = usize::from_str_radix(line.trim().split(';').next().unwrap_or("0"), 16).unwrap_or(0);
            if n == 0 {
                break;
            }
            let mut c = vec![0; n];
            r.read_exact(&mut c)?;
            body.extend(c);
            line.clear();
            r.read_line(&mut line)?;
        }
    } else if let Some(n) = len {
        body.resize(n, 0);
        r.read_exact(&mut body)?;
    } else {
        r.read_to_end(&mut body)?;
    }
    if status >= 500 && body.is_empty() {
        bail!("{host} answered {status}");
    }
    Ok(Response { status, body })
}

/// What to send.
pub enum Body<'a> {
    None,
    Bytes(&'a [u8]),
    File(&'a Path),
}

/// An HTTPS request through the system's curl (Windows 10+, macOS and Linux
/// have it). The user and password go to curl on stdin, never on its command
/// line, so other programs can't read them in the process list.
pub fn curl(
    method: &str,
    url: &str,
    auth: Option<(&str, &str)>,
    headers: &[(&str, &str)],
    body: Body,
    timeout: Duration,
) -> Result<Response> {
    let quote = |s: &str| format!("\"{}\"", s.replace('\\', "\\\\").replace('"', "\\\""));
    let mut cfg =
        format!("url = {}\nrequest = {}\nsilent\nshow-error\nmax-time = {}\n", quote(url), quote(method), timeout.as_secs().max(1));
    if let Some((u, p)) = auth {
        cfg += &format!("user = {}\n", quote(&format!("{u}:{p}")));
    }
    for (k, v) in headers {
        cfg += &format!("header = {}\n", quote(&format!("{k}: {v}")));
    }
    let tmp;
    match body {
        Body::None => {}
        Body::Bytes(b) => {
            tmp = tempfile_in_temp(b)?;
            cfg += &format!("data-binary = {}\n", quote(&format!("@{}", tmp.display())));
        }
        Body::File(p) => cfg += &format!("data-binary = {}\n", quote(&format!("@{}", p.display()))),
    }
    cfg += "write-out = \"\\n%{http_code}\"\n";
    let mut child = crate::hidecmd::command("curl")
        .args(["--config", "-"])
        .stdin(std::process::Stdio::piped())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped())
        .spawn()
        .map_err(|_| anyhow!("curl is needed to reach {url} and wasn't found"))?;
    child.stdin.take().unwrap().write_all(cfg.as_bytes())?;
    let out = child.wait_with_output()?;
    if let Body::Bytes(_) = body {
        let _ = std::fs::remove_file(std::env::temp_dir().join(format!("drive-atlas-body-{}", std::process::id())));
    }
    if !out.status.success() && out.stdout.is_empty() {
        bail!("{}", String::from_utf8_lossy(&out.stderr).trim());
    }
    let mut stdout = out.stdout;
    let nl = stdout.iter().rposition(|&c| c == b'\n').unwrap_or(0);
    let status = String::from_utf8_lossy(&stdout[nl..]).trim().parse::<u16>().unwrap_or(0);
    stdout.truncate(nl);
    if status == 0 {
        bail!("no answer from {url}: {}", String::from_utf8_lossy(&out.stderr).trim());
    }
    Ok(Response { status, body: stdout })
}

fn tempfile_in_temp(b: &[u8]) -> Result<std::path::PathBuf> {
    let p = std::env::temp_dir().join(format!("drive-atlas-body-{}", std::process::id()));
    std::fs::write(&p, b)?;
    Ok(p)
}
