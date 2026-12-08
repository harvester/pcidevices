package pcideviceclaim

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

func TestHandler_getOrphanedPCIDevices(t *testing.T) {
	type args struct {
		nodename string
		pdcs     *v1beta1.PCIDeviceClaimList
		pds      *v1beta1.PCIDeviceList
	}
	orphanpd := v1beta1.PCIDevice{
		ObjectMeta: v1.ObjectMeta{
			Name: "testnode1-00003f062",
			UID:  "450a6607-b836-46fe-9ced-c23cb2cfdef0",
		},
		Status: v1beta1.PCIDeviceStatus{
			Address:           "0000:3f:06.2",
			KernelDriverInUse: "vfio-pci",
			NodeName:          "testnode1",
		},
	}
	pd := v1beta1.PCIDevice{
		ObjectMeta: v1.ObjectMeta{
			Name: "testnode1-00003f063",
		},
		Status: v1beta1.PCIDeviceStatus{
			Address:           "0000:3f:06.3",
			KernelDriverInUse: "vfio-pci",
			NodeName:          "testnode1",
		},
	}
	pdc := v1beta1.PCIDeviceClaim{
		ObjectMeta: v1.ObjectMeta{
			Name: "testnode1-00003f063",
			OwnerReferences: []v1.OwnerReference{
				{
					Kind: "PCIDevice",
					Name: "testnode1-00003f063",
					UID:  pd.GetObjectMeta().GetUID(),
				},
			},
		},
	}

	tests := []struct {
		name    string
		args    args
		want    *v1beta1.PCIDeviceList
		wantErr bool
	}{
		{
			name: "One PCIDevice bound to vfio-pci and zero PCIDeviceClaims",
			args: args{
				nodename: "testnode1",
				pdcs:     &v1beta1.PCIDeviceClaimList{},
				pds: &v1beta1.PCIDeviceList{
					Items: []v1beta1.PCIDevice{orphanpd}},
			},
			want:    &v1beta1.PCIDeviceList{Items: []v1beta1.PCIDevice{orphanpd}},
			wantErr: false,
		},
		{
			name: "Two PCIDevices bound to vfio-pci and one PCIDeviceClaim",
			args: args{
				nodename: "testnode1",
				pdcs: &v1beta1.PCIDeviceClaimList{
					Items: []v1beta1.PCIDeviceClaim{
						pdc,
					},
				},
				pds: &v1beta1.PCIDeviceList{
					Items: []v1beta1.PCIDevice{
						orphanpd, // this should be returned
						pd,       // this should not be returned, since it's claimed above
					},
				},
			},
			want: &v1beta1.PCIDeviceList{
				Items: []v1beta1.PCIDevice{
					orphanpd,
				},
			},
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := getOrphanedPCIDevices(tt.args.pdcs, tt.args.pds, tt.args.nodename)
			if (err != nil) != tt.wantErr {
				t.Errorf("Handler.getOrphanedPCIDevices() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Handler.getOrphanedPCIDevices() = %v, \nwant %v", got, tt.want)
			}
		})
	}
}

var (
	pd = &v1beta1.PCIDevice{
		ObjectMeta: v1.ObjectMeta{
			Name: "testnode1-00003f063",
		},
		Status: v1beta1.PCIDeviceStatus{
			Address:           "0000:3f:06.3",
			KernelDriverInUse: "vfio-pci",
			NodeName:          "testnode1",
			ResourceName:      "intel.com/82571EB_82571GB_GIGABIT_ETHERNET_CONTROLLER_COPPER",
			VendorID:          "8086",
			DeviceID:          "10bc",
		},
	}

	kubevirtCR = &kubevirtv1.KubeVirt{
		ObjectMeta: v1.ObjectMeta{
			Name:      "kubevirt",
			Namespace: "harvester-system",
		},
		Spec: kubevirtv1.KubeVirtSpec{
			Configuration: kubevirtv1.KubeVirtConfiguration{},
		},
	}

	permittedHostDevices = &kubevirtv1.PermittedHostDevices{
		PciHostDevices: []kubevirtv1.PciHostDevice{
			{
				PCIVendorSelector: "8086:10bc",
				ResourceName:      "intel.com/82571EB_82571GB_GIGABIT_ETHERNET_CONTROLLER_COPPER",
			},
		},
	}
)

