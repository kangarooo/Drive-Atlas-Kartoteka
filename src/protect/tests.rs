use std::collections::HashMap;
use std::path::Path;

use super::archive::*;
use super::image::*;
use super::offload::*;
use super::places::dot_files;
use super::reinstall::*;
use super::status::*;
use crate::catalog::{Drive, Entry, Store};
use crate::gotime::GoTime;

fn write(p: &Path, body: &str) {
    std::fs::create_dir_all(p.parent().unwrap()).unwrap();
    std::fs::write(p, body).unwrap();
}

fn tmp() -> tempfile::TempDir {
    tempfile::tempdir().unwrap()
}

fn drive(id: &str, label: &str) -> Drive {
    Drive { id: id.into(), label: label.into(), ..Default::default() }
}

fn entry(path: &str, size: i64) -> Entry {
    Entry { path: path.into(), size, ..Default::default() }
}

fn read(p: &Path) -> String {
    std::fs::read_to_string(p).unwrap_or_default()
}

#[test]
fn offload_to_two_drives() {
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    let card = tmp();
    let c = card.path();
    write(&c.join("DCIM/100CANON/IMG_1.CR2"), "raw one");
    write(&c.join("DCIM/100CANON/IMG_1.JPG"), "jpg one");
    write(&c.join("DCIM/100CANON/IMG_1.THM"), "thumb");
    write(&c.join("MISC/AUTPRINT.MRK"), "x");
    let (a, b) = (tmp(), tmp());
    st.put_drive(drive("A", "Work")).unwrap();
    st.put_drive(drive("B", "Backup")).unwrap();
    let t = |id: &str, root: &Path, f: &str| Target { drive_id: id.into(), root: root.into(), folder: f.into() };
    let ts = vec![t("A", a.path(), "Imports"), t("B", b.path(), "Imports")];
    let opt = || OffloadOptions { pattern: "{date:YYYY-MM-DD}".into(), ..Default::default() };
    let rep = offload(&st, c, &ts, opt()).unwrap();
    assert!(rep.copied == 2 && rep.failed == 0 && rep.safe_everywhere(), "{rep:?}");
    let day = chrono::Local::now().format("%Y-%m-%d").to_string();
    for root in [a.path(), b.path()] {
        assert_eq!(read(&root.join("Imports").join(&day).join("IMG_1.CR2")), "raw one");
        assert!(!root.join("Imports").join(&day).join("IMG_1.THM").exists(), "camera thumbnails stay on the card");
    }
    assert!(st.entries("B").unwrap().len() >= 3);
    assert!(c.join("DCIM/100CANON/IMG_1.CR2").exists());
    let rep2 = offload(&st, c, &ts, opt()).unwrap();
    assert!(rep2.present == 2 && rep2.copied == 0, "{rep2:?}");
    write(&c.join("DCIM/100CANON/IMG_1.JPG"), "changed!");
    let rep3 = offload(&st, c, &ts, opt()).unwrap();
    assert_eq!(rep3.failed, 1, "{rep3:?}");
    assert_eq!(read(&a.path().join("Imports").join(&day).join("IMG_1.JPG")), "jpg one");
    assert!(!reports(&st).is_empty());
    assert!(offload(&st, c, &[ts[0].clone(), t("A", a.path(), "Other")], OffloadOptions::default()).is_err());
}

