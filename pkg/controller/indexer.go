package controller

import (
	kubevirtv1 "kubevirt.io/api/core/v1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/config"
)

func RegisterIndexers(management *config.FactoryManager) {
	sriovCache := management.DeviceFactory.Devices().V1beta1().SRIOVNetworkDevice().Cache()
	sriovCache.AddIndexer(v1beta1.SRIOVFromVF, getSriovDeviceFromVF)

	usbDevClaimCache := management.DeviceFactory.Devices().V1beta1().USBDeviceClaim().Cache()
	usbDevClaimCache.AddIndexer(v1beta1.USBDevicePCIAddress, getUSBDeviceClaimFromPCIAddress)

	vmCache := management.KubevirtFactory.Kubevirt().V1().VirtualMachine().Cache()
	vmCache.AddIndexer(v1beta1.VMByHostDeviceSpecName, VMByHostDeviceSpecNameIndex)
}

func VMByHostDeviceSpecNameIndex(vm *kubevirtv1.VirtualMachine) ([]string, error) {
	if vm == nil || vm.Spec.Template == nil {
		return nil, nil
	}
	res := make([]string, 0, len(vm.Spec.Template.Spec.Domain.Devices.HostDevices))
	for _, hd := range vm.Spec.Template.Spec.Domain.Devices.HostDevices {
		res = append(res, hd.Name)
	}
	return res, nil
}

func getSriovDeviceFromVF(obj *v1beta1.SRIOVNetworkDevice) ([]string, error) {
	return obj.Status.VFPCIDevices, nil
}

func getUSBDeviceClaimFromPCIAddress(obj *v1beta1.USBDeviceClaim) ([]string, error) {
	return []string{obj.Status.PCIAddress}, nil
}
