package webhook

import (
	"fmt"
	"reflect"

	"github.com/harvester/harvester/pkg/webhook/types"
	"github.com/sirupsen/logrus"
	admissionregv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/json"
	kubevirtv1 "kubevirt.io/api/core/v1"

	devicesv1beta1 "github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/generated/controllers/devices.harvesterhci.io/v1beta1"
	utilcommon "github.com/harvester/pcidevices/pkg/util/common"
)

const (
	defaultHostDevBase     = "/spec/template/spec/domain/devices/hostDevices"
	defaultHostDevBasePath = "/spec/template/spec/domain/devices/hostDevices/-"
	defaultGPUDevBasePath  = "/spec/template/spec/domain/devices/gpus"
)

func NewPCIVMMutator(deviceCache v1beta1.PCIDeviceCache, pciClaimCache v1beta1.PCIDeviceClaimCache, pciClaimClient v1beta1.PCIDeviceClaimClient) types.Mutator {
	return &vmPCIMutator{
		deviceCache:    deviceCache,
		pciClaimCache:  pciClaimCache,
		pciClaimClient: pciClaimClient,
	}
}

// vmPCIDeviceMutator injects additional pcidevice claim information into the VM based on iommu grouping of currently
// provided devices
type vmPCIMutator struct {
	types.DefaultMutator
	deviceCache    v1beta1.PCIDeviceCache
	pciClaimCache  v1beta1.PCIDeviceClaimCache
	pciClaimClient v1beta1.PCIDeviceClaimClient
}

// pciDeviceWithOwners is used to track the owner of a device along with owner.
// this is used to create additional pcidevice claims with the same username
type pciDeviceWithOwners struct {
	device *devicesv1beta1.PCIDevice
	owner  string
}

// Mutator is applied on create/update requests as pcidevices can be added during these two operations
func (vm *vmPCIMutator) Resource() types.Resource {
	return types.Resource{
		Names:      []string{"virtualmachines"},
		Scope:      admissionregv1.NamespacedScope,
		APIGroup:   kubevirtv1.SchemeGroupVersion.Group,
		APIVersion: kubevirtv1.SchemeGroupVersion.Version,
		ObjectType: &kubevirtv1.VirtualMachine{},
		OperationTypes: []admissionregv1.OperationType{
			admissionregv1.Create,
			admissionregv1.Update,
		},
	}
}

func (vm *vmPCIMutator) Create(_ *types.Request, newObj runtime.Object) (types.PatchOps, error) {
	vmObj := newObj.(*kubevirtv1.VirtualMachine)

	var patches types.PatchOps
	if len(vmObj.Spec.Template.Spec.Domain.Devices.HostDevices) != 0 {
		hostPatches, _, err := vm.generateHostDevicesPatch(vmObj)
		if err != nil {
			return patches, fmt.Errorf("error generating hostdevices patch for vm %s/%s: %w", vmObj.Namespace, vmObj.Name, err)
		}
		patches = append(patches, hostPatches...)
	}

	if len(vmObj.Spec.Template.Spec.Domain.Devices.GPUs) != 0 {
		gpuPatches, err := convertGPUsToHostDevices(vmObj)
		if err != nil {
			return patches, fmt.Errorf("error generating gpu conversion patch for vm %s/%s: %w", vmObj.Namespace, vmObj.Name, err)
		}
		patches = append(patches, gpuPatches...)
	}
	return patches, nil
}

func (vm *vmPCIMutator) Update(_ *types.Request, oldObj runtime.Object, newObj runtime.Object) (types.PatchOps, error) {
	vmObj := newObj.(*kubevirtv1.VirtualMachine)
	oldVMObj := oldObj.(*kubevirtv1.VirtualMachine)

	var patches types.PatchOps
	var addedHostDevices []kubevirtv1.HostDevice

	if !reflect.DeepEqual(oldVMObj.Spec.Template.Spec.Domain.Devices.HostDevices, vmObj.Spec.Template.Spec.Domain.Devices.HostDevices) {
		hostPatches, addedDevices, err := vm.generateHostDevicesPatch(vmObj)
		if err != nil {
			return patches, fmt.Errorf("error generating hostdevices patch for vm %s/%s: %w", vmObj.Namespace, vmObj.Name, err)
		}
		patches = append(patches, hostPatches...)
		for _, dev := range addedDevices {
			addedHostDevices = append(addedHostDevices, kubevirtv1.HostDevice{
				Name:       dev.device.Name,
				DeviceName: dev.device.Status.ResourceName,
			})
		}
	}

	// if any GPUs exist in the updated vm, we try and convert them to host devices
	if len(vmObj.Spec.Template.Spec.Domain.Devices.GPUs) != 0 {
		gpuPatches, err := convertGPUsToHostDevices(vmObj)
		if err != nil {
			return patches, fmt.Errorf("error generating gpu conversion patch for vm %s/%s: %w", vmObj.Namespace, vmObj.Name, err)
		}
		patches = append(patches, gpuPatches...)
		for _, vgpu := range vmObj.Spec.Template.Spec.Domain.Devices.GPUs {
			addedHostDevices = append(addedHostDevices, kubevirtv1.HostDevice{
				Name:       vgpu.Name,
				DeviceName: vgpu.DeviceName,
			})
		}
	}

	// Reconcile deviceAllocationDetails annotation against the updated spec (plus any added host devices) when VM is stopped.
	annotationPatches, err := vm.reconcileDeviceAllocationAnnotation(vmObj, addedHostDevices...)
	if err != nil {
		return patches, fmt.Errorf("error reconciling device allocation annotation for vm %s/%s: %w", vmObj.Namespace, vmObj.Name, err)
	}
	patches = append(patches, annotationPatches...)

	return patches, nil
}

