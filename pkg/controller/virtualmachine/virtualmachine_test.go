package virtualmachine

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"

	devicesv1beta1 "github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	harvfake "github.com/harvester/harvester/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/pcidevices/pkg/generated/clientset/versioned/fake"
	ctlkubevirtv1 "github.com/harvester/pcidevices/pkg/generated/controllers/kubevirt.io/v1"
	"github.com/harvester/pcidevices/pkg/util/fakeclients"
)

func Test_patchHostDevices(t *testing.T) {
	assert := require.New(t)

	HostDevices := map[string][]string{
		"device.com/sample": {"node1dev1", "node1dev2"},
	}
	vm := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       "node1dev1",
									DeviceName: "device.com/sample",
								},
								{
									Name:       "randomDevice",
									DeviceName: "device.com/sample",
								},
							},
						},
					},
				},
			},
		},
	}
	patchHostDevices(vm, HostDevices)
	// expect randomDevice to be replaced with actual device name
	assert.Equal(vm.Spec.Template.Spec.Domain.Devices.HostDevices[1].Name, "node1dev2")

}

func Test_patchHostDevices_FewerRecords(t *testing.T) {
	assert := require.New(t)

	// Only 1 record provided, but the VM spec requests 2 devices with the same DeviceName
	HostDevices := map[string][]string{
		"device.com/sample": {"node1dev1"}, // Fewer records than requested
	}

	vm := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       "originalName1",
									DeviceName: "device.com/sample",
								},
								{
									Name:       "originalName2",
									DeviceName: "device.com/sample",
								},
							},
						},
					},
				},
			},
		},
	}

	// Verify it executes safely without panicking
	assert.NotPanics(func() {
		patchHostDevices(vm, HostDevices)
	}, "patchHostDevices should not panic when given fewer records")

	// The first device gets successfully assigned the available record
	assert.Equal(vm.Spec.Template.Spec.Domain.Devices.HostDevices[0].Name, "node1dev1")
	// The second device safely keeps its original name because records ran out
	assert.Equal(vm.Spec.Template.Spec.Domain.Devices.HostDevices[1].Name, "originalName2")
}

func Test_patchGPUDevices(t *testing.T) {
	assert := require.New(t)

	GPUDevices := map[string][]string{
		"nvidia.com/A2-Q2": {"node1dev1"},
	}
	vm := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							GPUs: []kubevirtv1.GPU{
								{
									Name:       "sample",
									DeviceName: "nvidia.com/A2-Q2",
								},
							},
						},
					},
				},
			},
		},
	}
	patchGPUDevices(vm, GPUDevices)
	// expect randomDevice to be replaced with actual device name
	assert.Equal(vm.Spec.Template.Spec.Domain.Devices.GPUs[0].Name, "node1dev1")

}

func Test_reconcileGPUDetails(t *testing.T) {
	vGPUMap := map[string]string{
		"e898f311-6b9e-46a2-b728-144d01af1a7c": "vgpu-01-000008013",
		"95242535-e423-41a6-bb58-f28a44d68d66": "vgpu-01-000008010",
	}

	envMap := map[string]string{
		"MDEV_PCI_RESOURCE_NVIDIA_COM_NVIDIA_A2-4Q": "e898f311-6b9e-46a2-b728-144d01af1a7c,95242535-e423-41a6-bb58-f28a44d68d66",
		"KUBERNETES_SERVICE_HOST":                   "10.53.0.1",
	}
	vmi := &kubevirtv1.VirtualMachineInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineInstanceSpec{
			Domain: kubevirtv1.DomainSpec{
				Devices: kubevirtv1.Devices{
					GPUs: []kubevirtv1.GPU{
						{
							Name:       "sample1",
							DeviceName: "nvidia.com/NVIDIA_A2-4Q",
						},
						{
							Name:       "sample2",
							DeviceName: "nvidia.com/NVIDIA_A2-4Q",
						},
					},
				},
			},
		},
	}
	gpuMap := reconcileGPUDetails(vmi, envMap, vGPUMap)
	assert := require.New(t)
	assert.Len(gpuMap["nvidia.com/NVIDIA_A2-4Q"], 2, "expected to find only 2 gpus")
}

