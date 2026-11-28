package diskcheck

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/kangarooo/drive-atlas-kartoteka/internal/hidecmd"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func run(timeout time.Duration, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := hidecmd.CommandContext(ctx, name, args...).Output()
	if len(out) > 0 {
		return out, nil // smartctl reports problems in its exit code but still prints
	}
	return nil, err
}

// ErrNoSmart says why SMART could not be read.
var ErrNoSmart = errors.New("no SMART report")

// ReadSmart reads the disk's own health report for a volume's device: with
// smartctl (smartmontools) when installed – trying the usual USB bridges –
// otherwise with what the system offers (UDisks on Linux, Windows storage
// counters, diskutil on macOS).
func ReadSmart(device string) (*Smart, error) {
	if device == "" {
		return nil, errors.New("the system gives no device for this drive")
	}
	disk := wholeDisk(device)
	var why string
	if _, err := exec.LookPath("smartctl"); err == nil {
		for _, typ := range []string{"", "sat", "sntasmedia", "sntjmicron", "sntrealtek"} {
			args := []string{"-a", "-j"}
			if typ != "" {
				args = append(args, "-d", typ)
			}
			out, _ := run(30*time.Second, "smartctl", append(args, disk)...)
			s, msg := ParseSmartctl(out)
			if s != nil {
				return s, nil
			}
			why = msg
			if !strings.Contains(strings.ToLower(msg), "usb bridge") && !strings.Contains(strings.ToLower(msg), "device type") &&
				!strings.Contains(strings.ToLower(msg), "not support") {
				break
			}
		}
	}
	if s := systemSmart(device, disk); s != nil {
		return s, nil
	}
	switch {
	case strings.Contains(strings.ToLower(why), "permission"):
		return nil, errors.New("smartctl needs administrator rights here – run  sudo drive-atlas health check " + "<drive>, or see the README")
	case why != "":
		return nil, errors.New("the disk gives no SMART report (" + why + ") – many USB cases and memory cards don't pass it on")
	}
	if _, err := exec.LookPath("smartctl"); err != nil {
		return nil, errors.New("install smartmontools (smartctl) to read the disk's own health report")
	}
	return nil, ErrNoSmart
}

// wholeDisk turns a partition into its disk: /dev/sdb1 → /dev/sdb,
// /dev/nvme0n1p2 → /dev/nvme0n1, disk4s1 → /dev/disk4.
func wholeDisk(dev string) string {
	switch runtime.GOOS {
	case "linux":
		if out, err := run(5*time.Second, "lsblk", "-ndo", "PKNAME", dev); err == nil {
			if p := strings.TrimSpace(string(out)); p != "" {
				return "/dev/" + strings.Fields(p)[0]
			}
		}
		return linuxDisk(dev)
	case "darwin":
		d := strings.TrimPrefix(dev, "/dev/")
		if i := strings.LastIndex(d, "s"); i > 4 {
			d = d[:i]
		}
		return "/dev/" + d
	case "windows":
		if n := windowsDiskNumber(dev); n != "" {
			return "/dev/pd" + n
		}
	}
	return dev
}

