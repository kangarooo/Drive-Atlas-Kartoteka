package diskcheck

import (
	"strings"
	"testing"
)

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
