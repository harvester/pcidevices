package webhook

import (
	"fmt"
	"strings"
	"testing"

	"github.com/rancher/wrangler/v3/pkg/patch"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/json"
	kubevirtv1 "kubevirt.io/api/core/v1"

	devicesv1beta1 "github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/pcidevices/pkg/util/fakeclients"
)

var (
	node1dev1 = &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1dev1",
		},
		Spec: devicesv1beta1.PCIDeviceSpec{},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:           "0000:04:10.0",
			ClassID:           "0200",
			Description:       "fake device 1",
			NodeName:          "node1",
			ResourceName:      "fake.com/device1",
			VendorID:          "8086",
			KernelDriverInUse: "ixgbevf",
			IOMMUGroup:        "89",
		},
	}

	node1dev1Claim = &devicesv1beta1.PCIDeviceClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1dev1",
		},
		Spec: devicesv1beta1.PCIDeviceClaimSpec{
			UserName: "admin",
			NodeName: "node1",
			Address:  "0000:04:10.0",
		},
	}

	node1dev2 = &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1dev2",
		},
		Spec: devicesv1beta1.PCIDeviceSpec{},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:           "0000:04:10.1",
			ClassID:           "0200",
			Description:       "fake device 2",
			NodeName:          "node1",
			ResourceName:      "fake.com/device2",
			VendorID:          "8086",
			KernelDriverInUse: "ixgbevf",
			IOMMUGroup:        "89",
		},
	}

	node1dev2Claim = &devicesv1beta1.PCIDeviceClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1dev2",
		},
		Spec: devicesv1beta1.PCIDeviceClaimSpec{
			UserName: "admin",
			NodeName: "node1",
			Address:  "0000:04:10.1",
		},
	}

	node1dev3 = &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1dev3",
		},
		Spec: devicesv1beta1.PCIDeviceSpec{},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:           "0000:05:10.1",
			ClassID:           "0300",
			Description:       "fake device 3",
			NodeName:          "node1",
			ResourceName:      "fake.com/device3",
			VendorID:          "8086",
			KernelDriverInUse: "ixgbevf",
			IOMMUGroup:        "99",
		},
	}

	node2dev1 = &devicesv1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node2dev1",
		},
		Spec: devicesv1beta1.PCIDeviceSpec{},
		Status: devicesv1beta1.PCIDeviceStatus{
			Address:           "0000:04:10.0",
			ClassID:           "0300",
			Description:       "fake device 1",
			NodeName:          "node2",
			ResourceName:      "fake.com/device1",
			VendorID:          "8086",
			KernelDriverInUse: "ixgbevf",
			IOMMUGroup:        "89",
		},
	}

	node2dev1Claim = &devicesv1beta1.PCIDeviceClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node2dev1",
		},
		Spec: devicesv1beta1.PCIDeviceClaimSpec{
			UserName: "admin",
			NodeName: "node2",
			Address:  "0000:04:10.0",
		},
	}

	vmWithIommuDevice = &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vm-with-iommu-devices",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"fake.com/device1":["node1dev1"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       node1dev1.Name,
									DeviceName: node1dev1.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	vmWithAllIommuDevice = &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vm-with-iommu-devices",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"fake.com/device1":["node1dev1"],"fake.com/device2":["node1dev2"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       node1dev1.Name,
									DeviceName: node1dev1.Status.ResourceName,
								},
								{
									Name:       node1dev2.Name,
									DeviceName: node1dev2.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	vmWithoutIommuDevice = &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vm-without-iommu-devices",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       node1dev3.Name,
									DeviceName: node1dev3.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	vmWithoutDevice = &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vm-without-devices",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       "RandomName",
									DeviceName: node1dev3.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	vmWithoutValidDeviceName = &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vm-without-devices",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{},
						},
					},
				},
			},
		},
	}
)

func Test_VMWithNoDevices(t *testing.T) {
	assert := require.New(t)
	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev3, node2dev1, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	patchOps, _, err := vmPCIMutator.generateHostDevicesPatch(vmWithoutDevice)
	assert.NoError(err, "expect no error while creation of patch")
	assert.Len(patchOps, 0, "expected no patch operation to be generated")
}

func Test_VMWithoutIommuDevices(t *testing.T) {
	assert := require.New(t)
	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev3, node2dev1, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	patchOps, _, err := vmPCIMutator.generateHostDevicesPatch(vmWithoutIommuDevice)
	assert.NoError(err, "expect no error while creation of patch")
	assert.Len(patchOps, 0, "expected no patch operation to be generated")
}

