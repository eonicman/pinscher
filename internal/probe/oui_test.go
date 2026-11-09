package probe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setOUIForTest replaces the vendor list for one test (the real list is lazy-loaded once).
func setOUIForTest(t *testing.T, m map[string]string) {
	t.Helper()
	oui.once.Do(func() {})
	old := oui.vendors
	oui.vendors = m
	t.Cleanup(func() { oui.vendors = old })
}

func TestParseOUIFormats(t *testing.T) {
	ieee := "OUI/MA-L\t\t\tOrganization\n" +
		"90-CD-B6   (hex)\t\tHon Hai Precision Ind. Co.,Ltd.\n" +
		"90CDB6     (base 16)\t\tHon Hai Precision Ind. Co.,Ltd.\n" +
		"\t\t\t\tNo.66, Zhongshan Rd\n" +
		"78-28-CA   (hex)\t\tSonos, Inc.\n"
	got := parseOUI(strings.NewReader(ieee))
	if got["90cdb6"] != "Hon Hai Precision Ind. Co.,Ltd." || got["7828ca"] != "Sonos, Inc." {
		t.Errorf("IEEE format parsed wrong: %v", got)
	}
	if len(got) != 2 {
		t.Errorf("the '(base 16)' duplicate and address lines must be skipped, got %v", got)
	}
	nmap := "# comment\n00044B NVIDIA\n"
	if g := parseOUI(strings.NewReader(nmap)); g["00044b"] != "NVIDIA" {
		t.Errorf("nmap format parsed wrong: %v", g)
	}
}

func TestLookupOUINormalizes(t *testing.T) {
	setOUIForTest(t, map[string]string{"90cdb6": "Hon Hai Precision Ind. Co.,Ltd."})
	for _, mac := range []string{"90:cd:b6:88:f7:0b", "90-CD-B6-88-F7-0B", "90CDB688F70B", " 90:CD:B6:88:F7:0B "} {
		if v := LookupOUI(mac); v != "Hon Hai Precision Ind. Co.,Ltd." {
			t.Errorf("LookupOUI(%q) = %q", mac, v)
		}
	}
	for _, bad := range []string{"", "not a mac", "90:cd:b6", "90:cd:b6:88:f7:0b:00", "zz:zz:zz:zz:zz:zz"} {
		if v := LookupOUI(bad); v != "" {
			t.Errorf("LookupOUI(%q) = %q, want empty", bad, v)
		}
	}
}

func TestLocallyAdministeredGetsNoVendor(t *testing.T) {
	setOUIForTest(t, map[string]string{"926b0a": "Should Not Appear Inc."})
	for _, mac := range []string{"92:6b:0a:11:22:33", "02:00:00:00:00:01", "fa:16:3e:00:00:01", "06:aa:bb:cc:dd:ee", "ae:00:00:00:00:00"} {
		if !IsLocallyAdministered(mac) {
			t.Errorf("%s should be locally administered", mac)
		}
		if v := LookupOUI(mac); v != "" {
			t.Errorf("LookupOUI(%s) = %q, randomized/virtual addresses must not get a vendor", mac, v)
		}
	}
	for _, mac := range []string{"90:cd:b6:88:f7:0b", "00:04:4b:4b:4e:f5", "78:28:ca:06:5b:fe"} {
		if IsLocallyAdministered(mac) {
			t.Errorf("%s is a vendor-assigned address", mac)
		}
	}
	caps := map[string]string{}
	addMACInfo(caps, "92:6b:0a:11:22:33")
	if caps["mac_vendor"] != "" || !strings.Contains(caps["mac_note"], "locally administered") {
		t.Errorf("randomized MAC should get a note and no vendor: %v", caps)
	}
}

func TestAddMACInfo(t *testing.T) {
	setOUIForTest(t, map[string]string{"7828ca": "Sonos, Inc."})
	caps := map[string]string{}
	addMACInfo(caps, "78:28:ca:06:5b:fe")
	if caps["mac_vendor"] != "Sonos, Inc." {
		t.Errorf("mac_vendor = %q", caps["mac_vendor"])
	}
	addMACInfo(nil, "78:28:ca:06:5b:fe") // must not panic
	empty := map[string]string{}
	addMACInfo(empty, "11:22:33:44:55:66") // unknown prefix: say nothing
	if len(empty) != 0 {
		t.Errorf("unknown vendor should add nothing, got %v", empty)
	}
}

