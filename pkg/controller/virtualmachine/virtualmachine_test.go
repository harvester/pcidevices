package virtualmachine

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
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

func Test_reconcileGPUDetails_SRIOV_PCI_Fallback(t *testing.T) {
	vGPUMap := map[string]string{
		"0000:08:00.2": "vgpu-01-000008002",
		"0000:08:00.3": "vgpu-01-000008003",
	}

	// Environment variable uses PCI_RESOURCE prefix instead of MDEV_PCI_RESOURCE
	envMap := map[string]string{
		"PCI_RESOURCE_NVIDIA_COM_NVIDIA_A2-4Q": "0000:08:00.2,0000:08:00.3",
		"KUBERNETES_SERVICE_HOST":              "10.53.0.1",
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
	assert.Len(gpuMap["nvidia.com/NVIDIA_A2-4Q"], 2, "expected to find 2 gpus reconciled from PCI_RESOURCE fallback")
	assert.Equal("vgpu-01-000008002", gpuMap["nvidia.com/NVIDIA_A2-4Q"][0])
	assert.Equal("vgpu-01-000008003", gpuMap["nvidia.com/NVIDIA_A2-4Q"][1])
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

func Test_buildVGPUMap(t *testing.T) {
	assert := require.New(t)

	vgpuDevices := []*v1beta1.VGPUDevice{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "legacy-mdev-vgpu",
			},
			Status: v1beta1.VGPUDeviceStatus{
				UUID: "e898f311-6b9e-46a2-b728-144d01af1a7c",
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name: "sriov-vf-vgpu",
			},
			Spec: v1beta1.VGPUDeviceSpec{
				Address: "0000:08:00.2",
			},
			Status: v1beta1.VGPUDeviceStatus{
				UUID: "747", // profile ID on SR-IOV devices
			},
		},
	}

	vgpuMap := buildVGPUMap(vgpuDevices)
	// Legacy mdev lookup by UUID
	assert.Equal("legacy-mdev-vgpu", vgpuMap["e898f311-6b9e-46a2-b728-144d01af1a7c"])
	// Modern SR-IOV VF lookup by PCI address
	assert.Equal("sriov-vf-vgpu", vgpuMap["0000:08:00.2"])
	// Status.UUID also preserved
	assert.Equal("sriov-vf-vgpu", vgpuMap["747"])
}

func Test_reconcileGPUDetails_Combined_Mdev_And_PCI(t *testing.T) {
	assert := require.New(t)

	vGPUMap := map[string]string{
		"e898f311-6b9e-46a2-b728-144d01af1a7c": "mdev-gpu-1",
		"0000:08:00.2":                         "sriov-gpu-2",
	}

	// Environment variable contains both mdev and PCI devices
	envMap := map[string]string{
		"MDEV_PCI_RESOURCE_NVIDIA_COM_NVIDIA_A2-4Q": "e898f311-6b9e-46a2-b728-144d01af1a7c",
		"PCI_RESOURCE_NVIDIA_COM_NVIDIA_A2-4Q":      "0000:08:00.2",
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
	assert.Len(gpuMap["nvidia.com/NVIDIA_A2-4Q"], 2, "expected to find both mdev and pci gpus combined")
	assert.Equal("mdev-gpu-1", gpuMap["nvidia.com/NVIDIA_A2-4Q"][0])
	assert.Equal("sriov-gpu-2", gpuMap["nvidia.com/NVIDIA_A2-4Q"][1])
}