func Test_VMWithIommuDevices(t *testing.T) {
	assert := require.New(t)
	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev3, node2dev1, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	patchOps, _, err := vmPCIMutator.generateHostDevicesPatch(vmWithIommuDevice)
	assert.NoError(err, "expect no error while creation of patch")
	assert.Len(patchOps, 1, "expected patch operation to be generated")
	newPCIDeviceClaimObj, err := vmPCIMutator.pciClaimCache.Get(node1dev2.Name)
	assert.NoError(err, "expect no error while looking up claim for node1dev2")
	assert.Equal(node1dev1Claim.Spec.UserName, newPCIDeviceClaimObj.Spec.UserName, "expected username to be copied")
}

func Test_VMWithAllIommuDevices(t *testing.T) {
	assert := require.New(t)
	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev3, node2dev1, node1dev1Claim, node1dev2Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	patchOps, _, err := vmPCIMutator.generateHostDevicesPatch(vmWithAllIommuDevice)
	assert.NoError(err, "expect no error while creation of patch")
	assert.Len(patchOps, 0, "expected no patch operation to be generated")
}

func Test_VMWithoutValidDeviceName(t *testing.T) {
	assert := require.New(t)
	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev3, node2dev1, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	patchOps, _, err := vmPCIMutator.generateHostDevicesPatch(vmWithoutValidDeviceName)
	assert.NoError(err, "expect no error while creation of patch")
	assert.Len(patchOps, 0, "expected no patch operation to be generated")
}

var (
	vmWithGPUJson = `{
    "apiVersion": "kubevirt.io/v1",
    "kind": "VirtualMachine",
    "metadata": {
        "name": "vgpu",
        "namespace": "default"
    },
    "spec": {
        "runStrategy": "Halted",
        "template": {
            "metadata": {
                "annotations": {
                    "harvesterhci.io/sshNames": "[]"
                },
                "creationTimestamp": null,
                "labels": {
                    "harvesterhci.io/vmName": "vgpu"
                }
            },
            "spec": {
                "affinity": {},
                "architecture": "amd64",
                "domain": {
                    "cpu": {
                        "cores": 4,
                        "maxSockets": 1,
                        "sockets": 1,
                        "threads": 1
                    },
                    "devices": {
                        "disks": [
                            {
                                "bootOrder": 1,
                                "disk": {
                                    "bus": "virtio"
                                },
                                "name": "disk-0"
                            },
                            {
                                "disk": {
                                    "bus": "virtio"
                                },
                                "name": "cloudinitdisk"
                            }
                        ],
                        "gpus": [
                            {
                                "deviceName": "nvidia.com/GRID_A100-1-5C",
                                "name": "device-1"
                            }
                        ],
                        "inputs": [
                            {
                                "bus": "usb",
                                "name": "tablet",
                                "type": "tablet"
                            }
                        ],
                        "interfaces": [
                            {
                                "macAddress": "96:73:e6:fb:8a:6f",
                                "masquerade": {},
                                "model": "virtio",
                                "name": "default"
                            }
                        ]
                    },
                    "features": {
                        "acpi": {
                            "enabled": true
                        }
                    },
                    "firmware": {
                        "serial": "5dbde5ce-79c2-4915-9883-48787b07978d",
                        "uuid": "ceabd8e4-965d-4a7b-afc2-24d6f9df3d17"
                    },
                    "machine": {
                        "type": "q35"
                    },
                    "memory": {
                        "guest": "8Gi"
                    },
                    "resources": {
                        "limits": {
                            "cpu": "4",
                            "memory": "8Gi"
                        },
                        "requests": {
                            "cpu": "250m",
                            "memory": "8Gi"
                        }
                    }
                },
                "evictionStrategy": "LiveMigrateIfPossible",
                "hostname": "vgpu",
                "networks": [
                    {
                        "name": "default",
                        "pod": {}
                    }
                ],
                "terminationGracePeriodSeconds": 120,
                "volumes": [
                    {
                        "name": "disk-0",
                        "persistentVolumeClaim": {
                            "claimName": "vgpu-disk-0-f5szy"
                        }
                    }
                ]
            }
        }
    }
}`
)