// A fake /sys tree: Ethernet on PCI, a randomized Wi-Fi interface on PCI, a USB adapter, a bridge and lo.
func TestAnnotateNetworkMACs(t *testing.T) {
	setOUIForTest(t, map[string]string{"90cdb6": "Hon Hai Precision Ind. Co.,Ltd.", "00044b": "NVIDIA"})
	root := t.TempDir()
	mk := func(iface, mac, deviceLink string) {
		d := filepath.Join(root, "class", "net", iface)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "address"), []byte(mac+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if deviceLink != "" {
			if err := os.Symlink(deviceLink, filepath.Join(d, "device")); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("lo", "00:00:00:00:00:00", "")
	mk("eth0", "90:cd:b6:88:f7:0b", "../../../0000:03:00.0")
	mk("wlan0", "92:6b:0a:11:22:33", "../../../0000:04:00.0")
	mk("usb0", "00:04:4b:4b:4e:f5", "../../../1-1:1.0")
	mk("br0", "90:cd:b6:00:00:01", "") // virtual: no hardware behind it
	devs := []Device{
		{Bus: "pci", Path: "/sys/bus/pci/devices/0000:03:00.0"},
		{Bus: "pci", Path: "/sys/bus/pci/devices/0000:04:00.0"},
		{Bus: "usb", Path: "/sys/bus/usb/devices/1-1"},
		{Bus: "pci", Path: "/sys/bus/pci/devices/0000:00:1f.2"},
	}
	annotateNetworkMACs(devs, root)
	if c := devs[0].Capabilities; c["mac_vendor"] != "Hon Hai Precision Ind. Co.,Ltd." || c["mac_address"] != "90:cd:b6:88:f7:0b" || c["net_interface"] != "eth0" {
		t.Errorf("ethernet not annotated: %v", c)
	}
	if c := devs[1].Capabilities; c["mac_vendor"] != "" || !strings.Contains(c["mac_note"], "locally administered") {
		t.Errorf("randomized wifi MAC should get a note, not a vendor: %v", c)
	}
	if c := devs[2].Capabilities; c["mac_vendor"] != "NVIDIA" || c["net_interface"] != "usb0" {
		t.Errorf("usb adapter not annotated: %v", c)
	}
	if devs[3].Capabilities != nil {
		t.Errorf("a device with no network interface must be untouched: %v", devs[3].Capabilities)
	}
	annotateNetworkMACs(devs, filepath.Join(root, "missing")) // no /sys/class/net: must not panic
}

// --anonymize keeps only the vendor prefix of a MAC; the vendor NAME is public information and must survive it.
func TestAnonymizeKeepsVendorName(t *testing.T) {
	r := &ProbeResult{Hostname: "secret-host", Devices: []Device{{
		Bus: "pci", Path: "/sys/bus/pci/devices/0000:03:00.0",
		Capabilities: map[string]string{"mac_address": "90:cd:b6:88:f7:0b", "mac_vendor": "Hon Hai Precision Ind. Co.,Ltd."},
	}}}
	r.Anonymize()
	c := r.Devices[0].Capabilities
	if c["mac_address"] != "90:cd:b6:xx:xx:xx" {
		t.Errorf("MAC should keep only the vendor prefix, got %q", c["mac_address"])
	}
	if c["mac_vendor"] != "Hon Hai Precision Ind. Co.,Ltd." {
		t.Errorf("vendor name must be kept, got %q", c["mac_vendor"])
	}
}

// Real directories so the symlink can be resolved: a virtio NIC resolves UP to its PCI parent, and a
// Bluetooth network link is skipped. (The Bluetooth case is the real bug found on Annie, 2026-11-08.)
func TestAnnotateNetworkMACsWalksUpAndSkipsBluetooth(t *testing.T) {
	setOUIForTest(t, map[string]string{"00163e": "Xensource, Inc.", "1094bb": "Apple, Inc."})
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	virtio := filepath.Join(root, "devices", "pci0000:00", "0000:00:03.0", "virtio0")
	btlink := filepath.Join(root, "devices", "pci0000:00", "0000:00:1d.0", "usb1", "1-1", "1-1:1.0", "bluetooth", "hci0", "hci0:11")
	must(os.MkdirAll(virtio, 0o755))
	must(os.MkdirAll(btlink, 0o755))
	for iface, v := range map[string][2]string{"eth0": {"00:16:3e:12:34:56", virtio}, "enp0s29u1u1u3": {"10:94:bb:f2:64:21", btlink}} {
		d := filepath.Join(root, "class", "net", iface)
		must(os.MkdirAll(d, 0o755))
		must(os.WriteFile(filepath.Join(d, "address"), []byte(v[0]+"\n"), 0o644))
		rel, err := filepath.Rel(d, v[1])
		must(err)
		must(os.Symlink(rel, filepath.Join(d, "device")))
	}
	devs := []Device{
		{Bus: "pci", Path: "/sys/bus/pci/devices/0000:00:03.0"},
		{Bus: "usb", Path: "/sys/bus/usb/devices/1-1"},
		{Bus: "bluetooth", Path: "/sys/class/bluetooth/hci0:11"},
	}
	annotateNetworkMACs(devs, root)
	if c := devs[0].Capabilities; c["net_interface"] != "eth0" || c["mac_vendor"] != "Xensource, Inc." {
		t.Errorf("virtio NIC should resolve up to its PCI parent: %v", c)
	}
	if devs[1].Capabilities != nil || devs[2].Capabilities != nil {
		t.Errorf("a Bluetooth network link must not annotate the USB controller or the Bluetooth entry: usb=%v bt=%v", devs[1].Capabilities, devs[2].Capabilities)
	}
}