#[test]
fn backup_status_works() {
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    st.put_drive(drive("w", "Work")).unwrap();
    st.put_drive(Drive { role: "backup".into(), ..drive("b", "Backup") }).unwrap();
    let (mut w, mut b) = (vec![], vec![]);
    for i in 0..6i64 {
        let n = (b'a' + i as u8) as char;
        w.push(entry(&format!("Smith/{n}.CR2"), 1000 + i));
        b.push(entry(&format!("2024/Smith/{n}.CR2"), 1000 + i));
        w.push(entry(&format!("Jones/{n}.NEF"), 2000 + i));
        w.push(entry(&format!("Lee/{n}.JPG"), 3000 + i));
        if i < 3 {
            b.push(entry(&format!("Lee/{n}.JPG"), 3000 + i));
        }
    }
    st.save_entries("w", w).unwrap();
    st.save_entries("b", b).unwrap();
    let ss = backup_status(&st, &StatusOptions { drive_id: "w".into(), ..Default::default() }).unwrap();
    let got: HashMap<_, _> = ss.iter().map(|s| (s.folder.as_str(), s.only_on.as_str())).collect();
    assert_eq!(got.get("Jones"), Some(&"only here"), "{got:?}");
    assert_eq!(got.get("Lee"), Some(&"partly"), "{got:?}");
    assert!(got.get("Smith").map_or(true, |s| s.is_empty()), "{got:?}");
    let all = backup_status(&st, &StatusOptions { drive_id: "w".into(), all: true, ..Default::default() }).unwrap();
    let s = all.iter().find(|s| s.folder == "Smith").unwrap();
    assert!(s.backup && s.only_on == "backed up", "{s:?}");
}

#[test]
fn health_warnings() {
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    let now = chrono::Utc::now().timestamp();
    let old = now - 3 * 366 * 86400;
    let mk = |id: &str, l: &str, free: u64, seen: i64| Drive {
        capacity: 1000,
        free_bytes: free,
        last_seen: GoTime::from_unix(seen),
        last_scan: GoTime::from_unix(seen),
        ..drive(id, l)
    };
    st.put_drive(mk("f", "Full", 20, now)).unwrap();
    st.put_drive(mk("o", "Old", 500, old)).unwrap();
    st.put_drive(mk("g", "Good", 500, now)).unwrap();
    let online = HashMap::from([("f".to_string(), String::new()), ("g".to_string(), String::new())]);
    let ws = health(&st, &HealthOptions { online, now: Some(GoTime::from_unix(now)), no_smart: true });
    let mut by: HashMap<String, Vec<String>> = HashMap::new();
    for w in ws {
        by.entry(w.label.clone()).or_default().push(format!("{}: {}", w.level, w.text));
    }
    assert!(by.get("Full").is_some_and(|v| v[0].starts_with("bad")), "{by:?}");
    assert!(by.get("Old").is_some_and(|v| v.join(" ").contains("not connected for 3")), "{by:?}");
    assert!(!by.contains_key("Good"), "{by:?}");
}

#[test]
fn reinstall_backup_and_restore() {
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    let homed = tmp();
    let home = homed.path();
    write(&home.join("Documents/thesis.docx"), "only here");
    write(&home.join("Documents/copied.pdf"), "also elsewhere");
    write(&home.join(".cache/big.bin"), "rebuildable");
    write(&home.join(".ssh/id_ed25519"), "key");
    write(&home.join("Secrets/passwords.kdbx"), "vault");
    st.put_drive(Drive { folder: home.to_string_lossy().into(), ..drive("h", "Laptop") }).unwrap();
    st.put_drive(drive("x", "Backup")).unwrap();
    st.save_entries(
        "h",
        vec![
            entry("Documents/thesis.docx", 9),
            entry("Documents/copied.pdf", 14),
            entry(".cache/big.bin", 11),
            entry(".ssh/id_ed25519", 3),
            entry("Secrets/passwords.kdbx", 5),
        ],
    )
    .unwrap();
    st.save_entries("x", vec![entry("Old/copied.pdf", 14)]).unwrap();
    let d = st.drive("h").unwrap();
    let u = only_here(&st, &d).unwrap();
    assert!(u.files == 3 && u.skipped == 11 && u.key_files.len() == 1, "{u:?}");
    assert!(u.locations.iter().any(|l| l.name == "SSH keys"));
    let dst = tmp();
    let res = backup_unique(&st, &u, &Target { drive_id: "x".into(), root: dst.path().into(), folder: "Reinstall".into() }, None).unwrap();
    assert!(res.copied == 3 && res.failed == 0, "{res:?}");
    for f in ["manifest.json", "CHECKLIST.txt", "INSTALLED-PROGRAMS.txt", "home/Documents/thesis.docx"] {
        assert!(res.folder.join(f).exists(), "missing {f}");
    }
    let nh = tmp();
    write(&nh.path().join("Documents/thesis.docx"), "newer version");
    let rr = restore_any(&res.folder, nh.path(), RestoreOptions::default()).unwrap();
    assert!(rr.restored == 2 && rr.kept == 1, "{rr:?}");
    assert_eq!(read(&nh.path().join("Documents/thesis.docx")), "newer version");
    assert_eq!(read(&nh.path().join(".ssh/id_ed25519")), "key");
    write(&res.folder.join("home/Secrets/passwords.kdbx"), "tampered");
    let e = tmp();
    let rr2 = restore_any(&res.folder, e.path(), RestoreOptions::default()).unwrap();
    assert_eq!(rr2.failed, 1, "{rr2:?}");
}

