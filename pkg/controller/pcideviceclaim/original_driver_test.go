package pcideviceclaim

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/pcidevices/pkg/util/fakeclients"
)

// fakeDriverTree creates a minimal /sys/bus/pci tree with the given drivers and points sysBusPCI at it.
func fakeDriverTree(t *testing.T, address string, drivers ...string) string {
	t.Helper()
	assert := require.New(t)
	root := t.TempDir()
	assert.NoError(os.MkdirAll(filepath.Join(root, "devices", address), 0755))
	assert.NoError(os.WriteFile(filepath.Join(root, "drivers_probe"), nil, 0600))
	for _, driver := range drivers {
		assert.NoError(os.MkdirAll(filepath.Join(root, "drivers", driver), 0755))
		assert.NoError(os.WriteFile(filepath.Join(root, "drivers", driver, "bind"), nil, 0600))
	}
	orig := sysBusPCI
	sysBusPCI = root
	t.Cleanup(func() { sysBusPCI = orig })
	return root
}

func readSysfsFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(content)
}

func a2Device(originalDriver string) *v1beta1.PCIDevice {
	return &v1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "node1-00005e000",
			Annotations: map[string]string{v1beta1.PciDeviceDriver: originalDriver},
		},
		Status: v1beta1.PCIDeviceStatus{
			Address:  "0000:5e:00.0",
			VendorID: "10de",
			DeviceID: "25b6",
			NodeName: "node1",
		},
	}
}

func Test_bindDeviceToOriginalDriver(t *testing.T) {
	assert := require.New(t)
	pd := a2Device("nvidia")
	root := fakeDriverTree(t, pd.Status.Address, "nvidia")
	client := fake.NewSimpleClientset(pd)
	h := &Handler{pdClient: fakeclients.PCIDevicesClient(client.DevicesV1beta1().PCIDevices)}

	assert.NoError(h.bindDeviceToOriginalDriver(pd))
	assert.Equal(pd.Status.Address, readSysfsFile(t, filepath.Join(root, "drivers", "nvidia", "bind")))
	assert.Empty(readSysfsFile(t, filepath.Join(root, "drivers_probe")))

	updated, err := client.DevicesV1beta1().PCIDevices().Get(context.TODO(), pd.Name, metav1.GetOptions{})
	assert.NoError(err)
	assert.Equal("nvidia", updated.Status.KernelDriverInUse)
}

func Test_bindDeviceToOriginalDriverStaleAnnotation(t *testing.T) {
	assert := require.New(t)
	// the annotation still names the driver of the DPU that sat at this address before
	pd := a2Device("mlx5_core")
	root := fakeDriverTree(t, pd.Status.Address, "nvidia")
	// the kernel binds the matching driver when the device is probed
	assert.NoError(os.Symlink(filepath.Join(root, "drivers", "nvidia"), filepath.Join(root, "devices", pd.Status.Address, "driver")))
	client := fake.NewSimpleClientset(pd)
	h := &Handler{pdClient: fakeclients.PCIDevicesClient(client.DevicesV1beta1().PCIDevices)}

	assert.NoError(h.bindDeviceToOriginalDriver(pd), "a stale original driver must not block the claim removal")
	assert.Equal(pd.Status.Address, readSysfsFile(t, filepath.Join(root, "drivers_probe")))

	updated, err := client.DevicesV1beta1().PCIDevices().Get(context.TODO(), pd.Name, metav1.GetOptions{})
	assert.NoError(err)
	assert.Equal("nvidia", updated.Annotations[v1beta1.PciDeviceDriver])
	assert.Equal("nvidia", updated.Status.KernelDriverInUse)
}

func Test_bindDeviceToOriginalDriverStaleAnnotationNoDriver(t *testing.T) {
	assert := require.New(t)
	pd := a2Device("mlx5_core")
	root := fakeDriverTree(t, pd.Status.Address)
	client := fake.NewSimpleClientset(pd)
	h := &Handler{pdClient: fakeclients.PCIDevicesClient(client.DevicesV1beta1().PCIDevices)}

	// no driver matches the device: it stays unbound and the stale annotation is cleared
	assert.NoError(h.bindDeviceToOriginalDriver(pd))
	assert.Equal(pd.Status.Address, readSysfsFile(t, filepath.Join(root, "drivers_probe")))

	updated, err := client.DevicesV1beta1().PCIDevices().Get(context.TODO(), pd.Name, metav1.GetOptions{})
	assert.NoError(err)
	assert.Equal("", updated.Annotations[v1beta1.PciDeviceDriver])
	assert.Equal("", updated.Status.KernelDriverInUse)
}

func Test_removeVFIODynamicID(t *testing.T) {
	assert := require.New(t)
	pd := a2Device("")
	root := fakeDriverTree(t, pd.Status.Address, vfioPCIDriver)
	removeIDFile := filepath.Join(root, "drivers", vfioPCIDriver, "remove_id")
	assert.NoError(os.WriteFile(removeIDFile, nil, 0600))

	removeVFIODynamicID(pd)
	assert.Equal("10de 25b6", readSysfsFile(t, removeIDFile))
}
