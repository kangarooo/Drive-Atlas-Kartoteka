use super::*;
use std::collections::{HashMap, HashSet};

fn user_only(v: Vec<App>) -> Vec<App> {
    v.into_iter().filter(|a| !a.system).collect()
}
fn set(v: &[&str]) -> HashSet<String> {
    v.iter().map(|s| s.to_string()).collect()
}
fn year(t: &GoTime) -> i32 {
    use chrono::Datelike;
    t.0.map(|t| t.year()).unwrap_or(0)
}

#[test]
fn dpkg() {
    let out = b"gimp\t2.10.36-3\t20480\tDebian GIMP Team <x@y>\tii \toptional\tgraphics\nadduser\t3\t1\tU\tii \timportant\tadmin\nlibfoo\t3\t1\tU\tii \toptional\tlibs\nlibc6\t2.39\t12000\tUbuntu <u@u>\tii \nbash\t5.2\t7000\tUbuntu <u@u>\tii \noldpkg\t1.0\t10\tX\trc \n";
    let mut dates = HashMap::new();
    parse_dpkg_log(&b"2025-03-01 10:00:00 install gimp:amd64 <none> 2.10\n2025-04-01 10:00:00 install gimp:amd64 <none> 2.10\n2025-05-01 10:00:00 upgrade gimp:amd64 2.10 2.11\n"[..], &mut dates);
    let all = parse_dpkg(out, &set(&["gimp", "bash", "adduser", "libfoo"]), &set(&["bash"]), &dates, None);
    assert_eq!(all.len(), 5);
    let apps = user_only(all);
    assert_eq!((apps.len(), apps[0].name.as_str(), apps[0].reinstall.as_str()), (1, "gimp", "sudo apt install gimp"));
    let a = &apps[0];
    assert_eq!(
        (a.size, a.publisher.as_str(), a.installed.local_short().get(..10), a.date_kind.as_str()),
        (20480 * 1024, "Debian GIMP Team", Some("2025-03-01"), "installed")
    );
}

#[test]
fn reg_uninstall() {
    let out = "\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\{AAA}\r\n    DisplayName    REG_SZ    Adobe Premiere Pro 2024\r\n    DisplayVersion    REG_SZ    24.1.0\r\n    Publisher    REG_SZ    Adobe Inc.\r\n    InstallDate    REG_SZ    20240115\r\n    EstimatedSize    REG_DWORD    0x200000\r\n    InstallLocation    REG_SZ    C:\\Program Files\\Adobe\\Adobe Premiere Pro 2024\\\r\n\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\{BBB}\r\n    DisplayName    REG_SZ    Some Runtime\r\n    SystemComponent    REG_DWORD    0x1\r\n\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\KB123\r\n    DisplayName    REG_SZ    Update for X\r\n    ParentKeyName    REG_SZ    X\r\n";
    let apps = parse_reg_uninstall(out.as_bytes());
    assert_eq!(apps.len(), 1, "{apps:?}");
    let a = &apps[0];
    assert_eq!(
        (a.name.as_str(), a.version.as_str(), a.size, a.publisher.as_str()),
        ("Adobe Premiere Pro 2024", "24.1.0", 0x200000 * 1024, "Adobe Inc.")
    );
    assert_eq!(a.installed.local_short().get(..10), Some("2024-01-15"));
}

