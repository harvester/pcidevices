package pcideviceclaim

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

// fakeSysBusPCI creates a minimal /sys/bus/pci tree and points sysBusPCI at it.
func fakeSysBusPCI(t *testing.T, address string) string {
	t.Helper()
	root := t.TempDir()
	assert := require.New(t)
	for _, dir := range []string{
		filepath.Join(root, "devices", address),
		filepath.Join(root, "drivers", vfioPCIDriver),
	} {
		assert.NoError(os.MkdirAll(dir, 0755))
	}
	for _, file := range []string{
		filepath.Join(root, "drivers_probe"),
		filepath.Join(root, "devices", address, "driver_override"),
		filepath.Join(root, "drivers", vfioPCIDriver, "new_id"),
		filepath.Join(root, "drivers", vfioPCIDriver, "bind"),
	} {
		assert.NoError(os.WriteFile(file, nil, 0600))
	}
	orig := sysBusPCI
	sysBusPCI = root
	t.Cleanup(func() { sysBusPCI = orig })
	return root
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(content)
}

func Test_bindDeviceToVFIOPCIDriverUsesDriverOverride(t *testing.T) {
	assert := require.New(t)
	address := "0000:01:00.0"
	root := fakeSysBusPCI(t, address)
	pd := &v1beta1.PCIDevice{
		Status: v1beta1.PCIDeviceStatus{
			Address:  address,
			VendorID: "10de",
			DeviceID: "25b6",
		},
	}

	// the fake tree never binds the device, so both the driver_override and the new_id paths run
	err := bindDeviceToVFIOPCIDriver(pd)
	assert.Error(err)
	assert.Equal(vfioPCIDriver, readFile(t, filepath.Join(root, "devices", address, "driver_override")))
	assert.Equal(address, readFile(t, filepath.Join(root, "drivers_probe")))
	assert.Equal("10de 25b6", readFile(t, filepath.Join(root, "drivers", vfioPCIDriver, "new_id")))
	assert.Equal(address, readFile(t, filepath.Join(root, "drivers", vfioPCIDriver, "bind")))
}

func Test_bindDeviceToVFIOPCIDriverAlreadyBound(t *testing.T) {
	assert := require.New(t)
	address := "0000:01:00.0"
	root := fakeSysBusPCI(t, address)
	assert.NoError(os.Symlink(filepath.Join(root, "devices", address), filepath.Join(root, "drivers", vfioPCIDriver, address)))
	pd := &v1beta1.PCIDevice{Status: v1beta1.PCIDeviceStatus{Address: address}}

	assert.NoError(bindDeviceToVFIOPCIDriver(pd))
	assert.Empty(readFile(t, filepath.Join(root, "devices", address, "driver_override")))
	assert.Empty(readFile(t, filepath.Join(root, "drivers_probe")))
}

func Test_clearDriverOverride(t *testing.T) {
	assert := require.New(t)
	address := "0000:01:00.0"
	root := fakeSysBusPCI(t, address)
	overrideFile := filepath.Join(root, "devices", address, "driver_override")

	// the kernel clears driver_override when a newline is written to it
	assert.NoError(clearDriverOverride(address))
	assert.Equal("\n", readFile(t, overrideFile))

	// a device without a driver_override attribute is not an error
	assert.NoError(clearDriverOverride("0000:02:00.0"))
}

func Test_boundDriver(t *testing.T) {
	assert := require.New(t)
	address := "0000:01:00.0"
	root := fakeSysBusPCI(t, address)
	assert.Equal("", boundDriver(address))

	assert.NoError(os.Symlink(filepath.Join(root, "drivers", vfioPCIDriver), filepath.Join(root, "devices", address, "driver")))
	assert.Equal(vfioPCIDriver, boundDriver(address))
}
