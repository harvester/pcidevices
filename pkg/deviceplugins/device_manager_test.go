package deviceplugins

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	pluginapi "kubevirt.io/kubevirt/pkg/virt-handler/device-manager/deviceplugin/v1beta1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

func newTestPD(address, iommuGroup string) (*v1beta1.PCIDevice, *v1beta1.PCIDeviceClaim) {
	pd := &v1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "hv1-" + address},
		Status: v1beta1.PCIDeviceStatus{
			Address:      address,
			IOMMUGroup:   iommuGroup,
			ResourceName: "vendor.com/DEV",
		},
	}
	pdc := &v1beta1.PCIDeviceClaim{Spec: v1beta1.PCIDeviceClaimSpec{Address: address}}
	return pd, pdc
}

// A device re-added at the same address with a different IOMMU group (e.g. a
// recreated SR-IOV VF) must not keep the stale group in Allocate.
func Test_AddDevice_RefreshesIOMMUGroupOnAddressReuse(t *testing.T) {
	assert := require.New(t)
	dp := NewPCIDevicePlugin(context.Background(), nil, "vendor.com/DEV")

	pd, pdc := newTestPD("0000:03:10.1", "25")
	assert.NoError(dp.AddDevice(pd, pdc))
	assert.Equal("25", dp.snapshotIOMMUMap()["0000:03:10.1"])
	assert.Len(dp.snapshotDevices(), 1)

	// same address, new IOMMU group
	pd, pdc = newTestPD("0000:03:10.1", "31")
	assert.NoError(dp.AddDevice(pd, pdc))
	assert.Equal("31", dp.snapshotIOMMUMap()["0000:03:10.1"])
	assert.Len(dp.snapshotDevices(), 1, "re-adding an address must not duplicate the device")

	resp, err := dp.Allocate(context.Background(), &pluginapi.AllocateRequest{
		ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIDs: []string{"0000:03:10.1"}}},
	})
	assert.NoError(err)
	paths := make([]string, 0, len(resp.ContainerResponses[0].Devices))
	for _, d := range resp.ContainerResponses[0].Devices {
		paths = append(paths, d.HostPath)
	}
	assert.Contains(paths, "/dev/vfio/31")
	assert.NotContains(paths, "/dev/vfio/25")

	// an empty group in status (not yet populated) must not wipe the known one
	pd, pdc = newTestPD("0000:03:10.1", "")
	assert.NoError(dp.AddDevice(pd, pdc))
	assert.Equal("31", dp.snapshotIOMMUMap()["0000:03:10.1"])
}

// Run with -race: AddDevice must be safe against concurrent readers of the
// plugin state (Allocate, ListAndWatch snapshots, GetCount).
func Test_AddDevice_ConcurrentWithReaders(t *testing.T) {
	dp := NewPCIDevicePlugin(context.Background(), nil, "vendor.com/DEV")

	const n = 50
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			pd, pdc := newTestPD(fmt.Sprintf("0000:03:%02x.0", i), fmt.Sprintf("%d", i))
			_ = dp.AddDevice(pd, pdc)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			_ = dp.GetCount()
			_ = dp.snapshotDevices()
			_ = dp.snapshotIOMMUMap()
			_, _ = dp.Allocate(context.Background(), &pluginapi.AllocateRequest{
				ContainerRequests: []*pluginapi.ContainerAllocateRequest{{DevicesIDs: []string{"0000:03:00.0"}}},
			})
		}
	}()
	wg.Wait()
	require.Len(t, dp.snapshotDevices(), n)
}
