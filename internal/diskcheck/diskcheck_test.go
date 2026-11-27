package diskcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kangarooo/drive-atlas-kartoteka/internal/catalog"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/drives"
)

func TestParseSmartctlATA(t *testing.T) {
	out := []byte(`{"smartctl":{"messages":[]},"device":{"protocol":"ATA"},"model_name":"WDC WD40EZRZ","serial_number":"WX1","rotation_rate":5400,
	"smart_status":{"passed":true},"temperature":{"current":41},"power_on_time":{"hours":52000},"power_cycle_count":900,
	"ata_smart_attributes":{"table":[{"id":5,"name":"Reallocated_Sector_Ct","value":200,"thresh":140,"raw":{"value":8}},
	{"id":197,"name":"Current_Pending_Sector","value":200,"thresh":0,"raw":{"value":0}},{"id":199,"name":"UDMA_CRC_Error_Count","value":200,"thresh":0,"raw":{"value":3}}]}}`)
	s, _ := ParseSmartctl(out)
	if s == nil || s.Model != "WDC WD40EZRZ" || *s.SSD || s.Reallocated != 8 || s.CRCErrors != 3 || s.PowerOnHours != 52000 {
		t.Fatalf("%+v", s)
	}
	items := judgeSmart(s, &Smart{Reallocated: 2, CRCErrors: 3})
	byID := map[string]Item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if byID["sectors"].Level != Bad || !strings.Contains(byID["sectors"].Text, "6 more since last time") {
		t.Errorf("growing reallocations must be bad: %+v", byID["sectors"])
	}
	if byID["age"].Level != Warn || byID["crc"].Level != Info || byID["temp"].Level != OK {
		t.Errorf("%+v", items)
	}
}

func TestParseSmartctlNVMeAndUSB(t *testing.T) {
	s, _ := ParseSmartctl([]byte(`{"device":{"protocol":"NVMe"},"model_name":"Samsung SSD 980","smart_status":{"passed":true},
	"nvme_smart_health_information_log":{"critical_warning":0,"temperature":38,"available_spare":100,"percentage_used":3,"data_units_written":20000000,"power_on_hours":1200,"unsafe_shutdowns":12,"media_errors":0}}`))
	if s == nil || !*s.SSD || s.WearPercent != 3 || *s.SparePercent != 100 || s.WrittenTB < 10 {
		t.Fatalf("%+v", s)
	}
	none, msg := ParseSmartctl([]byte(`{"smartctl":{"messages":[{"string":"/dev/sdb: Unknown USB bridge [0x1234:0x5678]","severity":"error"}]}}`))
	if none != nil || !strings.Contains(msg, "USB bridge") {
		t.Errorf("%v %q", none, msg)
	}
}

func TestParseOtherSources(t *testing.T) {
	u := ParseUdisks([]byte("  org.freedesktop.UDisks2.Drive:\n    Model:  'ST2000'\n    RotationRate: 7200\n  org.freedesktop.UDisks2.Drive.Ata:\n    SmartEnabled: true\n    SmartFailing: false\n    SmartNumBadSectors: 0\n    SmartPowerOnSeconds: 36000000\n    SmartTemperature: 310.15\n"))
	if u == nil || !*u.Passed || u.TempC != 37 || u.PowerOnHours != 10000 || *u.SSD {
		t.Errorf("udisks %+v", u)
	}
	w := ParseWindowsDisk([]byte(`{"Health":"Warning","Op":"Predictive Failure","Media":"HDD","Bus":"USB","Model":"Seagate","Serial":" S1 ","Temp":44,"Wear":null,"Hours":30000,"ReadErr":2}`))
	if w == nil || *w.Passed || w.TempC != 44 || w.Uncorrect != 2 || w.Serial != "S1" {
		t.Errorf("windows %+v", w)
	}
	m := ParseDiskutil([]byte("   Device / Media Name:      APPLE SSD\n   Protocol:                 Apple Fabric\n   SMART Status:             Verified\n   Solid State:              Yes\n"))
	if m == nil || !*m.Passed || !*m.SSD {
		t.Errorf("diskutil %+v", m)
	}
}

func TestSystemTextHelpers(t *testing.T) {
	it, ok := ReadOnlyFromMounts("/dev/sdb1 /media/anna/My\\040Drive fuseblk ro,nosuid 0 0\n", "/media/anna/My Drive", "ntfs")
	if !ok || it.Level != Warn || !strings.Contains(it.Text, "chkdsk") {
		t.Errorf("%+v", it)
	}
	if u := USBItem(480, "spinning hard drive"); u.Level != Info || !strings.Contains(u.Text, "USB 2") {
		t.Errorf("%+v", u)
	}
	k := KernelErrorItem("blk_update_request: I/O error, dev sdb, sector 123\nusb 2-1: reset high-speed USB device\n", "sdb")
	if k.Level != Warn {
		t.Errorf("%+v", k)
	}
	if linuxDisk("/dev/nvme0n1p2") != "/dev/nvme0n1" || linuxDisk("/dev/sdc1") != "/dev/sdc" || linuxDisk("/dev/mmcblk0p1") != "/dev/mmcblk0" {
		t.Error("partition to disk")
	}
}

func TestCheckSpeedAndHistory(t *testing.T) {
	st, _ := catalog.Open(t.TempDir())
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644)
	fi, _ := os.Stat(filepath.Join(root, "a.txt"))
	_ = st.PutDrive(catalog.Drive{ID: "d", Label: "Test"})
	_ = st.SaveEntries("d", []catalog.Entry{{Path: "a.txt", Size: 5, ModTime: fi.ModTime().Unix()}, {Path: "gone.txt", Size: 9}})
	d, _ := st.Drive("d")
	v := drives.Volume{MountPoint: root, Capacity: 100 << 30, Free: 50 << 30, FSType: "exfat"}
	r := Check(st, d, v, Options{NoSmart: true})
	ids := map[string]Item{}
	for _, it := range r.Items {
		ids[it.ID] = it
	}
	if ids["write"].Level != OK || ids["files"].Level != Warn || ids["fs"].Level != Info || ids["space"].Level != OK {
		t.Errorf("%+v", r.Items)
	}
	if _, err := os.Stat(filepath.Join(root, ".drive-atlas-writetest.tmp")); err == nil {
		t.Error("write test file left behind")
	}
	_ = RecordReport(st, r, v)
	sp, err := SpeedTest(root, v.Free, 8, nil)
	if err != nil || sp.WriteMBs <= 0 || sp.ReadMBs <= 0 {
		t.Fatalf("%+v %v", sp, err)
	}
	if _, err := os.Stat(filepath.Join(root, SpeedFile)); err == nil {
		t.Error("speed test file left behind")
	}
	_ = Append(st, "d", Record{Event: "speed", Speed: &sp})
	_ = Append(st, "d", Record{Event: "speed", Speed: &Speed{ReadMBs: sp.ReadMBs / 3, WriteMBs: 1}})
	_ = Append(st, "d", Record{Event: "connect", Time: time.Now()})
	_ = Append(st, "d", Record{Event: "disconnect", Duration: 90})
	hs, _ := History(st, "d")
	if len(hs) != 5 {
		t.Fatalf("history %d", len(hs))
	}
	if it, ok := speedTrend(hs); !ok || it.Level != Warn {
		t.Errorf("trend %+v", it)
	}
	if s := Summarize(hs); s.Connections != 1 || s.Hours != 1.5 || s.SpeedTests != 2 || s.Checks != 1 {
		t.Errorf("%+v", s)
	}
}
