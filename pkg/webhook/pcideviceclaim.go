package webhook

import (
	"fmt"
	"slices"
	"strings"

	kubevirtctl "github.com/harvester/harvester/pkg/generated/controllers/kubevirt.io/v1"
	"github.com/harvester/harvester/pkg/webhook/types"
	ctlcorev1 "github.com/rancher/wrangler/v3/pkg/generated/controllers/core/v1"
	"github.com/sirupsen/logrus"
	admissionregv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"

	devicesv1beta1 "github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/generated/controllers/devices.harvesterhci.io/v1beta1"
)

const (
	VGPUDeviceKind                    = "VGPUDevice"
	HarvesterPCIDevicesControllerUser = "system:serviceaccount:harvester-system:harvester-pcidevices-controller"
)

type pciDeviceClaimValidator struct {
	types.DefaultValidator
	deviceCache         v1beta1.PCIDeviceCache
	kubevirtCache       kubevirtctl.VirtualMachineCache
	usbDeviceClaimCache v1beta1.USBDeviceClaimCache
	usbDeviceCache      v1beta1.USBDeviceCache
	nodeCache           ctlcorev1.NodeCache
	deviceNodeCache     v1beta1.NodeCache
}

func NewPCIDeviceClaimValidator(deviceCache v1beta1.PCIDeviceCache, kubevirtCache kubevirtctl.VirtualMachineCache, usbDeviceClaimCache v1beta1.USBDeviceClaimCache, usbDeviceCache v1beta1.USBDeviceCache, nodeCache ctlcorev1.NodeCache, deviceNodeCache v1beta1.NodeCache) types.Validator {
	return &pciDeviceClaimValidator{
		deviceCache:         deviceCache,
		usbDeviceClaimCache: usbDeviceClaimCache,
		usbDeviceCache:      usbDeviceCache,
		kubevirtCache:       kubevirtCache,
		nodeCache:           nodeCache,
		deviceNodeCache:     deviceNodeCache,
	}
}

func (pdc *pciDeviceClaimValidator) Resource() types.Resource {
	return types.Resource{
		Names:      []string{"pcideviceclaims"},
		Scope:      admissionregv1.ClusterScope,
		APIGroup:   devicesv1beta1.SchemeGroupVersion.Group,
		APIVersion: devicesv1beta1.SchemeGroupVersion.Version,
		ObjectType: &devicesv1beta1.PCIDeviceClaim{},
		OperationTypes: []admissionregv1.OperationType{
			admissionregv1.Create,
			admissionregv1.Delete,
		},
	}
}

func (pdc *pciDeviceClaimValidator) Create(_ *types.Request, newObj runtime.Object) error {
	pciClaimObj := newObj.(*devicesv1beta1.PCIDeviceClaim)
	pciDev, err := pdc.deviceCache.Get(pciClaimObj.Name)
	if err != nil {
		return err
	}

	if pciDev.Status.IOMMUGroup == "" {
		groupOnProbe, err := pdc.iommuGroupCreatedOnProbe(pciDev)
		if err != nil {
			return err
		}
		if !groupOnProbe {
			logrus.Errorf("pcidevice %s has no iommuGroup available", pciDev.Name)
			return fmt.Errorf("pcidevice %s has no iommuGroup available", pciDev.Name)
		}
	}

	key := fmt.Sprintf("%s-%s", pciDev.Status.NodeName, pciDev.Status.Address)
	usbClaimDevs, err := pdc.usbDeviceClaimCache.GetByIndex(USBDeviceByAddress, key)
	if err != nil {
		return err
	}

	if len(usbClaimDevs) != 0 {
		var used []string
		for _, usbClaimDev := range usbClaimDevs {
			usbDev, err := pdc.usbDeviceCache.Get(usbClaimDev.Name)
			if err != nil {
				return err
			}
			used = append(used, fmt.Sprintf("%s (%s)", usbDev.Name, usbDev.Status.Description))
		}

		pciName := fmt.Sprintf("%s (%s)", pciDev.Name, pciDev.Status.Description)
		allUsbDevs := strings.Join(used, ", ")
		err = fmt.Errorf("these USB devices [%s] are using the PCI USB Controller [%s], so it can't be passed through. \n If you need to pass through PCI USB controller, please detach and remove all USB devices which are using this PCI USB controller", allUsbDevs, pciName)
		logrus.Error(err.Error())
		return err
	}

	// check if vGPU devices exist for associated PCIDevice, and block creation of PCIDeviceClaim if there are vGPU devices using the same PCIDevice
	childDevices, err := pdc.deviceCache.List(labels.SelectorFromSet(labels.Set{devicesv1beta1.ParentSRIOVGPUDeviceLabel: pciDev.Name}))
	if err != nil {
		return err
	}

	if len(childDevices) != 0 {
		var used []string
		for _, childDev := range childDevices {
			used = append(used, childDev.Name)
		}

		vgpuDevices := strings.Join(used, ", ")
		err = fmt.Errorf("these vGPU devices [%s] are using the PCI GPU Device [%s], so it can't be claimed. \n If you need to claim this PCI GPU device, please disable associated SRIOVGPUDevice", vgpuDevices, pciDev.Name)
		logrus.Error(err.Error())
		return err
	}

	// verify if node is setup for baremetal GPU container workloads, and block creation of PCIDeviceClaim if device is an NVIDIA GPU

	return pdc.verifyBaremetalGPUDeviceClaim(pciClaimObj)
}

