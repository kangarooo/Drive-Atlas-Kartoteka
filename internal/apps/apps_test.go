package apps

import (
	"strings"
	"testing"
	"time"
)

func TestParseDpkg(t *testing.T) {
	out := []byte("gimp\t2.10.36-3\t20480\tDebian GIMP Team <x@y>\tii \toptional\tgraphics\n" +
		"adduser\t3\t1\tU\tii \timportant\tadmin\n" +
		"libfoo\t3\t1\tU\tii \toptional\tlibs\n" +
		"libc6\t2.39\t12000\tUbuntu <u@u>\tii \n" +
		"bash\t5.2\t7000\tUbuntu <u@u>\tii \n" +
		"oldpkg\t1.0\t10\tX\trc \n")
	dates := map[string]time.Time{}
	ParseDpkgLog(strings.NewReader("2025-03-01 10:00:00 install gimp:amd64 <none> 2.10\n2025-04-01 10:00:00 install gimp:amd64 <none> 2.10\n2025-05-01 10:00:00 upgrade gimp:amd64 2.10 2.11\n"), dates)
	all := ParseDpkg(out, map[string]bool{"gimp": true, "bash": true, "adduser": true, "libfoo": true}, map[string]bool{"bash": true}, dates, "")
	apps := userOnly(all)
	if len(all) != 5 || len(apps) != 1 || apps[0].Name != "gimp" || apps[0].Reinstall != "sudo apt install gimp" {
		t.Fatalf("only the chosen, non-installer package is the person's: %+v", all)
	}
	a := apps[0]
	if a.Size != 20480*1024 || a.Publisher != "Debian GIMP Team" || a.Installed.Format("2006-01-02") != "2025-03-01" || a.DateKind != "installed" {
		t.Errorf("%+v", a)
	}
}

func TestParseRegUninstall(t *testing.T) {
	out := []byte("\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\{AAA}\r\n" +
		"    DisplayName    REG_SZ    Adobe Premiere Pro 2024\r\n" +
		"    DisplayVersion    REG_SZ    24.1.0\r\n" +
		"    Publisher    REG_SZ    Adobe Inc.\r\n" +
		"    InstallDate    REG_SZ    20240115\r\n" +
		"    EstimatedSize    REG_DWORD    0x200000\r\n" +
		"    InstallLocation    REG_SZ    C:\\Program Files\\Adobe\\Adobe Premiere Pro 2024\\\r\n" +
		"\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\{BBB}\r\n" +
		"    DisplayName    REG_SZ    Some Runtime\r\n" +
		"    SystemComponent    REG_DWORD    0x1\r\n" +
		"\r\nHKEY_LOCAL_MACHINE\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\KB123\r\n" +
		"    DisplayName    REG_SZ    Update for X\r\n" +
		"    ParentKeyName    REG_SZ    X\r\n")
	apps := ParseRegUninstall(out)
	if len(apps) != 1 {
		t.Fatalf("%+v", apps)
	}
	a := apps[0]
	if a.Name != "Adobe Premiere Pro 2024" || a.Version != "24.1.0" || a.Size != 0x200000*1024 || a.Installed.Format("20060102") != "20240115" || a.Publisher != "Adobe Inc." {
		t.Errorf("%+v", a)
	}
}

func TestParseOthers(t *testing.T) {
	pac := ParsePacman([]byte("Name            : darktable\nVersion         : 4.6.1-1\nPackager        : Arch <a@a>\nInstalled Size  : 45.20 MiB\nInstall Date    : Mon 15 Jan 2024 10:00:00 UTC\n\nName            : krita\nVersion         : 5.2\n"))
	if len(pac) != 2 || pac[0].Size != parseHumanSize("45.20 MiB") || pac[0].Size < 47e6 || pac[0].Installed.Year() != 2024 {
		t.Errorf("pacman %+v", pac)
	}
	rpm := ParseRPM([]byte("inkscape\t1.3-1\t1000\t1700000000\tFedora\ngpg-pubkey\t1\t0\t0\t(none)\nglibc\t2.38\t10\t1\tFedora\n"), map[string]bool{"inkscape": true})
	if rpm = userOnly(rpm); len(rpm) != 1 || rpm[0].Installed.Unix() != 1700000000 {
		t.Errorf("rpm %+v", rpm)
	}
	snap := ParseSnapList([]byte("Name  Version  Rev  Tracking  Publisher  Notes\ncore22  2024  1380  latest/stable  canonical✓  base\nsnapd  2.6  21000  latest/stable  canonical✓  snapd\nvlc  3.0.20  3777  latest/stable  videolan✓  -\n"), t.TempDir())
	if snap = userOnly(snap); len(snap) != 1 || snap[0].Name != "vlc" || snap[0].Publisher != "videolan" || snap[0].Reinstall != "sudo snap install vlc" {
		t.Errorf("snap %+v", snap)
	}
	fp := ParseFlatpakList([]byte("org.darktable.Darktable\tdarktable\t4.6.1\t120.5 MB\tsystem\tflathub\n"), nil)
	if len(fp) != 1 || fp[0].ID != "org.darktable.Darktable" || fp[0].Size < 120e6 || fp[0].Reinstall != "flatpak install -y flathub org.darktable.Darktable" {
		t.Errorf("flatpak %+v", fp)
	}
	var a App
	ApplyMdls(&a, []byte("kMDItemCFBundleIdentifier = \"com.adobe.LightroomClassicCC7\"\nkMDItemDateAdded          = 2024-02-03 08:09:10 +0000\nkMDItemPhysicalSize       = 2048\nkMDItemVersion            = \"13.1\"\n"))
	if a.ID != "com.adobe.LightroomClassicCC7" || a.Version != "13.1" || a.Size != 2048 || a.Installed.Year() != 2024 {
		t.Errorf("mdls %+v", a)
	}
	br := ParseBrew([]byte(`{"formulae":[{"name":"exiftool","installed":[{"version":"12.7","time":1700000000,"installed_on_request":true}]},{"name":"libpng","installed":[{"version":"1","installed_on_request":false}]}],"casks":[{"token":"vlc","name":["VLC media player"],"installed":"3.0","installed_time":1700000001}]}`), "")
	if len(br) != 2 || br[1].Name != "VLC media player" {
		t.Errorf("brew %+v", br)
	}
	ax := ParseAppx([]byte(`{"Name":"Microsoft.MicrosoftStickyNotes","Version":"6.1","Publisher":"CN=Microsoft Corporation, O=Microsoft","InstallLocation":"","PackageFamilyName":"Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe"}`))
	if len(ax) != 1 || ax[0].Publisher != "Microsoft Corporation" || ax[0].ID != "Microsoft.MicrosoftStickyNotes_8wekyb3d8bbwe" {
		t.Errorf("appx %+v", ax)
	}
}

