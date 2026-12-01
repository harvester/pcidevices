package fakeclients

import (
	"context"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/rest"
	kubevirtv1api "kubevirt.io/api/core/v1"

	"github.com/rancher/wrangler/v3/pkg/generic"

	kubevirtv1 "github.com/harvester/harvester/pkg/generated/clientset/versioned/typed/kubevirt.io/v1"

	"github.com/harvester/pcidevices/pkg/util/common"
)

const (
	VMByPCIDeviceClaim     = "harvesterhci.io/vm-by-pcideviceclaim"
	VMByUSBDeviceClaim     = "harvesterhci.io/vm-by-usbdeviceclaim"
	VMByVGPU               = "harvesterhci.io/vm-by-vgpu"
	VMByHostDeviceSpecName = "harvesterhci.io/vm-by-host-device-spec-name"
)

type VirtualMachineClient func(string) kubevirtv1.VirtualMachineInterface

func (c VirtualMachineClient) Update(virtualMachine *kubevirtv1api.VirtualMachine) (*kubevirtv1api.VirtualMachine, error) {
	return c(virtualMachine.Namespace).Update(context.TODO(), virtualMachine, metav1.UpdateOptions{})
}

func (c VirtualMachineClient) Get(namespace, name string, options metav1.GetOptions) (*kubevirtv1api.VirtualMachine, error) {
	return c(namespace).Get(context.TODO(), name, options)
}

func (c VirtualMachineClient) Create(virtualMachine *kubevirtv1api.VirtualMachine) (*kubevirtv1api.VirtualMachine, error) {
	return c(virtualMachine.Namespace).Create(context.TODO(), virtualMachine, metav1.CreateOptions{})
}

func (c VirtualMachineClient) Delete(_, _ string, _ *metav1.DeleteOptions) error {
	panic("implement me")
}

func (c VirtualMachineClient) List(_ string, _ metav1.ListOptions) (*kubevirtv1api.VirtualMachineList, error) {
	panic("implement me")
}

func (c VirtualMachineClient) UpdateStatus(*kubevirtv1api.VirtualMachine) (*kubevirtv1api.VirtualMachine, error) {
	panic("implement me")
}

func (c VirtualMachineClient) Watch(_ string, _ metav1.ListOptions) (watch.Interface, error) {
	panic("implement me")
}

func (c VirtualMachineClient) Patch(_, _ string, _ types.PatchType, _ []byte, _ ...string) (result *kubevirtv1api.VirtualMachine, err error) {
	panic("implement me")
}

func (c VirtualMachineClient) WithImpersonation(_ rest.ImpersonationConfig) (generic.ClientInterface[*kubevirtv1api.VirtualMachine, *kubevirtv1api.VirtualMachineList], error) {
	panic("implement me")
}

type VirtualMachineCache func(string) kubevirtv1.VirtualMachineInterface

func (c VirtualMachineCache) Get(namespace, name string) (*kubevirtv1api.VirtualMachine, error) {
	return c(namespace).Get(context.TODO(), name, metav1.GetOptions{})
}

func (c VirtualMachineCache) List(namespace string, selector labels.Selector) ([]*kubevirtv1api.VirtualMachine, error) {
	vmList, err := c(namespace).List(context.TODO(), metav1.ListOptions{
		LabelSelector: selector.String(),
	})
	if err != nil {
		return nil, err
	}
	result := make([]*kubevirtv1api.VirtualMachine, 0, len(vmList.Items))
	for _, node := range vmList.Items {
		obj := node
		result = append(result, &obj)
	}
	return result, err
}

func (c VirtualMachineCache) AddIndexer(_ string, _ generic.Indexer[*kubevirtv1api.VirtualMachine]) {
}

func (c VirtualMachineCache) GetByIndex(indexName, key string) ([]*kubevirtv1api.VirtualMachine, error) {
	switch indexName {
	case VMByPCIDeviceClaim, VMByUSBDeviceClaim:
		var vms []*kubevirtv1api.VirtualMachine
		vmList, err := c.List("", labels.NewSelector())
		if err != nil {
			return nil, err
		}

		for _, vm := range vmList {
			deviceInfo, err := common.VMByHostDeviceName(vm)
			if err != nil {
				return nil, err
			}
			if slices.Contains(deviceInfo, key) {
				vms = append(vms, vm)
			}
		}
		return vms, nil
	case VMByHostDeviceSpecName:
		var vms []*kubevirtv1api.VirtualMachine
		vmList, err := c.List("", labels.NewSelector())
		if err != nil {
			return nil, err
		}

		for _, vm := range vmList {
			if vm.Spec.Template != nil {
				for _, hd := range vm.Spec.Template.Spec.Domain.Devices.HostDevices {
					if hd.Name == key {
						vms = append(vms, vm)
						break
					}
				}
			}
		}
		return vms, nil
	default:
		panic("implement me")
	}
}