func (pdc *pciDeviceClaimValidator) Delete(req *types.Request, oldObj runtime.Object) error {
	pciClaimObj := oldObj.(*devicesv1beta1.PCIDeviceClaim)

	ok, err := isNodeDeleted(pdc.nodeCache, pciClaimObj.Spec.NodeName)
	if err != nil {
		err := fmt.Errorf("error looking up node for PCIDeviceClaim %s from node cache: %w", pciClaimObj.Name, err)
		logrus.Error(err)
		return err
	}

	// node related to pcideviceclaim is no longer present, no need to validate further
	// allow deletion of object
	if ok {
		return nil
	}

	vms, err := pdc.kubevirtCache.GetByIndex(VMByPCIDeviceClaim, pciClaimObj.Name)
	if err != nil {
		return err
	}

	if len(vms) != 0 {
		logrus.Errorf("pcideviceclaim %s is already in use with vm %s in namespace %s", pciClaimObj.Name, vms[0].Name, vms[0].Namespace)
		return fmt.Errorf("pcideviceclaim %s is already in use with vm %s in namespace %s", pciClaimObj.Name, vms[0].Name, vms[0].Namespace)
	}

	// check if PCIDeviceClaim is owned by a VGPUdevice, and block it from being disabled
	// unless request is coming from pcidevices controller
	for _, ref := range pciClaimObj.ObjectMeta.OwnerReferences {
		logrus.Debugf("request from user %s", req.UserInfo.Username)
		if ref.Kind == VGPUDeviceKind && req.UserInfo.Username != HarvesterPCIDevicesControllerUser {
			return fmt.Errorf("pcideviceclaim %s cannot be deleted as it is owned by VGPUDevice %s", pciClaimObj.Name, ref.Name)
		}
	}
	return nil
}

func (pdc *pciDeviceClaimValidator) verifyBaremetalGPUDeviceClaim(pciClaimObj *devicesv1beta1.PCIDeviceClaim) error {
	nodeObj, err := pdc.deviceNodeCache.Get(pciClaimObj.Spec.NodeName)
	if err != nil {
		return fmt.Errorf("error looking up node for PCIDeviceClaim %s from device node cache: %w", pciClaimObj.Name, err)
	}

	containerWorkload, ok := nodeObj.Labels[devicesv1beta1.GPUContainerWorkloadKey]
	if !ok || containerWorkload != devicesv1beta1.GPUContainerWorkloadValue {
		// Node does not have GPUContainerWorkload label set to true, so no further checks are needed
		return nil
	}

	if slices.Contains(nodeObj.Status.GPUAddresses, pciClaimObj.Spec.Address) {
		return fmt.Errorf("PCI GPU Device %s is already in use on node %s for baremetal workloads", pciClaimObj.Spec.Address, pciClaimObj.Spec.NodeName)
	}
	return nil
}

// iommuGroupCreatedOnProbe reports whether a device without an IOMMU group can still be claimed.
// arm64 kernels (ACPI/IORT) create the IOMMU group of a device when a driver probes it, so a device
// without a driver has no group even though the IOMMU is enabled. The claim is accepted on arm64
// nodes where other devices have a group: the controller binds vfio-pci and the group appears.
func (pdc *pciDeviceClaimValidator) iommuGroupCreatedOnProbe(pciDev *devicesv1beta1.PCIDevice) (bool, error) {
	node, err := pdc.nodeCache.Get(pciDev.Status.NodeName)
	if err != nil {
		return false, err
	}
	if node.Labels[corev1.LabelArchStable] != "arm64" {
		return false, nil
	}

	devices, err := pdc.deviceCache.List(labels.SelectorFromSet(labels.Set{devicesv1beta1.NodeKeyName: pciDev.Status.NodeName}))
	if err != nil {
		return false, err
	}
	for _, device := range devices {
		if device.Status.IOMMUGroup != "" {
			return true, nil
		}
	}
	return false, nil
}
