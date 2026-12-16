package pcideviceclaim

import (
	"os"
	"path/filepath"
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

func Test_checkVFIOModulesIOMMUFD(t *testing.T) {
	const release = "6.12.0-test"
	type1Mod := "kernel/drivers/vfio/vfio_iommu_type1.ko.zst: kernel/drivers/vfio/vfio.ko.zst\n"
	vfioPCIMod := "kernel/drivers/vfio/pci/vfio-pci.ko.zst: kernel/drivers/vfio/pci/vfio-pci-core.ko.zst\n"
	loadedType1 := "vfio_iommu_type1       40960  0\nvfio_pci               16384  0\n"
	loadedPCIOnly := "vfio_pci               16384  0\nvfio_pci_core          69632  1 vfio_pci\n"

	tests := []struct {
		name          string
		modulesDep    string // contents of modules.dep for the running kernel
		procModules   string
		iommufd       bool
		wantRequired  []string
		wantSatisfied bool
	}{
		{
			name:          "type1 kernel, type1 and vfio_pci loaded",
			modulesDep:    type1Mod + vfioPCIMod,
			procModules:   loadedType1,
			wantRequired:  []string{"vfio_pci", "vfio_iommu_type1"},
			wantSatisfied: true,
		},
		{
			name:          "iommufd kernel without type1, vfio_pci loaded",
			modulesDep:    vfioPCIMod,
			procModules:   loadedPCIOnly,
			iommufd:       true,
			wantRequired:  []string{"vfio_pci"},
			wantSatisfied: true,
		},
		{
			name:          "type1 kernel without iommufd, type1 not loaded",
			modulesDep:    type1Mod + vfioPCIMod,
			procModules:   loadedPCIOnly,
			wantRequired:  []string{"vfio_pci", "vfio_iommu_type1"},
			wantSatisfied: false,
		},
		{
			name:          "iommufd kernel without type1, vfio_pci not loaded",
			modulesDep:    vfioPCIMod,
			procModules:   "kvm                  1404928  0\n",
			iommufd:       true,
			wantRequired:  []string{"vfio_pci"},
			wantSatisfied: false,
		},
		{
			name:          "kernel with both iommufd and type1 still requires type1",
			modulesDep:    type1Mod + vfioPCIMod,
			procModules:   loadedPCIOnly,
			iommufd:       true,
			wantRequired:  []string{"vfio_pci", "vfio_iommu_type1"},
			wantSatisfied: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert := require.New(t)
			root := t.TempDir()
			write := func(path, content string) string {
				full := filepath.Join(root, path)
				assert.NoError(os.MkdirAll(filepath.Dir(full), 0o755))
				assert.NoError(os.WriteFile(full, []byte(content), 0o600))
				return full
			}
			paths := vfioPaths{
				procModules: write("proc/modules", tt.procModules),
				modulesDir:  filepath.Join(root, "lib/modules"),
				osRelease:   write("proc/osrelease", release+"\n"),
				iommufd:     []string{filepath.Join(root, "sys/module/iommufd")},
			}
			write(filepath.Join("lib/modules", release, "modules.dep"), tt.modulesDep)
			write(filepath.Join("lib/modules", release, "modules.builtin"), "kernel/drivers/iommu/iommufd/iommufd.ko\n")
			if tt.iommufd {
				assert.NoError(os.MkdirAll(paths.iommufd[0], 0o755))
			}

			required := paths.requiredVFIOModules()
			assert.Equal(tt.wantRequired, required)
			found, err := checkModulesExists(paths.procModules, required)
			assert.NoError(err)
			assert.Equal(tt.wantSatisfied, found)
		})
	}
}

func Test_type1AvailableUnknownRelease(t *testing.T) {
	assert := require.New(t)
	// Without a readable kernel release the old behaviour (require type1) is kept.
	paths := vfioPaths{osRelease: filepath.Join(t.TempDir(), "missing")}
	assert.True(paths.type1Available())
}