func Test_convertGPUsToHostDevices(t *testing.T) {
	assert := require.New(t)
	vmObj := &kubevirtv1.VirtualMachine{}
	err := json.Unmarshal([]byte(vmWithGPUJson), vmObj)
	assert.NoError(err, "expected no error during vmobj generation")
	patchOps, err := convertGPUsToHostDevices(vmObj)
	assert.NoError(err, "expected no error during vm patch generation")
	patchData := fmt.Sprintf("[%s]", strings.Join(patchOps, ","))
	patchedVMBytes, err := patch.Apply([]byte(vmWithGPUJson), []byte(patchData))
	assert.NoError(err, "expected no error during patching of vm json")
	patchedVMObj := &kubevirtv1.VirtualMachine{}
	err = json.Unmarshal(patchedVMBytes, patchedVMObj)
	assert.NoError(err, "expected no error during parsing of patched vm json")
	assert.Len(patchedVMObj.Spec.Template.Spec.Domain.Devices.GPUs, 0, "expected to find no GPU devices")
	assert.Len(patchedVMObj.Spec.Template.Spec.Domain.Devices.HostDevices, 1, "expected to find 1 hostdevice")

}

func Test_ReconcileDeviceAllocationAnnotation_VMRunning(t *testing.T) {
	assert := require.New(t)

	runStrategyAlways := kubevirtv1.RunStrategyAlways
	vmObj := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"intel.com/dev":["hp-node1-dev1","hp-node1-dev2"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			RunStrategy: &runStrategyAlways,
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{Name: "hp-node1-dev1", DeviceName: "intel.com/dev"},
							},
						},
					},
				},
			},
		},
	}

	mutator := &vmPCIMutator{}
	patchOps, err := mutator.reconcileDeviceAllocationAnnotation(vmObj)
	assert.NoError(err)
	assert.Len(patchOps, 0, "expected no patch when VM is running")
}

func Test_ReconcileDeviceAllocationAnnotation_DeviceRemoved(t *testing.T) {
	assert := require.New(t)

	runStrategyHalted := kubevirtv1.RunStrategyHalted
	vmObj := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"intel.com/dev":["hp-node1-dev1","hp-node1-dev2"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			RunStrategy: &runStrategyHalted,
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{Name: "hp-node1-dev1", DeviceName: "intel.com/dev"},
							},
						},
					},
				},
			},
		},
	}

	mutator := &vmPCIMutator{}
	patchOps, err := mutator.reconcileDeviceAllocationAnnotation(vmObj)
	assert.NoError(err)
	assert.Len(patchOps, 1, "expected one patch op to update the annotation")

	vmBytes, err := json.Marshal(vmObj)
	assert.NoError(err)
	patchData := fmt.Sprintf("[%s]", strings.Join(patchOps, ","))
	patchedBytes, err := patch.Apply(vmBytes, []byte(patchData))
	assert.NoError(err)
	patchedVM := &kubevirtv1.VirtualMachine{}
	err = json.Unmarshal(patchedBytes, patchedVM)
	assert.NoError(err)
	var details devicesv1beta1.AllocationDetails
	err = json.Unmarshal([]byte(patchedVM.Annotations[devicesv1beta1.DeviceAllocationKey]), &details)
	assert.NoError(err)
	assert.Contains(details.HostDevices["intel.com/dev"], "hp-node1-dev1", "expected remaining device in annotation")
	assert.NotContains(details.HostDevices["intel.com/dev"], "hp-node1-dev2", "expected removed device to be absent")
}

func Test_ReconcileDeviceAllocationAnnotation_DeviceAdded(t *testing.T) {
	assert := require.New(t)

	runStrategyHalted := kubevirtv1.RunStrategyHalted
	vmObj := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"intel.com/dev":["hp-node1-dev1"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			RunStrategy: &runStrategyHalted,
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{Name: "hp-node1-dev1", DeviceName: "intel.com/dev"},
								{Name: "hp-node1-dev2", DeviceName: "intel.com/dev"},
							},
						},
					},
				},
			},
		},
	}

	mutator := &vmPCIMutator{}
	patchOps, err := mutator.reconcileDeviceAllocationAnnotation(vmObj)
	assert.NoError(err)
	assert.Len(patchOps, 1, "expected one patch op to update the annotation")

	vmBytes, err := json.Marshal(vmObj)
	assert.NoError(err)
	patchData := fmt.Sprintf("[%s]", strings.Join(patchOps, ","))
	patchedBytes, err := patch.Apply(vmBytes, []byte(patchData))
	assert.NoError(err)
	patchedVM := &kubevirtv1.VirtualMachine{}
	err = json.Unmarshal(patchedBytes, patchedVM)
	assert.NoError(err)
	var details devicesv1beta1.AllocationDetails
	err = json.Unmarshal([]byte(patchedVM.Annotations[devicesv1beta1.DeviceAllocationKey]), &details)
	assert.NoError(err)
	assert.Contains(details.HostDevices["intel.com/dev"], "hp-node1-dev1", "expected first device in annotation")
	assert.Contains(details.HostDevices["intel.com/dev"], "hp-node1-dev2", "expected newly added device in annotation")
}