func Test_reconcilePCIDeviceDetails(t *testing.T) {
	pciDeviceMap := map[string]string{
		"0000:08:00.2": "harvester-f7gmj-000008002",
		"0000:08:00.3": "harvester-f7gmj-000008003",
	}

	envMap := map[string]string{
		"PCI_RESOURCE_MELLANOX_COM_MT27700_FAMILY_CONNECTX4_VIRTUAL_FUNCTION": "0000:08:00.2,0000:08:00.2,0000:08:00.3,0000:08:00.3",
		"KUBERNETES_SERVICE_HOST": "10.53.0.1",
	}
	vmi := &kubevirtv1.VirtualMachineInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineInstanceSpec{
			Domain: kubevirtv1.DomainSpec{
				Devices: kubevirtv1.Devices{
					HostDevices: []kubevirtv1.HostDevice{
						{
							Name:       "sample1",
							DeviceName: "mellanox.com/MT27700_FAMILY_CONNECTX4_VIRTUAL_FUNCTION",
						},
						{
							Name:       "sample2",
							DeviceName: "mellanox.com/MT27700_FAMILY_CONNECTX4_VIRTUAL_FUNCTION",
						},
					},
				},
			},
		},
	}
	gpuMap := reconcilePCIDeviceDetails(vmi, envMap, pciDeviceMap)
	assert := require.New(t)
	assert.Len(gpuMap["mellanox.com/MT27700_FAMILY_CONNECTX4_VIRTUAL_FUNCTION"], 2, "expected to find only 2 gpus")
}

