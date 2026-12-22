package deviceplugins

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	pluginapi "kubevirt.io/kubevirt/pkg/virt-handler/device-manager/deviceplugin/v1beta1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

func Test_checkDeviceHealth_vGPU(t *testing.T) {
	assert := require.New(t)
	tmpDir := t.TempDir()

	pciAddress := "0000:d8:00.4"
	pciDev := &PCIDevice{
		pciID:      pciAddress,
		pciAddress: pciAddress,
		isVGPU:     true,
	}

	dp := NewPCIDevicePlugin(context.Background(), []*PCIDevice{pciDev}, "nvidia.com/NVIDIA_A2-8Q")
	dp.SetSysDevRoot(tmpDir)

	// Case 1: VF path does not exist yet (node just rebooted)
	assert.Equal(pluginapi.Unhealthy, dp.checkDeviceHealth(pciDev), "expected Unhealthy when VF sysfs path does not exist")

	// Case 2: nvidia directory exists, but current_vgpu_type file is missing
	vfNvidiaDir := filepath.Join(tmpDir, pciAddress, "nvidia")
	err := os.MkdirAll(vfNvidiaDir, 0755)
	assert.NoError(err)
	assert.Equal(pluginapi.Unhealthy, dp.checkDeviceHealth(pciDev), "expected Unhealthy when current_vgpu_type file does not exist")

	// Case 3: current_vgpu_type is "0" (unprofiled / unconfigured)
	vgpuTypeFile := filepath.Join(vfNvidiaDir, v1beta1.CurrentVGPUType)
	err = os.WriteFile(vgpuTypeFile, []byte("0\n"), 0600)
	assert.NoError(err)
	assert.Equal(pluginapi.Unhealthy, dp.checkDeviceHealth(pciDev), "expected Unhealthy when current_vgpu_type is 0")

	// Case 4: current_vgpu_type is empty
	err = os.WriteFile(vgpuTypeFile, []byte(""), 0600)
	assert.NoError(err)
	assert.Equal(pluginapi.Unhealthy, dp.checkDeviceHealth(pciDev), "expected Unhealthy when current_vgpu_type is empty")

	// Case 5: current_vgpu_type is configured with a valid profile ID (e.g. 747)
	err = os.WriteFile(vgpuTypeFile, []byte("747\n"), 0600)
	assert.NoError(err)
	assert.Equal(pluginapi.Healthy, dp.checkDeviceHealth(pciDev), "expected Healthy when current_vgpu_type is valid profile ID")

	// Case 6: Profile dropped back to 0
	err = os.WriteFile(vgpuTypeFile, []byte("0\n"), 0600)
	assert.NoError(err)
	assert.Equal(pluginapi.Unhealthy, dp.checkDeviceHealth(pciDev), "expected Unhealthy when current_vgpu_type reverts to 0")
}

func Test_checkDeviceHealth_RegularPCI(t *testing.T) {
	assert := require.New(t)
	tmpDir := t.TempDir()

	pciAddress := "0000:03:00.0"
	iommuGroup := "25"
	pciDev := &PCIDevice{
		pciID:      pciAddress,
		pciAddress: pciAddress,
		iommuGroup: iommuGroup,
		isVGPU:     false,
	}

	dp := NewPCIDevicePlugin(context.Background(), []*PCIDevice{pciDev}, "intel.com/X550")
	dp.deviceRoot = tmpDir
	dp.devicePath = "vfio"

	// Case 1: VFIO device node does not exist
	assert.Equal(pluginapi.Unhealthy, dp.checkDeviceHealth(pciDev), "expected Unhealthy when /dev/vfio/<group> does not exist")

	// Case 2: VFIO device node exists
	vfioDir := filepath.Join(tmpDir, "vfio")
	err := os.MkdirAll(vfioDir, 0755)
	assert.NoError(err)
	vfioNode := filepath.Join(vfioDir, iommuGroup)
	err = os.WriteFile(vfioNode, []byte(""), 0600)
	assert.NoError(err)
	assert.Equal(pluginapi.Healthy, dp.checkDeviceHealth(pciDev), "expected Healthy when /dev/vfio/<group> exists")
}

func Test_Create_DoesNotMarkHealthyPrematurely(t *testing.T) {
	assert := require.New(t)

	pd := &v1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name: "hv1-0000d8004",
			Labels: map[string]string{
				v1beta1.ParentSRIOVGPUDeviceLabel: "hv1-0000d8000",
			},
		},
		Status: v1beta1.PCIDeviceStatus{
			Address:    "0000:d8:00.4",
			IOMMUGroup: "153",
		},
	}

	dp := Create(context.Background(), "nvidia.com/NVIDIA_A2-8Q", pd.Status.Address, []*v1beta1.PCIDevice{pd})
	assert.NotNil(dp)
	assert.Len(dp.devs, 1)
	// Devices must start Unhealthy until healthCheck() validates them
	assert.Equal(pluginapi.Unhealthy, dp.devs[0].Health, "newly created device plugin must not mark devices healthy prematurely")
	assert.True(dp.pcidevs[0].isVGPU, "expected isVGPU to be true from ParentSRIOVGPUDeviceLabel")
}