#[test]
fn others() {
    let pac = parse_pacman(b"Name            : darktable\nVersion         : 4.6.1-1\nPackager        : Arch <a@a>\nInstalled Size  : 45.20 MiB\nInstall Date    : Mon 15 Jan 2024 10:00:00 UTC\n\nName            : krita\nVersion         : 5.2\n");
    assert!(pac.len() == 2 && pac[0].size > 47_000_000 && year(&pac[0].installed) == 2024, "{pac:?}");
    let rpm = user_only(parse_rpm(
        b"inkscape\t1.3-1\t1000\t1700000000\tFedora\ngpg-pubkey\t1\t0\t0\t(none)\nglibc\t2.38\t10\t1\tFedora\n",
        &set(&["inkscape"]),
    ));
    assert!(rpm.len() == 1 && rpm[0].installed.unix() == 1_700_000_000);
    let d = tempfile::tempdir().unwrap();
    let snap = user_only(parse_snap_list("Name  Version  Rev  Tracking  Publisher  Notes\ncore22  2024  1380  latest/stable  canonical✓  base\nsnapd  2.6  21000  latest/stable  canonical✓  snapd\nvlc  3.0.20  3777  latest/stable  videolan✓  -\n".as_bytes(), d.path()));
    assert_eq!((snap.len(), snap[0].publisher.as_str(), snap[0].reinstall.as_str()), (1, "videolan", "sudo snap install vlc"));
    let fp = parse_flatpak_list(b"org.darktable.Darktable\tdarktable\t4.6.1\t120.5 MB\tsystem\tflathub\n", None);
    assert!(fp.len() == 1 && fp[0].size > 120_000_000 && fp[0].reinstall == "flatpak install -y flathub org.darktable.Darktable");
    let mut a = App::default();
    apply_mdls(&mut a, b"kMDItemCFBundleIdentifier = \"com.adobe.LightroomClassicCC7\"\nkMDItemDateAdded          = 2024-02-03 08:09:10 +0000\nkMDItemPhysicalSize       = 2048\nkMDItemVersion            = \"13.1\"\n");
    assert!(a.id == "com.adobe.LightroomClassicCC7" && a.version == "13.1" && a.size == 2048 && year(&a.installed) == 2024);
    let br = parse_brew(br#"{"formulae":[{"name":"exiftool","installed":[{"version":"12.7","time":1700000000,"installed_on_request":true}]},{"name":"libpng","installed":[{"version":"1","installed_on_request":false}]}],"casks":[{"token":"vlc","name":["VLC media player"],"installed":"3.0","installed_time":1700000001}]}"#, "");
    assert!(br.len() == 2 && br[1].name == "VLC media player");
    let ax = parse_appx(br#"{"Name":"Microsoft.MicrosoftStickyNotes","Version":"6.1","Publisher":"CN=Microsoft Corporation, O=Microsoft","InstallLocation":"","PackageFamilyName":"Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe"}"#);
    assert!(ax.len() == 1 && ax[0].publisher == "Microsoft Corporation");
}

#[test]
fn containers_and_tools() {
    let cs = parse_containers("docker", b"{\"ID\":\"abc\",\"Names\":\"nextcloud-db-1\",\"Image\":\"mariadb:11\",\"Status\":\"Up 2 days\",\"CreatedAt\":\"2025-01-02 03:04:05 +0200 EET\",\"Labels\":\"com.docker.compose.project=nextcloud,com.docker.compose.project.working_dir=/home/anna/nextcloud,x=y\"}\n");
    assert!(
        cs.len() == 1 && cs[0].reinstall == "cd /home/anna/nextcloud && docker compose up -d" && year(&cs[0].installed) == 2025,
        "{cs:?}"
    );
    let vs = parse_volumes("podman", br#"[{"Name":"db_data","Driver":"local","Mountpoint":"/x"},{"Name":"0123456789012345678901234567890123456789012345678901234567890123"}]"#);
    assert!(vs.len() == 1 && vs[0].reinstall.contains("db_data.tar.gz"));
    let im = parse_images("docker", br#"{"Repository":"mariadb","Tag":"11","ID":"x","Size":"400MB"}"#);
    assert!(im.len() == 1 && im[0].system && im[0].reinstall == "docker pull mariadb:11" && im[0].size > 400_000_000);
    let db = parse_distrobox(b"ID           | NAME                 | STATUS             | IMAGE\n9a1b2c3d4e5f | arch                 | Up 2 hours         | quay.io/toolbx/arch-toolbox:latest\n");
    assert!(db.len() == 1 && db[0].name == "arch" && db[0].reinstall.contains("--image quay.io/toolbx/arch-toolbox:latest"));
    let vb = parse_vbox_list(b"\"Windows 11\" {1111-2222}\n");
    assert!(vb.len() == 1 && vb[0].name == "Windows 11" && vb[0].id == "1111-2222");
    assert_eq!(
        parse_pipx(br#"{"venvs":{"yt-dlp":{"metadata":{"main_package":{"package":"yt-dlp","package_version":"2025.1.1"}}}}}"#)[0].reinstall,
        "pipx install yt-dlp"
    );
    let np = parse_npm_global(br#"{"dependencies":{"npm":{"version":"10"},"typescript":{"version":"5.7.2"}}}"#);
    assert!(np.len() == 1 && np[0].name == "typescript");
    let cg = parse_cargo_list(b"ripgrep v14.1.0:\n    rg\nbat v0.24.0:\n    bat\n");
    assert!(cg.len() == 2 && cg[0].version == "14.1.0");
    assert_eq!(parse_nix_env(br#"{"0":{"name":"htop-3.3.0","pname":"htop","version":"3.3.0"}}"#)[0].reinstall, "nix-env -iA nixpkgs.htop");
    let mut all = cs.clone();
    all.extend(vs);
    all.push(App { name: "gimp".into(), source: "apt".into(), reinstall: "sudo apt install gimp".into(), ..Default::default() });
    all.push(App { name: "vim".into(), source: "apt".into(), reinstall: "sudo apt install vim".into(), ..Default::default() });
    let (before, after) = scripts(&all);
    assert!(
        before.contains("db_data.tar.gz") && after.contains("sudo apt install -y gimp vim") && !after.contains("db_data"),
        "{before}\n---\n{after}"
    );
}