func Test_OnVMChange_CreatesMissingPCIDeviceClaims(t *testing.T) {
	assert := require.New(t)

	dev1 := &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "node1dev1"},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:      "0000:01:00.0",
			NodeName:     "node1",
			IOMMUGroup:   "89",
			ResourceName: "intel.com/dev",
		},
	}
	dev2 := &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "node1dev2"},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:      "0000:01:00.1",
			NodeName:     "node1",
			IOMMUGroup:   "89",
			ResourceName: "intel.com/dev",
		},
	}
	unclaimedPrimary := &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "unclaimedPrimary"},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:      "0000:03:00.0",
			NodeName:     "node1",
			IOMMUGroup:   "99", // Different IOMMU group, unverified primary
			ResourceName: "intel.com/dev",
		},
	}
	vgpuDev := &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1vgpu1",
			Labels: map[string]string{
				devicesv1beta1.ParentSRIOVGPUDeviceLabel: "hp-node1-gpu",
			},
		},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:      "0000:04:00.0",
			NodeName:     "node1",
			IOMMUGroup:   "89", // Shares IOMMU group 89 with claimed dev1, but is vGPU-managed
			ResourceName: "nvidia.com/GRID",
		},
	}
	dev3OnNode2 := &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "node2dev1"},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:      "0000:02:00.0",
			NodeName:     "node2",
			IOMMUGroup:   "89",
			ResourceName: "intel.com/dev",
		},
	}
	dev1Claim := &devicesv1beta1.PCIDeviceClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "node1dev1"},
		Spec: devicesv1beta1.PCIDeviceClaimSpec{
			NodeName:               "node1",
			Address:                "0000:01:00.0",
			UserName:               "alice",
			DisableResourcePooling: true,
		},
	}

	fakeClient := fake.NewSimpleClientset(dev1, dev2, unclaimedPrimary, vgpuDev, dev3OnNode2, dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	h := &Handler{
		ctx:            context.Background(),
		pciDeviceCache: pciDeviceCache,
		pciClaimClient: pciClaimClient,
		pciClaimCache:  pciClaimCache,
		nodeName:       "node1",
	}

	// VM requests:
	// - node1dev1 (claim exists, group 89)
	// - node1dev2 (claim missing, verified sibling in group 89)
	// - unclaimedPrimary (claim missing, group 99 -> must NOT be claimed!)
	// - node1vgpu1 (vGPU-managed in group 89 -> must NOT be claimed by generic controller!)
	// - node2dev1 (on node2 -> must NOT be claimed!)
	vm := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{Name: "node1dev1", DeviceName: "intel.com/dev"},
								{Name: "node1dev2", DeviceName: "intel.com/dev"},
								{Name: "unclaimedPrimary", DeviceName: "intel.com/dev"},
								{Name: "node1vgpu1", DeviceName: "nvidia.com/GRID"},
								{Name: "node2dev1", DeviceName: "intel.com/dev"},
							},
						},
					},
				},
			},
		},
	}

	resVM, err := h.OnVMChange("default/test-vm", vm)
	assert.NoError(err)
	assert.NotNil(resVM)

	// 1. Verify missing claim for node1dev2 was created on node1 with inherited owner "alice" and DisableResourcePooling
	createdClaim, err := pciClaimCache.Get("node1dev2")
	assert.NoError(err, "expected claim for verified IOMMU sibling node1dev2 to be created")
	assert.Equal("node1", createdClaim.Spec.NodeName)
	assert.Equal("0000:01:00.1", createdClaim.Spec.Address)
	assert.Equal("alice", createdClaim.Spec.UserName, "expected claim username to match authorized parent claim owner")
	assert.True(createdClaim.Spec.DisableResourcePooling, "expected sibling claim to inherit DisableResourcePooling")

	// 2. Verify unverified primary device was NOT claimed
	_, err = pciClaimCache.Get("unclaimedPrimary")
	assert.Error(err, "unverified primary device must not be claimed automatically")

	// 3. Verify vGPU-managed device was NOT claimed by generic controller
	_, err = pciClaimCache.Get("node1vgpu1")
	assert.Error(err, "vGPU-managed device must be excluded from generic claim creation")

	// 4. Verify device on node2 was NOT claimed by node1's controller
	_, err = pciClaimCache.Get("node2dev1")
	assert.Error(err, "claim for node2 device should not be created by node1 controller")
}

type mockVMController struct {
	ctlkubevirtv1.VirtualMachineController
	enqueued []string
}

func (m *mockVMController) Enqueue(namespace, name string) {
	m.enqueued = append(m.enqueued, namespace+"/"+name)
}

func Test_OnPCIDeviceChange_EnqueuesWaitingVMs(t *testing.T) {
	assert := require.New(t)

	vm := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "waiting-vm",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{Name: "node1dev1", DeviceName: "intel.com/dev"},
							},
						},
					},
				},
			},
		},
	}

	harvClient := harvfake.NewSimpleClientset(vm)
	vmCache := fakeclients.VirtualMachineCache(harvClient.KubevirtV1().VirtualMachines)
	mockCtl := &mockVMController{}

	h := &Handler{
		ctx:          context.Background(),
		vmCache:      vmCache,
		vmController: mockCtl,
		nodeName:     "node1",
	}

	// 1. Device on node1 appears -> should enqueue waiting VM
	dev1 := &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "node1dev1"},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:  "0000:01:00.0",
			NodeName: "node1",
		},
	}
	_, err := h.OnPCIDeviceChange("node1dev1", dev1)
	assert.NoError(err)
	assert.Contains(mockCtl.enqueued, "default/waiting-vm", "expected waiting VM to be enqueued when PCIDevice appears")

	// 2. Device on node2 appears -> should NOT be enqueued by node1's controller
	mockCtl.enqueued = nil
	dev2 := &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "node1dev1"},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:  "0000:01:00.0",
			NodeName: "node2",
		},
	}
	_, err = h.OnPCIDeviceChange("node1dev1", dev2)
	assert.NoError(err)
	assert.Empty(mockCtl.enqueued, "device on another node should not enqueue VM on this node")
}