fn unique(home: &Path, paths: &[&str]) -> Unique {
    Unique {
        folder: home.to_string_lossy().into(),
        paths: paths.iter().map(|s| s.to_string()).collect(),
        files: paths.len(),
        ..Default::default()
    }
}

#[test]
fn encrypted_backup_and_restore() {
    let homed = tmp();
    let home = homed.path();
    write(&home.join("Documents/thesis.docx"), "only here");
    write(&home.join(".ssh/id_ed25519"), "secret key material");
    let u = unique(home, &["Documents/thesis.docx", ".ssh/id_ed25519"]);
    let dir = tmp();
    let res = backup_archive(&u, dir.path(), FORMAT_VAULT, "a long password", None).unwrap();
    assert!(res.files == 2 && res.failed == 0, "{res:?}");
    let mut raw = std::fs::read(&res.file).unwrap();
    let s = String::from_utf8_lossy(&raw);
    assert!(!s.contains("secret key material") && !s.contains("thesis"));
    assert!(dir.path().join("README – Drive Atlas backup.txt").exists());
    let pw = |p: &str| RestoreOptions { password: p.into(), ..Default::default() };
    let t = tmp();
    assert!(restore_any(&res.file, t.path(), pw("wrong password")).is_err());
    let nh = tmp();
    write(&nh.path().join("Documents/thesis.docx"), "newer");
    let rr = restore_any(&res.file, nh.path(), pw("a long password")).unwrap();
    assert!(rr.restored == 1 && rr.kept == 1 && rr.failed == 0, "{rr:?}");
    assert_eq!(read(&nh.path().join(".ssh/id_ed25519")), "secret key material");
    assert_eq!(read(&nh.path().join("Documents/thesis.docx")), "newer");
    assert!(nh.path().join("Drive Atlas restore – CHECKLIST.txt").exists());
    let n = raw.len();
    raw[n - 40] ^= 0xff;
    std::fs::write(&res.file, &raw).unwrap();
    let empty = tmp();
    assert!(restore_any(&res.file, empty.path(), pw("a long password")).is_err(), "damage not noticed");
    for d in std::fs::read_dir(empty.path()).unwrap().flatten() {
        if d.path().is_dir() {
            for f in std::fs::read_dir(d.path()).unwrap().flatten() {
                assert!(!f.file_name().to_string_lossy().ends_with(".drive-atlas-part"), "partial file left");
            }
        }
    }
}

