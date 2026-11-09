package probe

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// MAC vendor names (IEEE OUI list).
//
// Added by Ghost, 2026-11-08, at Peter's request. Reports already carried MAC
// addresses (and --anonymize keeps only their vendor prefix, the OUI), but never
// said WHO that prefix belongs to. This resolves it to a company name, the same
// way pciids.go resolves PCI vendor/device IDs: read the standard hwdata
// locations lazily, and stay silent (empty names) if no list is installed.

// ouiPaths are searched in order; the first entry for a prefix wins. All of them
// ship with common packages (hwdata, ieee-data, nmap).
var ouiPaths = []string{
	"/usr/share/hwdata/oui.txt",
	"/usr/share/ieee-data/oui.txt",
	"/var/lib/ieee-data/oui.txt",
	"/usr/share/misc/oui.txt",
	"/usr/share/nmap/nmap-mac-prefixes",
}

var (
	// IEEE format:  "90-CD-B6   (hex)\t\tHon Hai Precision Ind. Co.,Ltd."
	ouiHexRe = regexp.MustCompile(`^([0-9A-Fa-f]{2})-([0-9A-Fa-f]{2})-([0-9A-Fa-f]{2})\s+\(hex\)\s+(\S.*)$`)
	// nmap format:  "90CDB6 Hon Hai Precision Ind."
	ouiNmapRe = regexp.MustCompile(`^([0-9A-Fa-f]{6})\s+(\S.*)$`)
	macHexRe  = regexp.MustCompile(`^[0-9a-f]{12}$`)
)

type ouiDB struct {
	vendors map[string]string // 6 lowercase hex digits -> vendor name
	once    sync.Once
}

var oui ouiDB

// parseOUI reads either list format and returns prefix -> vendor.
// The hwdata/IEEE files also contain "(base 16)" duplicates of every entry;
// those are skipped so a vendor name never starts with that marker.
func parseOUI(r io.Reader) map[string]string {
	out := make(map[string]string)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if m := ouiHexRe.FindStringSubmatch(line); m != nil {
			out[strings.ToLower(m[1]+m[2]+m[3])] = strings.TrimSpace(m[4])
			continue
		}
		if m := ouiNmapRe.FindStringSubmatch(line); m != nil && !strings.HasPrefix(m[2], "(") {
			out[strings.ToLower(m[1])] = strings.TrimSpace(m[2])
		}
	}
	return out
}

// LoadOUIDB lazily loads the vendor list from the first locations that exist.
func LoadOUIDB() {
	oui.once.Do(func() {
		oui.vendors = make(map[string]string)
		for _, p := range ouiPaths {
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			for k, v := range parseOUI(f) {
				if _, seen := oui.vendors[k]; !seen {
					oui.vendors[k] = v
				}
			}
			f.Close()
		}
	})
}

// normalizeMAC accepts "aa:bb:cc:dd:ee:ff", "AA-BB-CC-DD-EE-FF" or "aabbccddeeff"
// and returns 12 lowercase hex digits.
func normalizeMAC(mac string) (string, bool) {
	s := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(mac)))
	return s, macHexRe.MatchString(s)
}

// IsLocallyAdministered reports whether the MAC has the "locally administered"
// bit set. Such addresses are randomized (phones' private Wi-Fi addresses),
// virtual (VMs, containers, bridges) or software-assigned, so their prefix does
// NOT identify a manufacturer and no vendor should be shown for them.
func IsLocallyAdministered(mac string) bool {
	s, ok := normalizeMAC(mac)
	if !ok {
		return false
	}
	b := s[1] // low nibble of the first octet; bit 0x2 is the local bit
	return b == '2' || b == '3' || b == '6' || b == '7' || b == 'a' || b == 'b' || b == 'e' || b == 'f'
}

// LookupOUI returns the company that was assigned this MAC's vendor prefix, or
// "" if the MAC is malformed, locally administered, or not in any installed list.
func LookupOUI(mac string) string {
	s, ok := normalizeMAC(mac)
	if !ok || IsLocallyAdministered(mac) {
		return ""
	}
	LoadOUIDB()
	return oui.vendors[s[:6]]
}

// addMACInfo records what we can say about a MAC on a device's capabilities:
// the vendor name, or a note when the address is randomized/virtual.
func addMACInfo(caps map[string]string, mac string) {
	if caps == nil || mac == "" {
		return
	}
	if IsLocallyAdministered(mac) {
		caps["mac_note"] = "locally administered (randomized or virtual address, no vendor)"
		return
	}
	if v := LookupOUI(mac); v != "" {
		caps["mac_vendor"] = v
	}
}

// annotateNetworkMACs gives every network interface's MAC (and its vendor) to the
// hardware device behind it, so Ethernet NICs, USB adapters and the PCI side of
// Wi-Fi cards show "mac_address" and "mac_vendor" like the Wi-Fi PHY already did.
// sysRoot is "/sys" in real use; tests pass a fake tree.
//
// The device behind an interface is found by walking UP its real sysfs path until
// a component names a probed PCI/USB/platform device (so a virtio NIC resolves to
// its PCI parent). Interfaces that sit on a Bluetooth link (PAN) are skipped: their
// MAC belongs to the remote device or the link, not to a hardware device here,
// and attaching it to the Bluetooth entry would mislead (found on real hardware).
func annotateNetworkMACs(devs []Device, sysRoot string) {
	ifaces, err := os.ReadDir(filepath.Join(sysRoot, "class", "net"))
	if err != nil {
		return
	}
	for _, e := range ifaces {
		name := e.Name()
		if name == "lo" {
			continue
		}
		base := filepath.Join(sysRoot, "class", "net", name)
		mac := readSysFile(filepath.Join(base, "address"))
		if _, ok := normalizeMAC(mac); !ok || strings.Trim(mac, "0:") == "" {
			continue
		}
		link, err := os.Readlink(filepath.Join(base, "device"))
		if err != nil {
			continue // virtual interface (bridge, veth, tun): no hardware behind it
		}
		// Candidate path components, deepest first. Fall back to the link's own name if it can't be resolved.
		comps := []string{filepath.Base(link)}
		if real, err := filepath.EvalSymlinks(filepath.Join(base, "device")); err == nil {
			if strings.Contains(real, "/bluetooth/") {
				continue
			}
			comps = comps[:0]
			parts := strings.Split(real, "/")
			for i := len(parts) - 1; i >= 0; i-- {
				if parts[i] != "" {
					comps = append(comps, parts[i])
				}
			}
		}
		if i := matchNetworkDevice(devs, comps); i >= 0 {
			if devs[i].Capabilities == nil {
				devs[i].Capabilities = make(map[string]string)
			}
			c := devs[i].Capabilities
			if _, has := c["mac_address"]; !has {
				c["mac_address"] = mac
			}
			c["net_interface"] = name
			addMACInfo(c, mac)
		}
	}
}

// matchNetworkDevice returns the index of the first PCI/USB/platform device whose
// sysfs path ends in one of the components (tried in order). A USB interface name
// like "1-1:1.0" is reduced to its device "1-1".
func matchNetworkDevice(devs []Device, comps []string) int {
	for _, comp := range comps {
		if i := strings.Index(comp, ":1."); i > 0 && !strings.Contains(comp[:i], ":") {
			comp = comp[:i]
		}
		for i := range devs {
			switch devs[i].Bus {
			case "pci", "usb", "platform":
				if strings.HasSuffix(devs[i].Path, "/"+comp) {
					return i
				}
			}
		}
	}
	return -1
}