func Test_ReconcileDeviceAllocationAnnotation_AllDevicesRemoved(t *testing.T) {
	assert := require.New(t)

	runStrategyHalted := kubevirtv1.RunStrategyHalted
	vmObj := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"intel.com/dev":["hp-node1-dev1"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			RunStrategy: &runStrategyHalted,
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{},
						},
					},
				},
			},
		},
	}

	mutator := &vmPCIMutator{}
	patchOps, err := mutator.reconcileDeviceAllocationAnnotation(vmObj)
	assert.NoError(err)
	assert.Len(patchOps, 1, "expected one patch op to remove the annotation")

	vmBytes, err := json.Marshal(vmObj)
	assert.NoError(err)
	patchData := fmt.Sprintf("[%s]", strings.Join(patchOps, ","))
	patchedBytes, err := patch.Apply(vmBytes, []byte(patchData))
	assert.NoError(err)
	patchedVM := &kubevirtv1.VirtualMachine{}
	err = json.Unmarshal(patchedBytes, patchedVM)
	assert.NoError(err)
	_, exists := patchedVM.Annotations[devicesv1beta1.DeviceAllocationKey]
	assert.False(exists, "expected annotation to be removed")
}

func Test_ReconcileDeviceAllocationAnnotation_RunningFalse(t *testing.T) {
	assert := require.New(t)

	runningFalse := false
	vmObj := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"intel.com/dev":["hp-node1-dev1","hp-node1-dev2"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Running: &runningFalse,
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{Name: "hp-node1-dev1", DeviceName: "intel.com/dev"},
							},
						},
					},
				},
			},
		},
	}

	mutator := &vmPCIMutator{}
	patchOps, err := mutator.reconcileDeviceAllocationAnnotation(vmObj)
	assert.NoError(err)
	assert.Len(patchOps, 1, "expected one patch op to update the annotation when running is false")
}

func Test_VMCreate_HostDevices(t *testing.T) {
	assert := require.New(t)
	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev3, node2dev1, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	// VM being created with node1dev1 in HostDevices
	// Since node1dev2 shares IOMMU group 89 with node1dev1,
	// the mutator should automatically discover and patch/claim node1dev2 as well.
	newVM := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-create-vm",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       node1dev1.Name,
									DeviceName: node1dev1.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	patchOps, err := vmPCIMutator.Create(nil, newVM)
	assert.NoError(err, "expect no error during create mutation")
	assert.NotEmpty(patchOps, "expected patch operations to be generated for IOMMU group devices")

	// Verify that the peer device (node1dev2) claim was automatically created
	createdClaim, err := vmPCIMutator.pciClaimCache.Get(node1dev2.Name)
	assert.NoError(err, "expect no error looking up the automatically created claim for node1dev2")
	assert.Equal(node1dev1Claim.Spec.UserName, createdClaim.Spec.UserName, "expected claim username to match owner")
}

