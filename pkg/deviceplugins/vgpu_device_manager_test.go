package deviceplugins

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"kubevirt.io/kubevirt/pkg/util"
	pluginapi "kubevirt.io/kubevirt/pkg/virt-handler/device-manager/deviceplugin/v1beta1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

func Test_VGPUPrefix_Contract(t *testing.T) {
	assert := require.New(t)
	// VGPUPrefix must remain MDEV_PCI_RESOURCE to preserve KubeVirt and running VM launcher contracts
	assert.Equal("MDEV_PCI_RESOURCE", VGPUPrefix)
}

func Test_VGPUDevicePlugin_Allocate_Fallback(t *testing.T) {
	assert := require.New(t)
	tmpDir := t.TempDir()

	mdevDir := filepath.Join(tmpDir, v1beta1.MdevRoot)
	pciDir := filepath.Join(tmpDir, v1beta1.SysDevRoot)

	// Setup Case A: Legacy mdev device exists
	err := os.MkdirAll(mdevDir, 0755)
	assert.NoError(err)
	mdevDevID := "mdev-uuid-1"
	err = os.MkdirAll(filepath.Join(mdevDir, mdevDevID), 0755)
	assert.NoError(err)

	// Setup Case B: Modern SR-IOV VF device exists
	err = os.MkdirAll(pciDir, 0755)
	assert.NoError(err)
	pciDevID := "0000:d8:00.4"
	err = os.MkdirAll(filepath.Join(pciDir, pciDevID), 0755)
	assert.NoError(err)

	// Setup Case C: Non-existent device
	missingDevID := "missing-dev-3"

	dp := &VGPUDevicePlugin{
		resourceName: "nvidia.com/GRID_T4-16Q",
		deviceRoot:   tmpDir,
	}

	req := &pluginapi.AllocateRequest{
		ContainerRequests: []*pluginapi.ContainerAllocateRequest{
			{
				DevicesIDs: []string{mdevDevID, pciDevID, missingDevID},
			},
		},
	}

	resp, err := dp.Allocate(context.Background(), req)
	assert.NoError(err)
	assert.Len(resp.ContainerResponses, 1)
	assert.Len(resp.ContainerResponses[0].Devices, 2, "expected 2 valid devices allocated (mdev and pci fallback)")
	mdevEnv := util.ResourceNameToEnvVar(VGPUPrefix, dp.resourceName)
	pciEnv := util.ResourceNameToEnvVar(PCIResourcePrefix, dp.resourceName)
	// UUIDs must only be in MDEV_PCI_RESOURCE, and PCI addresses must only be in PCI_RESOURCE
	assert.Contains(resp.ContainerResponses[0].Envs[mdevEnv], mdevDevID)
	assert.NotContains(resp.ContainerResponses[0].Envs[mdevEnv], pciDevID)
	assert.Contains(resp.ContainerResponses[0].Envs[pciEnv], pciDevID)
	assert.NotContains(resp.ContainerResponses[0].Envs[pciEnv], mdevDevID)
}

func Test_getVGPUDevicePath(t *testing.T) {
	assert := require.New(t)
	tmpDir := t.TempDir()

	mdevDir := filepath.Join(tmpDir, v1beta1.MdevRoot)
	pciDir := filepath.Join(tmpDir, v1beta1.SysDevRoot)

	// Case 1: Legacy mdev device exists
	mdevDevID := "mdev-uuid-1"
	err := os.MkdirAll(filepath.Join(mdevDir, mdevDevID), 0755)
	assert.NoError(err)

	path, isPCI, err := getVGPUDevicePath(tmpDir, mdevDevID)
	assert.NoError(err)
	assert.False(isPCI)
	assert.Equal(filepath.Join(mdevDir, mdevDevID), path)

	// Case 2: Modern SR-IOV VF device exists
	pciDevID := "0000:d8:00.4"
	err = os.MkdirAll(filepath.Join(pciDir, pciDevID), 0755)
	assert.NoError(err)

	path, isPCI, err = getVGPUDevicePath(tmpDir, pciDevID)
	assert.NoError(err)
	assert.True(isPCI)
	assert.Equal(filepath.Join(pciDir, pciDevID), path)

	// Case 3: Device missing from both
	_, _, err = getVGPUDevicePath(tmpDir, "missing-dev")
	assert.Error(err)
}

func Test_NewVGPUDevicePlugin_Fallback(t *testing.T) {
	assert := require.New(t)

	// When mdev does not exist on host (standard modern node),
	// NewVGPUDevicePlugin should fallback to SysDevRoot
	dp := NewVGPUDevicePlugin(context.Background(), []string{"0000:d8:00.4"}, "nvidia.com/NVIDIA_A2-8Q")
	assert.NotNil(dp)
	if _, err := os.Stat(filepath.Join(util.HostRootMount, v1beta1.MdevRoot)); err != nil {
		assert.Equal(v1beta1.SysDevRoot, dp.devicePath, "expected SysDevRoot fallback when MdevRoot does not exist")
	} else {
		assert.Equal(v1beta1.MdevRoot, dp.devicePath, "expected MdevRoot when it exists on host")
	}
	assert.Equal("nvidia.com/NVIDIA_A2-8Q", dp.resourceName)
	assert.Len(dp.devs, 1)
	assert.Equal("0000:d8:00.4", dp.devs[0].ID)
}
