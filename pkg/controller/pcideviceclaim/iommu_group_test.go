package pcideviceclaim

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/pcidevices/pkg/iommu"
	"github.com/harvester/pcidevices/pkg/util/fakeclients"
)

// fakeGroupMap makes getGroupMap return the given groups by address.
func fakeGroupMap(t *testing.T, groups map[string]string) {
	t.Helper()
	orig := getGroupMap
	getGroupMap = func(address string) (string, error) {
		if group, ok := groups[address]; ok {
			return group, nil
		}
		return "", fmt.Errorf("%w for address: %s", iommu.ErrGroupNotFound, address)
	}
	t.Cleanup(func() { getGroupMap = orig })
}

func Test_refreshIOMMUGroup(t *testing.T) {
	address := "0000:01:00.0"
	tests := []struct {
		name      string
		groups    map[string]string
		status    string
		overwrite bool
		want      string
	}{
		{name: "empty status group is filled in", groups: map[string]string{address: "45"}, want: "45"},
		{name: "existing status group is kept", groups: map[string]string{address: "45"}, status: "12", want: "12"},
		{name: "existing status group is overwritten", groups: map[string]string{address: "45"}, status: "12", overwrite: true, want: "45"},
		{name: "device without a group is left as is", status: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert := require.New(t)
			fakeGroupMap(t, tt.groups)
			pd := &v1beta1.PCIDevice{
				ObjectMeta: metav1.ObjectMeta{Name: "node1-000001000"},
				Status:     v1beta1.PCIDeviceStatus{Address: address, IOMMUGroup: tt.status},
			}
			client := fake.NewSimpleClientset(pd)
			h := &Handler{pdClient: fakeclients.PCIDevicesClient(client.DevicesV1beta1().PCIDevices)}

			got, err := h.refreshIOMMUGroup(pd, tt.overwrite)
			assert.NoError(err)
			assert.Equal(tt.want, got.Status.IOMMUGroup)
			stored, err := client.DevicesV1beta1().PCIDevices().Get(context.TODO(), pd.Name, metav1.GetOptions{})
			assert.NoError(err)
			assert.Equal(tt.want, stored.Status.IOMMUGroup)
			// once the group is recorded, the group check passes again
			if tt.want != "" && tt.want == tt.groups[address] {
				assert.NoError(checkGroupMap(got))
			}
		})
	}
}

func Test_refreshIOMMUGroupLookupError(t *testing.T) {
	assert := require.New(t)
	orig := getGroupMap
	getGroupMap = func(string) (string, error) { return "", fmt.Errorf("permission denied") }
	t.Cleanup(func() { getGroupMap = orig })
	pd := &v1beta1.PCIDevice{Status: v1beta1.PCIDeviceStatus{Address: "0000:01:00.0"}}
	h := &Handler{}

	_, err := h.refreshIOMMUGroup(pd, false)
	assert.Error(err)
}

func Test_unbindOrphanedPCIDeviceClearsDriverOverride(t *testing.T) {
	assert := require.New(t)
	address := "0000:01:00.0"
	root := fakeSysBusPCI(t, address)

	assert.NoError(unbindOrphanedPCIDevice(address))
	assert.Equal("\n", readFile(t, filepath.Join(root, "devices", address, "driver_override")))
}
