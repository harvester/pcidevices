package deviceplugins

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	pluginapi "kubevirt.io/kubevirt/pkg/virt-handler/device-manager/deviceplugin/v1beta1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

func Test_IsDeviceReady_VGPU(t *testing.T) {
	assert := assert.New(t)
	tmpDir := t.TempDir()

	pciAddress := "0000:d8:00.4"
	devDir := filepath.Join(tmpDir, pciAddress)
	nvidiaDir := filepath.Join(devDir, "nvidia")
	err := os.MkdirAll(nvidiaDir, 0750)
	require.NoError(t, err)

	currentVGPUTypeFile := filepath.Join(nvidiaDir, "current_vgpu_type")

	// 1. When current_vgpu_type is "0" (unprofiled after reboot) -> not ready
	err = os.WriteFile(currentVGPUTypeFile, []byte("0\n"), 0600)
	require.NoError(t, err)
	handler := &DeviceUtilsHandler{}
	assert.False(handler.IsDeviceReady(tmpDir, pciAddress, true), "vGPU with current_vgpu_type=0 should be unready")

	// 2. When current_vgpu_type is empty -> not ready
	err = os.WriteFile(currentVGPUTypeFile, []byte(""), 0600)
	require.NoError(t, err)
	assert.False(handler.IsDeviceReady(tmpDir, pciAddress, true), "vGPU with empty current_vgpu_type should be unready")

	// 3. When current_vgpu_type is "123" (profile configured) -> ready
	err = os.WriteFile(currentVGPUTypeFile, []byte("123\n"), 0600)
	require.NoError(t, err)
	assert.True(handler.IsDeviceReady(tmpDir, pciAddress, true), "vGPU with valid profile should be ready")

	// 4. Non-existent device -> not ready
	assert.False(handler.IsDeviceReady(tmpDir, "0000:99:99.9", true), "non-existent device should be unready")
}

func Test_IsDeviceReady_StandardPCI(t *testing.T) {
	assert := assert.New(t)
	tmpDir := t.TempDir()

	pciAddress := "0000:01:00.0"
	devDir := filepath.Join(tmpDir, pciAddress)
	err := os.MkdirAll(devDir, 0750)
	require.NoError(t, err)

	handler := &DeviceUtilsHandler{}

	// 1. Without driver link -> not ready
	assert.False(handler.IsDeviceReady(tmpDir, pciAddress, false), "device without driver should be unready")

	// 2. With driver link pointing to igb (non-vfio) -> not ready
	igbDriverDir := filepath.Join(tmpDir, "drivers", "igb")
	err = os.MkdirAll(igbDriverDir, 0750)
	require.NoError(t, err)
	err = os.Symlink(igbDriverDir, filepath.Join(devDir, "driver"))
	require.NoError(t, err)
	assert.False(handler.IsDeviceReady(tmpDir, pciAddress, false), "device bound to igb should be unready")

	// 3. With driver link pointing to vfio-pci -> ready
	err = os.Remove(filepath.Join(devDir, "driver"))
	require.NoError(t, err)
	vfioDriverDir := filepath.Join(tmpDir, "drivers", "vfio-pci")
	err = os.MkdirAll(vfioDriverDir, 0750)
	require.NoError(t, err)
	err = os.Symlink(vfioDriverDir, filepath.Join(devDir, "driver"))
	require.NoError(t, err)
	assert.True(handler.IsDeviceReady(tmpDir, pciAddress, false), "device bound to vfio-pci should be ready")
}

type mockDeviceHandler struct {
	DeviceUtilsHandler
	readyMap map[string]bool
}

func (m *mockDeviceHandler) IsDeviceReady(_ string, pciAddress string, _ bool) bool {
	if m.readyMap != nil {
		return m.readyMap[pciAddress]
	}
	return false
}

func Test_PCIDevicePlugin_CreateAndAdd_UnreadyDevice(t *testing.T) {
	assert := assert.New(t)

	// Save original Handler and restore after test
	origHandler := Handler
	defer func() { Handler = origHandler }()

	pciAddr := "0000:d8:00.5"
	Handler = &mockDeviceHandler{
		readyMap: map[string]bool{
			pciAddr: false, // Unready on boot
		},
	}

	pds := []*v1beta1.PCIDevice{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "test-dev"},
			Status: v1beta1.PCIDeviceStatus{
				Address:      pciAddr,
				IOMMUGroup:   "153",
				ResourceName: "nvidia.com/A2-8Q",
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Create with unready device: initial health must be Unhealthy
	dp := Create(ctx, "nvidia.com/A2-8Q", pciAddr, pds, true)
	require.NotNil(t, dp)
	require.Len(t, dp.devs, 1)
	assert.Equal(pluginapi.Unhealthy, dp.devs[0].Health, "expected unready device to remain Unhealthy on Create")

	// 2. AddDevice with unready device
	pciAddr2 := "0000:d8:00.6"
	pd2 := &v1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "test-dev-2"},
		Status: v1beta1.PCIDeviceStatus{
			Address:      pciAddr2,
			IOMMUGroup:   "154",
			ResourceName: "nvidia.com/A2-8Q",
		},
	}
	pdc2 := &v1beta1.PCIDeviceClaim{
		Spec: v1beta1.PCIDeviceClaimSpec{
			Address: pciAddr2,
		},
	}

	err := dp.AddDevice(pd2, pdc2, true)
	require.NoError(t, err)
	require.Len(t, dp.devs, 2)
	assert.Equal(pluginapi.Unhealthy, dp.devs[1].Health, "expected unready device to remain Unhealthy on AddDevice")
}

func Test_PCIDevicePlugin_CreateAndAdd_ReadyDevice(t *testing.T) {
	assert := assert.New(t)

	origHandler := Handler
	defer func() { Handler = origHandler }()

	pciAddr := "0000:d8:00.4"
	Handler = &mockDeviceHandler{
		readyMap: map[string]bool{
			pciAddr: true, // Device is ready
		},
	}

	pds := []*v1beta1.PCIDevice{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "test-dev"},
			Status: v1beta1.PCIDeviceStatus{
				Address:      pciAddr,
				IOMMUGroup:   "152",
				ResourceName: "nvidia.com/A2-8Q",
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dp := Create(ctx, "nvidia.com/A2-8Q", pciAddr, pds, true)
	require.NotNil(t, dp)
	require.Len(t, dp.devs, 1)
	assert.Equal(pluginapi.Healthy, dp.devs[0].Health, "expected ready device to be initialized as Healthy")
}