func Test_AddDevice_HealthAware(t *testing.T) {
	assert := require.New(t)
	tmpDir := t.TempDir()

	pciAddress := "0000:d8:00.5"
	pd := &v1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name: "hv1-0000d8005",
			Labels: map[string]string{
				v1beta1.ParentSRIOVGPUDeviceLabel: "hv1-0000d8000",
			},
		},
		Status: v1beta1.PCIDeviceStatus{
			Address:      pciAddress,
			IOMMUGroup:   "154",
			ResourceName: "nvidia.com/NVIDIA_A2-8Q",
		},
	}
	pdc := &v1beta1.PCIDeviceClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: "hv1-0000d8005",
			Annotations: map[string]string{
				v1beta1.SkipVFIOBindingAnnotationKey: "true",
			},
		},
		Spec: v1beta1.PCIDeviceClaimSpec{
			Address: pciAddress,
		},
	}

	dp := NewPCIDevicePlugin(context.Background(), []*PCIDevice{}, "nvidia.com/NVIDIA_A2-8Q")
	dp.SetSysDevRoot(tmpDir)

	// Add unprofiled vGPU (file doesn't exist)
	err := dp.AddDevice(pd, pdc)
	assert.NoError(err)
	assert.Len(dp.devs, 1)
	assert.Equal(pluginapi.Unhealthy, dp.devs[0].Health, "device without configured profile must remain Unhealthy")

	// Set up configured profile in sysfs
	vfNvidiaDir := filepath.Join(tmpDir, pciAddress, "nvidia")
	err = os.MkdirAll(vfNvidiaDir, 0755)
	assert.NoError(err)
	err = os.WriteFile(filepath.Join(vfNvidiaDir, v1beta1.CurrentVGPUType), []byte("747\n"), 0600)
	assert.NoError(err)

	// Now check health returns Healthy
	assert.Equal(pluginapi.Healthy, dp.checkDeviceHealth(dp.pcidevs[0]))
}

func Test_healthCheck_DynamicPolling(t *testing.T) {
	assert := require.New(t)
	tmpDir := t.TempDir()

	pciAddress := "0000:d8:00.4"
	pciDev := &PCIDevice{
		pciID:      pciAddress,
		pciAddress: pciAddress,
		isVGPU:     true,
	}

	dp := NewPCIDevicePlugin(context.Background(), []*PCIDevice{pciDev}, "nvidia.com/NVIDIA_A2-8Q")
	dp.SetSysDevRoot(tmpDir)
	dp.deviceRoot = tmpDir
	dp.SetHealthCheckInterval(50 * time.Millisecond)

	// Mock sysfs directory with profile unconfigured (0)
	vfNvidiaDir := filepath.Join(tmpDir, pciAddress, "nvidia")
	err := os.MkdirAll(vfNvidiaDir, 0755)
	assert.NoError(err)
	vgpuTypeFile := filepath.Join(vfNvidiaDir, v1beta1.CurrentVGPUType)
	err = os.WriteFile(vgpuTypeFile, []byte("0\n"), 0600)
	assert.NoError(err)

	// Mock socket path directory for watcher
	sockDir := filepath.Join(tmpDir, "sockets")
	err = os.MkdirAll(sockDir, 0755)
	assert.NoError(err)
	dp.socketPath = filepath.Join(sockDir, "test.sock")
	err = os.WriteFile(dp.socketPath, []byte(""), 0600)
	assert.NoError(err)

	stopChan := make(chan struct{})
	dp.stop = stopChan

	errChan := make(chan error, 1)
	go func() {
		errChan <- dp.healthCheck()
	}()

	// Device starts as Unhealthy, no message should be received yet
	select {
	case h := <-dp.health:
		t.Fatalf("unexpected early health message: %v", h)
	case <-time.After(120 * time.Millisecond):
		// Expected: no healthy signal sent while profile is 0
	}

	// Now controller configures profile (747)
	err = os.WriteFile(vgpuTypeFile, []byte("747\n"), 0600)
	assert.NoError(err)

	// Ticker should detect the change and send Healthy
	select {
	case h := <-dp.health:
		assert.Equal(pciAddress, h.DevID)
		assert.Equal(pluginapi.Healthy, h.Health)
		// Update dp.devs to reflect new state
		for _, dev := range dp.devs {
			if dev.ID == h.DevID {
				dev.Health = h.Health
			}
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for health check ticker to detect profile configuration")
	}

	// Now profile drops back to 0
	err = os.WriteFile(vgpuTypeFile, []byte("0\n"), 0600)
	assert.NoError(err)

	// Ticker should detect the change and send Unhealthy
	select {
	case h := <-dp.health:
		assert.Equal(pciAddress, h.DevID)
		assert.Equal(pluginapi.Unhealthy, h.Health)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for health check ticker to detect profile removal")
	}

	close(stopChan)
	select {
	case err := <-errChan:
		assert.NoError(err)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("healthCheck did not terminate after stopChan was closed")
	}
}

func Test_isVGPUDevice(t *testing.T) {
	assert := require.New(t)
	label := map[string]string{v1beta1.ParentSRIOVGPUDeviceLabel: "hv1-0000d8000"}

	assert.True(isVGPUDevice(&v1beta1.PCIDevice{ObjectMeta: metav1.ObjectMeta{Labels: label}}, nil))
	assert.True(isVGPUDevice(&v1beta1.PCIDevice{}, &v1beta1.PCIDeviceClaim{ObjectMeta: metav1.ObjectMeta{Labels: label}}))
	// skip-vfio-binding alone is not vGPU identity
	assert.False(isVGPUDevice(&v1beta1.PCIDevice{}, &v1beta1.PCIDeviceClaim{ObjectMeta: metav1.ObjectMeta{
		Annotations: map[string]string{v1beta1.SkipVFIOBindingAnnotationKey: ""},
	}}))
	assert.False(isVGPUDevice(&v1beta1.PCIDevice{}, nil))
}
