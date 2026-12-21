package board

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/jescarri/electro-bench/internal/benchconfig"
)

// USBPort is a serial port behind a USB adapter.
type USBPort struct {
	Dev string // such as /dev/ttyUSB0; may change every time the board is plugged in
	benchconfig.USB
}

// USBPorts lists the USB serial ports below a sysfs folder, normally /sys.
func USBPorts(sysfs string) ([]USBPort, error) {
	var ports []USBPort
	for _, kind := range []string{"ttyUSB*", "ttyACM*"} {
		found, err := filepath.Glob(filepath.Join(sysfs, "class/tty", kind))
		if err != nil {
			return nil, err
		}
		for _, tty := range found {
			dir, err := filepath.EvalSymlinks(filepath.Join(tty, "device"))
			if err != nil {
				continue // unplugged just now
			}
			// The USB device is a few folders above the port; it is the first one with a vendor ID.
			for ; len(dir) > 1; dir = filepath.Dir(dir) {
				if vendor := attribute(dir, "idVendor"); vendor != "" {
					ports = append(ports, USBPort{Dev: "/dev/" + filepath.Base(tty), USB: benchconfig.USB{
						Vendor: vendor, Product: attribute(dir, "idProduct"), Serial: attribute(dir, "serial"), Path: filepath.Base(dir)}})
					break
				}
			}
		}
	}
	return ports, nil
}

func attribute(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func matches(want benchconfig.USB, port USBPort) bool {
	return want.Vendor == port.Vendor && want.Product == port.Product &&
		(want.Serial == "" || want.Serial == port.Serial) && (want.Path == "" || want.Path == port.Path)
}

// resetUSB resets the adapter's USB connection. The device file goes away and comes back.
func resetUSB(sysfs string, p USBPort) error {
	dir := filepath.Join(sysfs, "bus/usb/devices", p.Path)
	bus, err1 := strconv.Atoi(attribute(dir, "busnum"))
	dev, err2 := strconv.Atoi(attribute(dir, "devnum"))
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	f, err := os.OpenFile(fmt.Sprintf("/dev/bus/usb/%03d/%03d", bus, dev), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	const usbdevfsReset = 'U'<<8 | 20
	return errors.Join(unix.IoctlSetInt(int(f.Fd()), usbdevfsReset, 0), f.Close())
}