func userOnly(as []App) []App {
	var out []App
	for _, a := range as {
		if !a.System {
			out = append(out, a)
		}
	}
	return out
}

func TestParseContainersAndTools(t *testing.T) {
	cs := ParseContainers("docker", []byte(`{"ID":"abc","Names":"nextcloud-db-1","Image":"mariadb:11","Status":"Up 2 days","CreatedAt":"2025-01-02 03:04:05 +0200 EET","Labels":"com.docker.compose.project=nextcloud,com.docker.compose.project.working_dir=/home/anna/nextcloud,x=y"}`+"\n"))
	if len(cs) != 1 || cs[0].Kind != "container" || cs[0].Reinstall != "cd /home/anna/nextcloud && docker compose up -d" || cs[0].Installed.Year() != 2025 {
		t.Errorf("containers %+v", cs)
	}
	vs := ParseVolumes("podman", []byte(`[{"Name":"db_data","Driver":"local","Mountpoint":"/home/anna/.local/share/containers/storage/volumes/db_data/_data"},{"Name":"0123456789012345678901234567890123456789012345678901234567890123"}]`))
	if len(vs) != 1 || !strings.Contains(vs[0].Reinstall, "db_data.tar.gz") {
		t.Errorf("volumes %+v", vs)
	}
	im := ParseImages("docker", []byte(`{"Repository":"mariadb","Tag":"11","ID":"x","Size":"400MB"}`))
	if len(im) != 1 || !im[0].System || im[0].Reinstall != "docker pull mariadb:11" || im[0].Size < 400e6 {
		t.Errorf("images %+v", im)
	}
	db := ParseDistrobox([]byte("ID           | NAME                 | STATUS             | IMAGE\n9a1b2c3d4e5f | arch                 | Up 2 hours         | quay.io/toolbx/arch-toolbox:latest\n"))
	if len(db) != 1 || db[0].Name != "arch" || !strings.Contains(db[0].Reinstall, "--image quay.io/toolbx/arch-toolbox:latest") {
		t.Errorf("distrobox %+v", db)
	}
	vb := ParseVBoxList([]byte("\"Windows 11\" {1111-2222}\n"))
	if len(vb) != 1 || vb[0].Name != "Windows 11" || vb[0].ID != "1111-2222" {
		t.Errorf("vbox %+v", vb)
	}
	if px := ParsePipx([]byte(`{"venvs":{"yt-dlp":{"metadata":{"main_package":{"package":"yt-dlp","package_version":"2025.1.1"}}}}}`)); len(px) != 1 || px[0].Reinstall != "pipx install yt-dlp" {
		t.Errorf("pipx %+v", px)
	}
	if np := ParseNpmGlobal([]byte(`{"dependencies":{"npm":{"version":"10"},"typescript":{"version":"5.7.2"}}}`)); len(np) != 1 || np[0].Name != "typescript" {
		t.Errorf("npm %+v", np)
	}
	if cg := ParseCargoList([]byte("ripgrep v14.1.0:\n    rg\nbat v0.24.0:\n    bat\n")); len(cg) != 2 || cg[0].Version != "14.1.0" {
		t.Errorf("cargo %+v", cg)
	}
	if nx := ParseNixEnv([]byte(`{"0":{"name":"htop-3.3.0","pname":"htop","version":"3.3.0"}}`)); len(nx) != 1 || nx[0].Reinstall != "nix-env -iA nixpkgs.htop" {
		t.Errorf("nix %+v", nx)
	}
	before, after := Scripts(append(append(cs, vs...), App{Name: "gimp", Source: "apt", Reinstall: "sudo apt install gimp"}, App{Name: "vim", Source: "apt", Reinstall: "sudo apt install vim"}))
	if !strings.Contains(before, "db_data.tar.gz") || !strings.Contains(after, "sudo apt install -y gimp vim") || strings.Contains(after, "db_data") {
		t.Errorf("scripts:\n%s\n---\n%s", before, after)
	}
}