#[test]
fn knowledge_base_windows() {
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    st.put_drive(Drive { folder: "C:/Users/anna".into(), ..drive("h", "PC") }).unwrap();
    st.put_drive(drive("x", "Backup")).unwrap();
    st.save_entries(
        "h",
        vec![
            entry("Documents/Adobe/Premiere Pro/24.0/Profile-anna/Win/Keyboard Shortcuts/mine.kys", 100),
            entry("AppData/Local/Packages/Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe/LocalState/plum.sqlite", 200),
            entry("AppData/Local/Packages/SomeGame_123/LocalCache/big.bin", 9000),
            entry("AppData/Local/Google/Chrome/User Data/Default/Bookmarks", 50),
            entry("AppData/Local/Google/Chrome/User Data/Default/Cache/Cache_Data/f_0001", 7000),
            entry("AppData/Roaming/obs-studio/basic/scenes/Untitled.json", 30),
            entry("Documents/report.docx", 10),
            entry("Pictures/old.jpg", 77),
        ],
    )
    .unwrap();
    st.save_entries("x", vec![entry("Old/old.jpg", 77)]).unwrap();
    let d = st.drive("h").unwrap();
    let u = select(&st, &d, &SelectOptions { goos: "windows".into(), ..Default::default() }).unwrap();
    let have = |p: &str| u.paths.iter().any(|x| x == p);
    assert!(have("AppData/Local/Packages/Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe/LocalState/plum.sqlite"));
    assert!(!have("AppData/Local/Packages/SomeGame_123/LocalCache/big.bin"));
    assert!(!have("AppData/Local/Google/Chrome/User Data/Default/Cache/Cache_Data/f_0001"));
    assert!(have("AppData/Local/Google/Chrome/User Data/Default/Bookmarks") && !have("Pictures/old.jpg"), "{:?}", u.paths);
    for want in ["Adobe Premiere Pro (per version)", "Sticky Notes", "Google Chrome profile", "OBS Studio scenes"] {
        assert!(u.locations.iter().any(|l| l.name == want), "missing {want}");
    }
    assert!(u.app_data.len() == 3 && u.app_data[0].path == "AppData/Roaming" && !u.education.is_empty(), "{:?}", u.app_data);
    let all = select(&st, &d, &SelectOptions { goos: "windows".into(), all: true }).unwrap();
    assert_eq!(all.files, u.files + 1);
}

#[test]
fn dot_files_grouped() {
    let f: Vec<String> = [".bashrc", ".config/fish/config.fish", ".config/Code/User/settings.json", ".cache/x", "Documents/a"]
        .iter()
        .map(|s| s.to_string())
        .collect();
    let ds = dot_files(&f, &[1, 2, 3, 4, 5]);
    assert!(ds.len() == 2 && ds[0].name == ".bashrc" && ds[1].name == ".config" && ds[1].files == 2, "{ds:?}");
}

#[test]
fn all_formats() {
    let homed = tmp();
    let home = homed.path();
    write(&home.join("Documents/a.txt"), &"alpha ".repeat(1000));
    write(&home.join("Pictures/2024/b.jpg"), "beta");
    write(&home.join(".config/app/c.conf"), "gamma");
    let u = unique(home, &["Documents/a.txt", "Pictures/2024/b.jpg", ".config/app/c.conf"]);
    for f in [FORMAT_TAR, FORMAT_GZIP, FORMAT_BZIP2, FORMAT_ZSTD, FORMAT_VAULT] {
        let pw = if f == FORMAT_VAULT { "format password" } else { "" };
        let d = tmp();
        let res = match backup_archive(&u, d.path(), f, pw, None) {
            Err(e) if e.to_string().contains("isn't installed") => {
                eprintln!("{f} skipped: {e}");
                continue;
            }
            r => r.unwrap(),
        };
        assert!(res.file.to_string_lossy().ends_with(&format!(".{}", file_ext(f))) && res.files == 3, "{f}: {res:?}");
        let info = inspect(&res.file, pw).unwrap();
        assert!(info.files.as_ref().unwrap().len() == 3 && !info.checklist.is_empty() && info.old_home == u.folder, "{f}: {info:?}");
        let dst = tmp();
        let rr = restore_any(
            &res.file,
            Path::new(""),
            RestoreOptions { password: pw.into(), only: vec!["Pictures".into()], to: Some(dst.path().into()), ..Default::default() },
        )
        .unwrap();
        assert_eq!(rr.restored, 1, "{f}: {rr:?}");
        assert_eq!(read(&dst.path().join("Pictures/2024/b.jpg")), "beta");
        assert!(!dst.path().join("Documents/a.txt").exists());
    }
    let d = tmp();
    let r = backup_archive(&u, d.path(), FORMAT_VAULT, "x password", None).unwrap();
    assert_eq!(inspect(&r.file, "").unwrap_err().to_string(), NEED_PASSWORD);
}

