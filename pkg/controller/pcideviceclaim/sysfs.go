package pcideviceclaim

import (
	"os"
	"path/filepath"
)

// sysBusPCI is the sysfs directory of the PCI bus. Unit tests point it at a temporary directory.
var sysBusPCI = "/sys/bus/pci"

func pciDriverPath(driver string) string {
	return filepath.Join(sysBusPCI, "drivers", driver)
}

func pciDevicePath(address string) string {
	return filepath.Join(sysBusPCI, "devices", address)
}

// writeSysfs writes value to an existing sysfs attribute.
func writeSysfs(path, value string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0200)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString(value)
	return err
}

// probeDevice asks the kernel to bind the device to a matching driver. The kernel honours the
// driver_override attribute of the device.
func probeDevice(address string) error {
	return writeSysfs(filepath.Join(sysBusPCI, "drivers_probe"), address)
}

// boundDriver returns the name of the driver bound to the device, or "" when no driver is bound.
func boundDriver(address string) string {
	link, err := os.Readlink(filepath.Join(pciDevicePath(address), "driver"))
	if err != nil {
		return ""
	}
	return filepath.Base(link)
}