// generatePatch is a common method used by create and update calls to generate a patch operation for VM
func (vm *vmPCIMutator) generateHostDevicesPatch(vmObj *kubevirtv1.VirtualMachine) (types.PatchOps, []pciDeviceWithOwners, error) {
	pciDevicesInVM := make([]string, 0, len(vmObj.Spec.Template.Spec.Domain.Devices.HostDevices))
	var possiblePCIDeviceRequirement []pciDeviceWithOwners
	for _, v := range vmObj.Spec.Template.Spec.Domain.Devices.HostDevices {
		// ui sends name to be same as the pcidevice claim name, which in turn matches pcidevice
		// lookup is needed to query iommu group for said device
		pciDeviceObj, err := vm.deviceCache.Get(v.Name)
		if err != nil {
			if apierrors.IsNotFound(err) {
				// pre 1.1.2 UI changes the device name did not match pcidevice. This avoids breaking
				// Additional note:
				// the HostDevices could be other types than PCI devices, try as more as possible
				continue
			}
			return nil, nil, fmt.Errorf("error looking up pcidevice %s from cache: %v", v.Name, err)
		}

		pciDeviceClaimObj, err := vm.pciClaimCache.Get(v.Name)
		if err != nil {
			// Refer test case vm-without-iommu-devices
			if apierrors.IsNotFound(err) {
				continue
			}
			return nil, nil, fmt.Errorf("error looking up pcidevice %s from cache: %v", v.Name, err)
		}

		pciDevices, err := vm.deviceCache.GetByIndex(IommuGroupByNode, fmt.Sprintf("%s-%s", pciDeviceObj.Status.NodeName, pciDeviceObj.Status.IOMMUGroup))
		if err != nil {
			logrus.Errorf("error looking up pcidevices for vm %s: %v", v.Name, err)
			return nil, nil, fmt.Errorf("error lookup up pcidevices: %v", err)
		}
		pciDevicesInVM = append(pciDevicesInVM, v.Name)
		for _, v := range pciDevices {
			possiblePCIDeviceRequirement = append(possiblePCIDeviceRequirement, pciDeviceWithOwners{
				device: v,
				owner:  pciDeviceClaimObj.Spec.UserName,
			})
		}

	}

	devicesNeeded := identifyAdditionalPCIDevices(pciDevicesInVM, possiblePCIDeviceRequirement)
	if len(devicesNeeded) == 0 {
		return nil, nil, nil // no further action needed as all devices are already present
	}

	for _, v := range devicesNeeded {
		if err := vm.findAndCreateClaim(v.device, v.owner); err != nil {
			return nil, nil, fmt.Errorf("error during findAndCreateClaim: %v", err)
		}
	}
	patch, err := generatePatchFromDevices(devicesNeeded)
	return patch, devicesNeeded, err
}

// generate patch for host devices in VM spec
func generatePatchFromDevices(devicesNeeded []pciDeviceWithOwners) (types.PatchOps, error) {
	var patchOps types.PatchOps
	for _, dev := range devicesNeeded {
		devPatch, err := generateDevicePatch(dev.device.Name, dev.device.Status.ResourceName)
		if err != nil {
			return nil, fmt.Errorf("error generating patch for device %s: %v", dev.device.Name, err)
		}
		patchOps = append(patchOps, devPatch...)
	}
	return patchOps, nil
}

func generateDevicePatch(name, resourceName string) (types.PatchOps, error) {
	patchOps := make(types.PatchOps, 0, 1)
	hostDev := &kubevirtv1.HostDevice{
		Name:       name,
		DeviceName: resourceName,
	}

	hostDevStr, err := json.Marshal(hostDev)
	if err != nil {
		return nil, fmt.Errorf("error marshalling host device into string :%v", err)
	}

	patchOps = append(patchOps, fmt.Sprintf(`{"op": "add", "path": "%s", "value": %s}`, defaultHostDevBasePath, hostDevStr))
	return patchOps, nil
}

func identifyAdditionalPCIDevices(pciDevicesInVM []string, possiblePCIDeviceRequirement []pciDeviceWithOwners) []pciDeviceWithOwners {
	var additionalDevicesNeeded []pciDeviceWithOwners
	for _, v := range possiblePCIDeviceRequirement {
		if !additionalDeviceAlreadyExists(pciDevicesInVM, v.device.Name) {
			additionalDevicesNeeded = append(additionalDevicesNeeded, v)
		}
	}
	return additionalDevicesNeeded
}