func linuxDisk(dev string) string {
	if strings.Contains(dev, "nvme") || strings.Contains(dev, "mmcblk") || strings.Contains(dev, "loop") {
		if i := strings.LastIndex(dev, "p"); i > 5 && allDigits(dev[i+1:]) {
			return dev[:i]
		}
		return dev
	}
	return strings.TrimRight(dev, "0123456789")
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func windowsDiskNumber(dev string) string {
	letter := strings.TrimRight(dev, `:\`)
	if len(letter) != 1 {
		return ""
	}
	out, err := run(20*time.Second, "powershell", "-NoProfile", "-Command", "(Get-Partition -DriveLetter "+letter+").DiskNumber")
	if err != nil {
		return ""
	}
	if n := strings.TrimSpace(string(out)); allDigits(n) {
		return n
	}
	return ""
}

// ParseSmartctl reads `smartctl -a -j`. It returns nil and smartctl's own
// message when there is no report.
func ParseSmartctl(out []byte) (*Smart, string) {
	var r struct {
		Smartctl struct {
			Messages []struct {
				String   string `json:"string"`
				Severity string `json:"severity"`
			} `json:"messages"`
		} `json:"smartctl"`
		Device struct {
			Protocol string `json:"protocol"`
		} `json:"device"`
		Model    string `json:"model_name"`
		Family   string `json:"model_family"`
		Serial   string `json:"serial_number"`
		Firmware string `json:"firmware_version"`
		Rotation *int   `json:"rotation_rate"`
		Status   struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Temp struct {
			Current int `json:"current"`
		} `json:"temperature"`
		PowerOn struct {
			Hours int64 `json:"hours"`
		} `json:"power_on_time"`
		Cycles int64 `json:"power_cycle_count"`
		Attrs  struct {
			Table []struct {
				ID         int    `json:"id"`
				Name       string `json:"name"`
				Value      int    `json:"value"`
				Thresh     int    `json:"thresh"`
				WhenFailed string `json:"when_failed"`
				Raw        struct {
					Value int64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		NVMe *struct {
			CriticalWarning int   `json:"critical_warning"`
			Temperature     int   `json:"temperature"`
			AvailableSpare  int   `json:"available_spare"`
			SpareThreshold  int   `json:"available_spare_threshold"`
			PercentageUsed  int   `json:"percentage_used"`
			DataWritten     int64 `json:"data_units_written"`
			PowerCycles     int64 `json:"power_cycles"`
			PowerOnHours    int64 `json:"power_on_hours"`
			UnsafeShutdowns int64 `json:"unsafe_shutdowns"`
			MediaErrors     int64 `json:"media_errors"`
		} `json:"nvme_smart_health_information_log"`
	}
	if json.Unmarshal(out, &r) != nil {
		return nil, ""
	}
	var msgs []string
	for _, m := range r.Smartctl.Messages {
		if m.Severity == "error" || m.Severity == "warning" {
			msgs = append(msgs, m.String)
		}
	}
	msg := strings.Join(msgs, "; ")
	if r.Status.Passed == nil && len(r.Attrs.Table) == 0 && r.NVMe == nil {
		return nil, msg
	}
	s := &Smart{Source: "smartctl", Model: strings.TrimSpace(r.Model), Serial: r.Serial, Firmware: r.Firmware,
		Protocol: r.Device.Protocol, Passed: r.Status.Passed, TempC: r.Temp.Current, PowerOnHours: r.PowerOn.Hours, PowerCycles: r.Cycles}
	if s.Model == "" {
		s.Model = r.Family
	}
	if r.Rotation != nil {
		ssd := *r.Rotation == 0
		s.SSD = &ssd
	}
	for _, a := range r.Attrs.Table {
		switch a.ID {
		case 5:
			s.Reallocated = a.Raw.Value
		case 197:
			s.Pending = a.Raw.Value
		case 198:
			s.Uncorrect = a.Raw.Value
		case 199:
			s.CRCErrors = a.Raw.Value
		case 177, 231, 233:
			if a.Value > 0 && a.Value <= 100 && s.WearPercent == 0 {
				s.WearPercent = 100 - a.Value
			}
		case 241:
			if strings.Contains(a.Name, "LBA") {
				s.WrittenTB = float64(a.Raw.Value) * 512 / 1e12
			}
		}
		if a.WhenFailed == "now" || a.Thresh > 0 && a.Value > 0 && a.Value <= a.Thresh {
			s.Failing = append(s.Failing, a.Name)
		}
	}
	if n := r.NVMe; n != nil {
		ssd := true
		s.SSD = &ssd
		s.Protocol = "NVMe"
		s.WearPercent = n.PercentageUsed
		sp := n.AvailableSpare
		s.SparePercent = &sp
		s.MediaErrors = n.MediaErrors
		s.UnsafeOff = n.UnsafeShutdowns
		s.WrittenTB = float64(n.DataWritten) * 512000 / 1e12
		if s.TempC == 0 && n.Temperature > 0 {
			s.TempC = n.Temperature
		}
		if s.PowerOnHours == 0 {
			s.PowerOnHours = n.PowerOnHours
		}
		if s.PowerCycles == 0 {
			s.PowerCycles = n.PowerCycles
		}
		if n.CriticalWarning != 0 {
			s.Failing = append(s.Failing, "NVMe critical warning "+strconv.Itoa(n.CriticalWarning))
		}
	}
	return s, msg
}

// ParseUdisks reads `udisksctl info` of a drive object (the SMART data that
// GNOME Disks shows, readable without administrator rights).
func ParseUdisks(out []byte) *Smart {
	kv := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if ok {
			kv[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), "'")
		}
	}
	s := &Smart{Source: "udisks", Model: kv["Model"], Serial: kv["Serial"], Firmware: kv["Revision"]}
	if r := kv["RotationRate"]; r != "" {
		ssd := r == "0"
		s.SSD = &ssd
	}
	got := false
	if v, ok := kv["SmartFailing"]; ok && kv["SmartEnabled"] == "true" {
		passed := v != "true"
		s.Passed = &passed
		got = true
	}
	if v, ok := kv["SmartCriticalWarning"]; ok { // NVMe
		passed := v == "" || v == "[]"
		s.Passed = &passed
		got = true
		if !passed {
			s.Failing = append(s.Failing, "NVMe critical warning "+v)
		}
	}
	if v, err := strconv.ParseInt(kv["SmartPowerOnSeconds"], 10, 64); err == nil && v > 0 {
		s.PowerOnHours = v / 3600
	}
	if v, err := strconv.ParseInt(kv["SmartPowerOnHours"], 10, 64); err == nil && v > 0 {
		s.PowerOnHours = v
	}
	if v, err := strconv.ParseFloat(kv["SmartTemperature"], 64); err == nil && v > 200 {
		s.TempC = int(v - 273.15 + 0.5) // UDisks gives Kelvin
	}
	if v, err := strconv.ParseInt(kv["SmartNumBadSectors"], 10, 64); err == nil {
		s.Reallocated = v
	}
	if v, err := strconv.Atoi(kv["SmartPercentUsed"]); err == nil {
		s.WearPercent = v
	}
	if !got {
		return nil
	}
	return s
}

// ParseWindowsDisk reads the PowerShell report of a physical disk and its
// reliability counters.
func ParseWindowsDisk(out []byte) *Smart {
	var r struct {
		Health, Op, Media, Bus, Model, Serial string
		Temp, Wear                            *int
		Hours, ReadErr                        *int64
	}
	if json.Unmarshal(out, &r) != nil || r.Health == "" {
		return nil
	}
	passed := r.Health == "Healthy"
	s := &Smart{Source: "windows", Model: r.Model, Serial: strings.TrimSpace(r.Serial), Protocol: r.Bus, Passed: &passed}
	if r.Media == "SSD" || r.Media == "HDD" {
		ssd := r.Media == "SSD"
		s.SSD = &ssd
	}
	if r.Temp != nil {
		s.TempC = *r.Temp
	}
	if r.Wear != nil {
		s.WearPercent = *r.Wear
	}
	if r.Hours != nil {
		s.PowerOnHours = *r.Hours
	}
	if r.ReadErr != nil {
		s.Uncorrect = *r.ReadErr
	}
	if !passed {
		s.Note = "Windows says: " + r.Health + " (" + r.Op + ")"
	}
	return s
}

// ParseDiskutil reads `diskutil info` on macOS.
func ParseDiskutil(out []byte) *Smart {
	kv := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	st := kv["SMART Status"]
	if st == "" || st == "Not Supported" {
		return nil
	}
	passed := st == "Verified"
	s := &Smart{Source: "diskutil", Model: kv["Device / Media Name"], Protocol: kv["Protocol"], Passed: &passed}
	if v := kv["Solid State"]; v != "" {
		ssd := v == "Yes"
		s.SSD = &ssd
	}
	return s
}

func systemSmart(device, disk string) *Smart {
	switch runtime.GOOS {
	case "linux":
		out, err := run(10*time.Second, "udisksctl", "info", "-b", disk)
		if err != nil {
			return nil
		}
		for _, l := range strings.Split(string(out), "\n") {
			if k, v, ok := strings.Cut(strings.TrimSpace(l), ":"); ok && strings.TrimSpace(k) == "Drive" {
				obj := strings.Trim(strings.TrimSpace(v), "'")
				name := obj[strings.LastIndex(obj, "/")+1:]
				if name == "" {
					return nil
				}
				if d, err := run(10*time.Second, "udisksctl", "info", "-d", name); err == nil {
					return ParseUdisks(d)
				}
			}
		}
	case "windows":
		letter := strings.TrimRight(device, `:\`)
		if len(letter) != 1 {
			return nil
		}
		ps := `$n=(Get-Partition -DriveLetter ` + letter + `).DiskNumber; $p=Get-PhysicalDisk | Where-Object DeviceId -eq "$n"; ` +
			`$r=$p | Get-StorageReliabilityCounter -ErrorAction SilentlyContinue; ` +
			`[pscustomobject]@{Health="$($p.HealthStatus)";Op="$($p.OperationalStatus)";Media="$($p.MediaType)";Bus="$($p.BusType)";` +
			`Model=$p.FriendlyName;Serial=$p.SerialNumber;Temp=$r.Temperature;Wear=$r.Wear;Hours=$r.PowerOnHours;ReadErr=$r.ReadErrorsUncorrected} | ConvertTo-Json -Compress`
		if out, err := run(30*time.Second, "powershell", "-NoProfile", "-Command", ps); err == nil {
			return ParseWindowsDisk(out)
		}
	case "darwin":
		if out, err := run(10*time.Second, "diskutil", "info", disk); err == nil {
			return ParseDiskutil(out)
		}
	}
	return nil
}

// SmartctlInstalled reports whether smartmontools is installed.
func SmartctlInstalled() bool {
	_, err := exec.LookPath("smartctl")
	return err == nil
}