#[test]
fn edited_plain_folder() {
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    let homed = tmp();
    write(&homed.path().join("notes.txt"), "original");
    write(&homed.path().join("other.txt"), "other");
    st.put_drive(drive("x", "Backup")).unwrap();
    let u = unique(homed.path(), &["notes.txt", "other.txt"]);
    let root = tmp();
    let res = backup_unique(&st, &u, &Target { drive_id: "x".into(), root: root.path().into(), folder: "B".into() }, None).unwrap();
    write(&res.folder.join("home/notes.txt"), "original, edited in the backup");
    let info = inspect(&res.folder, "").unwrap();
    assert_eq!(info.files.unwrap().iter().filter(|f| f.edited).count(), 1);
    let dst = tmp();
    let rr = restore_any(&res.folder, dst.path(), RestoreOptions::default()).unwrap();
    assert!(rr.restored == 1 && rr.edited == 1 && rr.failed == 1, "{rr:?}");
    let rr = restore_any(&res.folder, dst.path(), RestoreOptions { accept_edited: true, ..Default::default() }).unwrap();
    assert!(rr.restored == 1 && rr.present == 1, "{rr:?}");
    assert_eq!(read(&dst.path().join("notes.txt")), "original, edited in the backup");
}

/// Backups made by version 1.1 hold an uncompressed tar inside the encryption.
#[test]
fn reads_version_11_backups() {
    use sha2::Digest;
    let mut tw = tar::Builder::new(Vec::new());
    let body = "kept since 1.1";
    let mut h = tar::Header::new_ustar();
    h.set_size(body.len() as u64);
    h.set_mode(0o644);
    tw.append_data(&mut h, "home/x.txt", body.as_bytes()).unwrap();
    let sum = hex::encode(sha2::Sha256::digest(body));
    let man = format!(r#"{{"made":"2026-11-27T00:00:00Z","host":"old","home":"/home/old","files":{{"x.txt":"{sum}"}},"version":1}}"#);
    let mut h = tar::Header::new_ustar();
    h.set_size(man.len() as u64);
    h.set_mode(0o644);
    tw.append_data(&mut h, "manifest.json", man.as_bytes()).unwrap();
    let plain = tw.into_inner().unwrap();
    let d = tmp();
    let p = d.path().join("old.drive-atlas-backup");
    let mut vw = crate::vault::Writer::new(std::fs::File::create(&p).unwrap(), "old password").unwrap();
    std::io::Write::write_all(&mut vw, &plain).unwrap();
    vw.finish().unwrap();
    let dst = tmp();
    let rr = restore_any(&p, dst.path(), RestoreOptions { password: "old password".into(), ..Default::default() }).unwrap();
    assert_eq!(rr.restored, 1, "{rr:?}");
}

#[test]
fn import_from_old_disk() {
    let vold = tmp();
    let vol = vold.path();
    write(&vol.join("etc/hostname"), "old");
    write(&vol.join("home/anna/Documents/thesis.txt"), "old thesis");
    write(&vol.join("home/anna/.config/obs-studio/scenes.json"), "{}");
    write(&vol.join("home/anna/.cache/big/blob"), &"x".repeat(5000));
    write(&vol.join("home/anna/Documents/notes.txt"), "old notes");
    let homes = find_homes(vol);
    assert!(homes.len() == 1 && homes[0].user == "anna" && homes[0].os == "linux", "{homes:?}");
    let win = tmp();
    write(&win.path().join("Windows/System32/x.dll"), "");
    write(&win.path().join("Users/Public/x"), "");
    write(&win.path().join("Users/Janis/Documents/a.docx"), "a");
    let h = find_homes(win.path());
    assert!(h.len() == 1 && h[0].user == "Janis" && h[0].os == "windows", "{h:?}");
    let nh = tmp();
    write(&nh.path().join("Documents/notes.txt"), "new notes");
    let dry = import_home(&homes[0].path, nh.path(), &[], true, None).unwrap();
    assert!(dry.copied == 2 && dry.present == 1, "{dry:?}");
    assert!(!nh.path().join("Documents/thesis.txt").exists());
    let res = import_home(&homes[0].path, nh.path(), &[], false, None).unwrap();
    assert!(res.copied == 2 && res.kept == 1 && res.skipped == 5000, "{res:?}");
    assert_eq!(read(&nh.path().join("Documents/notes.txt")), "new notes");
    let o = tmp();
    let only = import_home(&homes[0].path, o.path(), &[".config".into()], false, None).unwrap();
    assert_eq!(only.copied, 1, "{only:?}");
}

#[test]
fn unpack_image() {
    use std::io::Write;
    let d = tmp();
    let src = d.path().join("disk.img.gz");
    let mut gz = flate2::write::GzEncoder::new(std::fs::File::create(&src).unwrap(), flate2::Compression::default());
    gz.write_all(b"raw disk bytes").unwrap();
    gz.finish().unwrap();
    let o = tmp();
    let out = unpack(&src, o.path()).unwrap();
    assert_eq!(out.file_name().unwrap(), "disk.img");
    assert_eq!(read(&out), "raw disk bytes");
    assert!(mount_image(&src).unwrap_err().to_string().contains("unpack"));
    let cz = tmp();
    write(&cz.path().join("disk"), "sda");
    write(&cz.path().join("parts"), "sda1");
    write(&cz.path().join("sda1.ext4-ptcl-img.gz.aa"), "x");
    assert!(mount_image(cz.path()).unwrap_err().to_string().contains("Clonezilla"));
}

fn app(name: &str, version: &str, source: &str) -> crate::apps::App {
    crate::apps::App { name: name.into(), version: version.into(), source: source.into(), ..Default::default() }
}

#[test]
fn with_apps_windows() {
    use super::appsreport::*;
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    st.put_drive(Drive { folder: "C:/Users/anna".into(), ..drive("h", "PC") }).unwrap();
    st.put_drive(drive("x", "Backup")).unwrap();
    st.save_entries(
        "h",
        vec![
            entry("Documents/Adobe/Premiere Pro/24.0/Profile-anna/Win/Keyboard Shortcuts/mine.kys", 100),
            entry("AppData/Roaming/Adobe/Premiere Pro/24.0/prefs.txt", 40),
            entry("AppData/Roaming/obs-studio/basic/scenes/Untitled.json", 30),
            entry("AppData/Roaming/Telegram Desktop/tdata/key_datas", 60),
            entry("AppData/Roaming/Audacity/audacity.cfg", 5),
            entry("Pictures/old.jpg", 77),
        ],
    )
    .unwrap();
    st.save_entries("x", vec![entry("Old/audacity.cfg", 5)]).unwrap();
    let d = st.drive("h").unwrap();
    let u = select(&st, &d, &SelectOptions { goos: "windows".into(), ..Default::default() }).unwrap();
    let list = vec![
        app("Adobe Premiere Pro 2024", "24.0", "windows"),
        app("OBS Studio", "", "windows"),
        app("Telegram Desktop", "", "windows"),
        app("Audacity 3.4.2", "", "windows"),
        app("7-Zip 23.01 (x64)", "", "windows"),
    ];
    let u = with_apps(&st, u, list, "windows");
    let by: HashMap<_, _> = u.apps.iter().map(|a| (a.name.as_str(), a)).collect();
    let pp = by["Adobe Premiere Pro 2024"];
    let joined = pp.data.iter().map(|d| d.path.as_str()).collect::<Vec<_>>().join(" | ");
    assert!(joined.contains("Documents/Adobe/Premiere Pro") && joined.contains("AppData/Roaming/Adobe/Premiere Pro"), "{joined}");
    for n in ["Adobe Premiere Pro 2024", "OBS Studio", "Telegram Desktop", "Audacity 3.4.2"] {
        assert_eq!(by[n].status, "saved", "{n}");
    }
    assert_eq!(by["7-Zip 23.01 (x64)"].status, "no data");
    let txt = apps_text(&u.apps, false);
    assert!(txt.contains("✓    ✓    –   Adobe Premiere Pro 2024"), "{txt}");
    assert!(apps_csv(&u.apps).contains("Documents/Adobe/Premiere Pro"));
    let b = |id: &str| u.choices.iter().find(|c| c.id == id).map(|c| c.bytes).unwrap_or(0);
    assert!(b("main") == 312 && b("unique") == 307, "{:?}", u.choices);
    assert!(choices_text(&u.choices).contains("less than main folders"));
}

#[test]
fn with_apps_not_saved() {
    use super::appsreport::*;
    let cat = tmp();
    let st = Store::open(cat.path()).unwrap();
    st.put_drive(Drive { folder: "/home/anna".into(), ..drive("h", "PC") }).unwrap();
    st.save_entries("h", vec![entry(".config/darktable/darktablerc", 10), entry(".config/darktable/library.db", 20)]).unwrap();
    let d = st.drive("h").unwrap();
    let mut u = select(&st, &d, &SelectOptions { goos: "linux".into(), ..Default::default() }).unwrap();
    u.paths.truncate(1);
    u.covered.clear();
    let a = crate::apps::App { id: "darktable".into(), ..app("darktable", "", "apt") };
    let u = with_apps(&st, u, vec![a], "linux");
    assert_eq!(u.apps[0].status, "partly", "{:?}", u.apps[0]);
}

#[test]
fn backup_keeps_system_settings_and_scripts() {
    use super::sysconfig::SysFile;
    let homed = tmp();
    write(&homed.path().join(".docker/config.json"), "{}");
    let ed = tmp();
    let etc = ed.path().join("fstab");
    write(&etc, "UUID=x / ext4 defaults 0 1\n");
    let mut u = unique(homed.path(), &[".docker/config.json"]);
    let etc_s = etc.to_string_lossy().into_owned();
    u.system = vec![
        SysFile { path: etc_s.clone(), why: "drives".into(), readable: true, ..Default::default() },
        SysFile { path: "/etc/NetworkManager/system-connections/home.nmconnection".into(), why: "Wi-Fi".into(), ..Default::default() },
    ];
    u.apps = vec![
        crate::apps::App { reinstall: "sudo apt install gimp".into(), status: "no data".into(), ..app("gimp", "", "apt") },
        crate::apps::App {
            kind: "volume".into(),
            reinstall: "docker run … db_data.tar.gz".into(),
            status: "copy by hand".into(),
            ..app("db_data", "", "docker")
        },
    ];
    let dir = tmp();
    let res = backup_archive(&u, dir.path(), FORMAT_TAR, "", None).unwrap();
    let mut ar = tar::Archive::new(std::fs::File::open(&res.file).unwrap());
    let names: Vec<String> = ar.entries().unwrap().flatten().map(|e| e.path().unwrap().to_string_lossy().into_owned()).collect();
    for want in [
        format!("system-config{}", etc_s.replace('\\', "/")),
        "reinstall-apps.sh".into(),
        "save-before-reinstall.sh".into(),
        "copy-system-settings-with-sudo.sh".into(),
        "INSTALLED-APPS.txt".into(),
        "home/.docker/config.json".into(),
    ] {
        assert!(names.contains(&want), "missing {want} in {names:?}");
    }
}