func Test_permitHostDeviceInKubevirtWithNoDevices(t *testing.T) {
	assert := require.New(t)
	kvCopy := reconcileKubevirtCR(kubevirtCR, pd)
	assert.Len(kvCopy.Spec.Configuration.PermittedHostDevices.PciHostDevices, 1, "expected to find one device added")
}

func Test_permitHostDeviceInKubevirtWithoutExternalResourceDevices(t *testing.T) {
	assert := require.New(t)
	kubevirtCR.Spec.Configuration.PermittedHostDevices = permittedHostDevices
	kvCopy := reconcileKubevirtCR(kubevirtCR, pd)
	assert.False(reflect.DeepEqual(kvCopy.Spec.Configuration.PermittedHostDevices, kubevirtCR.Spec.Configuration.PermittedHostDevices), "expected to find changes in the kubevirt CR")
	assert.Len(kvCopy.Spec.Configuration.PermittedHostDevices.PciHostDevices, 1, "expected to find one device added")
	assert.True(kvCopy.Spec.Configuration.PermittedHostDevices.PciHostDevices[0].ExternalResourceProvider, "expected external resource provider to be updated")
}

func Test_permitHostDeviceInKubevirtWithExternalResourceDevices(t *testing.T) {
	assert := require.New(t)
	permittedHostDevices.PciHostDevices[0].ExternalResourceProvider = true
	kubevirtCR.Spec.Configuration.PermittedHostDevices = permittedHostDevices
	kvCopy := reconcileKubevirtCR(kubevirtCR, pd)
	assert.True(reflect.DeepEqual(kvCopy.Spec.Configuration.PermittedHostDevices, kubevirtCR.Spec.Configuration.PermittedHostDevices), "expected to find no changes in the kubevirt CR")
	assert.Len(kvCopy.Spec.Configuration.PermittedHostDevices.PciHostDevices, 1, "expected to find one device added")
	assert.True(kvCopy.Spec.Configuration.PermittedHostDevices.PciHostDevices[0].ExternalResourceProvider, "expected external resource provider to be updated")
}

func Test_checkModulesExists(t *testing.T) {
	assert := require.New(t)
	modules := []string{"vfio", "vfio_iommu_type1"}
	found, err := checkModulesExists("../../../tests/manifests/modules", modules)
	assert.NoError(err)
	assert.True(found)

	modules = []string{"dummy"}
	found, err = checkModulesExists("../../../tests/manifests/modules", modules)
	assert.NoError(err)
	assert.False(found)
}

func Test_driverBeforePassthroughOf(t *testing.T) {
	newPD := func(inUse string, annotations map[string]string) *v1beta1.PCIDevice {
		return &v1beta1.PCIDevice{
			ObjectMeta: v1.ObjectMeta{Annotations: annotations},
			Status:     v1beta1.PCIDeviceStatus{KernelDriverInUse: inUse},
		}
	}
	tests := []struct {
		name string
		pd   *v1beta1.PCIDevice
		want string
	}{
		{"first attempt uses the driver in use", newPD("ixgbe", map[string]string{v1beta1.PciDeviceDriver: "ixgbe"}), "ixgbe"},
		{"no driver in use", newPD("", nil), ""},
		{"retry after the bind uses the discovered driver", newPD(vfioPCIDriver, map[string]string{v1beta1.PciDeviceDriver: "nvidia"}), "nvidia"},
		{"retry without the annotation keeps vfio-pci", newPD(vfioPCIDriver, nil), vfioPCIDriver},
		{"device discovered on vfio-pci keeps vfio-pci", newPD(vfioPCIDriver, map[string]string{v1beta1.PciDeviceDriver: vfioPCIDriver}), vfioPCIDriver},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, driverBeforePassthroughOf(tt.pd))
		})
	}
}
