package probe

import (
	"fmt"
	"io/fs"
	"testing"
)

func TestIsUSBDeviceName(t *testing.T) {
	cases := map[string]bool{
		"1-2": true, "2-1.3": true, "4-1.3.4": true,
		"usb1": false, "1-0:1.0": false, "2-2:1.0": false, "4-1.4:2.0": false,
	}
	for name, want := range cases {
		if got := isUSBDeviceName(name); got != want {
			t.Errorf("isUSBDeviceName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestNoteUnreadable(t *testing.T) {
	r := &ProbeResult{}
	r.noteUnreadable("acpi", fmt.Errorf("cannot read ACPI bus: %w", fs.ErrNotExist))
	r.noteUnreadable("usb", nil)
	if len(r.Warnings) != 0 {
		t.Fatalf("missing/ok buses should not warn, got %v", r.Warnings)
	}
	r.noteUnreadable("pci", fmt.Errorf("cannot read PCI bus: %w", fs.ErrPermission))
	if len(r.Warnings) != 1 {
		t.Fatalf("want 1 warning for permission denied, got %v", r.Warnings)
	}
}

func TestKernelReleaseNonEmpty(t *testing.T) {
	if kernelRelease() == "" {
		t.Skip("no kernel release available on this platform")
	}
}