func Test_VMUpdate_HostDevices(t *testing.T) {
	assert := require.New(t)
	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev3, node2dev1, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	// Old VM without the device in spec
	oldVM := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{},
						},
					},
				},
			},
		},
	}

	// New VM with node1dev1 added to HostDevices
	newVM := &kubevirtv1.VirtualMachine{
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
								{
									Name:       node1dev1.Name,
									DeviceName: node1dev1.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	// 1. Test Update triggers host devices patch when HostDevices differ
	patchOps, err := vmPCIMutator.Update(nil, oldVM, newVM)
	assert.NoError(err, "expect no error during update")
	assert.NotEmpty(patchOps, "expected patches to be generated for added host devices")

	// 2. Test Update produces no patches when HostDevices are identical
	patchOpsNoChange, err := vmPCIMutator.Update(nil, newVM, newVM)
	assert.NoError(err, "expect no error during update with identical spec")
	assert.Empty(patchOpsNoChange, "expected no patches when host devices are unchanged")
}

func Test_VMUpdate_HaltedVM_ReconcilesAnnotationWithPatchedIOMMUDevices(t *testing.T) {
	assert := require.New(t)

	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	runStrategyHalted := kubevirtv1.RunStrategyHalted
	oldVM := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"intel.com/dev":["old-dev"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			RunStrategy: &runStrategyHalted,
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{},
						},
					},
				},
			},
		},
	}

	// Incoming VM lists only node1dev1.
	// But node1dev2 shares IOMMU group 89 with node1dev1!
	newVM := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-vm",
			Namespace: "default",
			Annotations: map[string]string{
				devicesv1beta1.DeviceAllocationKey: `{"hostdevices":{"intel.com/dev":["old-dev"]}}`,
			},
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			RunStrategy: &runStrategyHalted,
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       node1dev1.Name,
									DeviceName: node1dev1.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	patchOps, err := vmPCIMutator.Update(nil, oldVM, newVM)
	assert.NoError(err)
	assert.NotEmpty(patchOps)

	// Apply patches to verify the updated annotation contains BOTH node1dev1 and node1dev2
	vmBytes, err := json.Marshal(newVM)
	assert.NoError(err)
	patchData := fmt.Sprintf("[%s]", strings.Join(patchOps, ","))
	patchedBytes, err := patch.Apply(vmBytes, []byte(patchData))
	assert.NoError(err)
	patchedVM := &kubevirtv1.VirtualMachine{}
	err = json.Unmarshal(patchedBytes, patchedVM)
	assert.NoError(err)

	var details devicesv1beta1.AllocationDetails
	err = json.Unmarshal([]byte(patchedVM.Annotations[devicesv1beta1.DeviceAllocationKey]), &details)
	assert.NoError(err)
	assert.Contains(details.HostDevices[node1dev1.Status.ResourceName], node1dev1.Name, "expected incoming device in annotation")
	assert.Contains(details.HostDevices[node1dev2.Status.ResourceName], node1dev2.Name, "expected patched IOMMU sibling device in annotation")
}

func Test_VMWithMixedUSBAndPCIDevices(t *testing.T) {
	assert := require.New(t)

	fakeClient := fake.NewSimpleClientset(node1dev1, node1dev2, node1dev1Claim)
	pciDeviceCache := fakeclients.PCIDevicesCache(fakeClient.DevicesV1beta1().PCIDevices)
	pciClaimClient := fakeclients.PCIDeviceClaimsClient(fakeClient.DevicesV1beta1().PCIDeviceClaims)
	pciClaimCache := fakeclients.PCIDeviceClaimsCache(fakeClient.DevicesV1beta1().PCIDeviceClaims)

	vmPCIMutator := &vmPCIMutator{
		deviceCache:    pciDeviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}

	vmWithMixedDevices := &kubevirtv1.VirtualMachine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vm-with-mixed-devices",
			Namespace: "default",
		},
		Spec: kubevirtv1.VirtualMachineSpec{
			Template: &kubevirtv1.VirtualMachineInstanceTemplateSpec{
				Spec: kubevirtv1.VirtualMachineInstanceSpec{
					Domain: kubevirtv1.DomainSpec{
						Devices: kubevirtv1.Devices{
							HostDevices: []kubevirtv1.HostDevice{
								{
									Name:       "usb-device-1", // Triggers IsNotFound
									DeviceName: "usb.com/device1",
								},
								{
									Name:       node1dev1.Name, // Valid PCI device in cache
									DeviceName: node1dev1.Status.ResourceName,
								},
							},
						},
					},
				},
			},
		},
	}

	patchOps, _, err := vmPCIMutator.generateHostDevicesPatch(vmWithMixedDevices)
	assert.NoError(err, "expect no error when processing mixed USB and PCI devices")
	assert.Len(patchOps, 1, "expected patch operation to be generated for the valid PCI peer device")

	newPCIDeviceClaimObj, err := vmPCIMutator.pciClaimCache.Get(node1dev2.Name)
	assert.NoError(err, "expect no error while looking up claim for node1dev2")
	assert.Equal(node1dev1Claim.Spec.UserName, newPCIDeviceClaimObj.Spec.UserName, "expected username to be copied")
}