func (vm *vmPCIMutator) findAndCreateClaim(dev *devicesv1beta1.PCIDevice, owner string) error {
	_, err := vm.pciClaimCache.Get(dev.Name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			newClaim := generatePCIDeviceClaim(dev, owner)
			_, createErr := vm.pciClaimClient.Create(newClaim)
			return createErr
		}
		return err
	}

	// claim exists
	return nil
}

func generatePCIDeviceClaim(dev *devicesv1beta1.PCIDevice, owner string) *devicesv1beta1.PCIDeviceClaim {
	return &devicesv1beta1.PCIDeviceClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: dev.Name,
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: dev.APIVersion,
					Kind:       dev.Kind,
					Name:       dev.Name,
					UID:        dev.UID,
				},
			},
		},
		Spec: devicesv1beta1.PCIDeviceClaimSpec{
			NodeName: dev.Status.NodeName,
			Address:  dev.Status.Address,
			UserName: owner,
		},
	}
}

func additionalDeviceAlreadyExists(devList []string, dev string) bool {
	for _, v := range devList {
		if v == dev {
			return true
		}
	}

	return false
}

// reconcileDeviceAllocationAnnotation syncs the harvesterhci.io/deviceAllocationDetails annotation
// with the current spec and any newly patched host devices when the VM is stopped (runStrategy == Halted).
// If the VM is still running, we skip to avoid conflicting with the controller that manages the annotation during runtime.
func (vm *vmPCIMutator) reconcileDeviceAllocationAnnotation(vmObj *kubevirtv1.VirtualMachine, additionalHostDevices ...kubevirtv1.HostDevice) (types.PatchOps, error) {
	if vmObj.Annotations == nil {
		return nil, nil
	}

	currentVal, ok := vmObj.Annotations[devicesv1beta1.DeviceAllocationKey]
	if !ok {
		return nil, nil
	}

	runStrategy, err := vmObj.RunStrategy()
	if err != nil {
		return nil, fmt.Errorf("error determining runstrategy for vm %s/%s: %w", vmObj.Namespace, vmObj.Name, err)
	}

	// If the VM is running or starting up, skip.
	if runStrategy != kubevirtv1.RunStrategyHalted {
		return nil, nil
	}

	// VM is stopped — rebuild the annotation from the current spec plus any patched additions.
	newHostDevices := make(map[string][]string)
	addDevice := func(deviceName, name string) {
		for _, existing := range newHostDevices[deviceName] {
			if existing == name {
				return
			}
		}
		newHostDevices[deviceName] = append(newHostDevices[deviceName], name)
	}

	for _, hd := range vmObj.Spec.Template.Spec.Domain.Devices.HostDevices {
		addDevice(hd.DeviceName, hd.Name)
	}
	for _, hd := range additionalHostDevices {
		addDevice(hd.DeviceName, hd.Name)
	}

	newDetails := &devicesv1beta1.AllocationDetails{}
	if len(newHostDevices) > 0 {
		newDetails.HostDevices = newHostDevices
	}

	escapedKey := utilcommon.EscapeJSONPointer(devicesv1beta1.DeviceAllocationKey)
	annotationPath := fmt.Sprintf("/metadata/annotations/%s", escapedKey)

	if len(newDetails.HostDevices) == 0 {
		return types.PatchOps{fmt.Sprintf(`{"op": "remove", "path": "%s"}`, annotationPath)}, nil
	}

	newVal, err := json.Marshal(newDetails)
	if err != nil {
		return nil, fmt.Errorf("error marshalling updated allocation details: %v", err)
	}

	// No change needed.
	if string(newVal) == currentVal {
		return nil, nil
	}

	return types.PatchOps{fmt.Sprintf(`{"op": "replace", "path": "%s", "value": %q}`, annotationPath, string(newVal))}, nil
}

func convertGPUsToHostDevices(vm *kubevirtv1.VirtualMachine) (types.PatchOps, error) {
	var conversionPatch types.PatchOps
	if len(vm.Spec.Template.Spec.Domain.Devices.HostDevices) == 0 {
		// no hostdevices present so need to initalise an empty array
		conversionPatch = append(conversionPatch, fmt.Sprintf(`{"op": "add", "path": "%s", "value": %v}`, defaultHostDevBase, "[]"))
	}
	for i, vgpu := range vm.Spec.Template.Spec.Domain.Devices.GPUs {
		deviceIndexPath := fmt.Sprintf("%s/%d", defaultGPUDevBasePath, i)
		// delete gpu device from section
		conversionPatch = append(conversionPatch, fmt.Sprintf(`{"op": "remove", "path": "%s"}`, deviceIndexPath))
		// DeviceName in vGPU or HostDevices maps to generated ResourceName advertised by the plugin
		devPatch, err := generateDevicePatch(vgpu.Name, vgpu.DeviceName)
		if err != nil {
			return conversionPatch, fmt.Errorf("error converting vGPU to hostdevice: %w", err)
		}
		conversionPatch = append(conversionPatch, devPatch...)
	}
	return conversionPatch, nil
}
