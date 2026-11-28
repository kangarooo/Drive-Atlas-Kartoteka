use super::*;
use crate::catalog::{Drive, Entry};
use std::collections::HashMap;

fn by_id(items: &[Item]) -> HashMap<String, Item> {
    items.iter().map(|i| (i.id.clone(), i.clone())).collect()
}

#[test]
fn smartctl_ata() {
    let out = br#"{"smartctl":{"messages":[]},"device":{"protocol":"ATA"},"model_name":"WDC WD40EZRZ","serial_number":"WX1","rotation_rate":5400,
    "smart_status":{"passed":true},"temperature":{"current":41},"power_on_time":{"hours":52000},"power_cycle_count":900,
    "ata_smart_attributes":{"table":[{"id":5,"name":"Reallocated_Sector_Ct","value":200,"thresh":140,"raw":{"value":8}},
    {"id":197,"name":"Current_Pending_Sector","value":200,"thresh":0,"raw":{"value":0}},{"id":199,"name":"UDMA_CRC_Error_Count","value":200,"thresh":0,"raw":{"value":3}}]}}"#;
    let s = parse_smartctl(out).0.unwrap();
    assert_eq!((s.model.as_str(), s.ssd, s.reallocated, s.crc_errors, s.power_on_hours), ("WDC WD40EZRZ", Some(false), 8, 3, 52000));
    let items = by_id(&judge_smart(&s, Some(&Smart { reallocated: 2, crc_errors: 3, ..Default::default() })));
    assert_eq!(items["sectors"].level, BAD);
    assert!(items["sectors"].text.contains("6 more since last time"));
    assert_eq!((items["age"].level.as_str(), items["crc"].level.as_str(), items["temp"].level.as_str()), (WARN, INFO, OK));
}

#[test]
fn smartctl_nvme_and_usb() {
    let s = parse_smartctl(br#"{"device":{"protocol":"NVMe"},"model_name":"Samsung SSD 980","smart_status":{"passed":true},
    "nvme_smart_health_information_log":{"critical_warning":0,"temperature":38,"available_spare":100,"percentage_used":3,"data_units_written":20000000,"power_on_hours":1200,"unsafe_shutdowns":12,"media_errors":0}}"#)
    .0
    .unwrap();
    assert!(s.ssd == Some(true) && s.wear_percent == 3 && s.spare_percent == Some(100) && s.written_tb >= 10.0);
    let (none, msg) =
        parse_smartctl(br#"{"smartctl":{"messages":[{"string":"/dev/sdb: Unknown USB bridge [0x1234:0x5678]","severity":"error"}]}}"#);
    assert!(none.is_none() && msg.contains("USB bridge"));
}

#[test]
fn other_sources() {
    let u = parse_udisks(b"  org.freedesktop.UDisks2.Drive:\n    Model:  'ST2000'\n    RotationRate: 7200\n  org.freedesktop.UDisks2.Drive.Ata:\n    SmartEnabled: true\n    SmartFailing: false\n    SmartNumBadSectors: 0\n    SmartPowerOnSeconds: 36000000\n    SmartTemperature: 310.15\n").unwrap();
    assert_eq!((u.passed, u.temp_c, u.power_on_hours, u.ssd), (Some(true), 37, 10000, Some(false)));
    let w = parse_windows_disk(br#"{"Health":"Warning","Op":"Predictive Failure","Media":"HDD","Bus":"USB","Model":"Seagate","Serial":" S1 ","Temp":44,"Wear":null,"Hours":30000,"ReadErr":2}"#).unwrap();
    assert_eq!((w.passed, w.temp_c, w.uncorrect, w.serial.as_str()), (Some(false), 44, 2, "S1"));
    let m = parse_diskutil(b"   Device / Media Name:      APPLE SSD\n   Protocol:                 Apple Fabric\n   SMART Status:             Verified\n   Solid State:              Yes\n").unwrap();
    assert_eq!((m.passed, m.ssd), (Some(true), Some(true)));
}

#[test]
fn check_speed_and_history() {
    let cat = tempfile::tempdir().unwrap();
    let root = tempfile::tempdir().unwrap();
    let st = Store::open(cat.path()).unwrap();
    std::fs::write(root.path().join("a.txt"), b"hello").unwrap();
    let mtime =
        std::fs::metadata(root.path().join("a.txt")).unwrap().modified().unwrap().duration_since(std::time::UNIX_EPOCH).unwrap().as_secs()
            as i64;
    st.put_drive(Drive { id: "d".into(), label: "Test".into(), ..Default::default() }).unwrap();
    st.save_entries(
        "d",
        vec![
            Entry { path: "a.txt".into(), size: 5, mod_time: mtime, ..Default::default() },
            Entry { path: "gone.txt".into(), size: 9, ..Default::default() },
        ],
    )
    .unwrap();
    let d = st.drive("d").unwrap();
    let v = Volume {
        mount_point: root.path().to_string_lossy().into(),
        capacity: 100 << 30,
        free: 50 << 30,
        fs_type: "exfat".into(),
        ..Default::default()
    };
    let r = check(&st, &d, &v, Options { no_smart: true, ..Default::default() });
    let ids = by_id(&r.items);
    assert_eq!(
        (ids["write"].level.as_str(), ids["files"].level.as_str(), ids["fs"].level.as_str(), ids["space"].level.as_str()),
        (OK, WARN, INFO, OK),
        "{:?}",
        r.items
    );
    assert!(!root.path().join(".drive-atlas-writetest.tmp").exists());
    record_report(&st, &r, &v).unwrap();
    let sp = speed_test(root.path(), v.free, 8, &mut |_, _| {}).unwrap();
    assert!(sp.write_mbs > 0.0 && sp.read_mbs > 0.0);
    assert!(!root.path().join(SPEED_FILE).exists());
    append(&st, "d", Record { event: "speed".into(), speed: Some(sp.clone()), ..Default::default() }).unwrap();
    let slow = Speed { read_mbs: sp.read_mbs / 3.0, write_mbs: 1.0, ..Default::default() };
    append(&st, "d", Record { event: "speed".into(), speed: Some(slow), ..Default::default() }).unwrap();
    append(&st, "d", Record { event: "connect".into(), ..Default::default() }).unwrap();
    append(&st, "d", Record { event: "disconnect".into(), duration: 90.0, ..Default::default() }).unwrap();
    let hs = history(&st, "d").unwrap();
    assert_eq!(hs.len(), 5);
    assert_eq!(speed_trend(&hs).unwrap().level, WARN);
    let s = summarize_history(&hs);
    assert_eq!((s.connections, s.hours, s.speed_tests, s.checks), (1, 1.5, 2, 1));
}

#[test]
fn system_text_helpers() {
    let it = read_only_from_mounts("/dev/sdb1 /media/anna/My\\040Drive fuseblk ro,nosuid 0 0\n", "/media/anna/My Drive", "ntfs").unwrap();
    assert!(it.level == WARN && it.text.contains("chkdsk"));
    let u = usb_item(480.0, "spinning hard drive");
    assert!(u.level == INFO && u.text.contains("USB 2"));
    assert_eq!(
        kernel_error_item("blk_update_request: I/O error, dev sdb, sector 123\nusb 2-1: reset high-speed USB device\n", "sdb").level,
        WARN
    );
    use super::smart::linux_disk;
    assert_eq!(
        (linux_disk("/dev/nvme0n1p2"), linux_disk("/dev/sdc1"), linux_disk("/dev/mmcblk0p1")),
        ("/dev/nvme0n1".into(), "/dev/sdc".into(), "/dev/mmcblk0".into())
    );
}
