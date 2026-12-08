package pcideviceclaim

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/rancher/wrangler/v3/pkg/relatedresource"
	"github.com/sirupsen/logrus"
	"github.com/spf13/pflag"
	"github.com/u-root/u-root/pkg/kmodule"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"kubevirt.io/client-go/kubecli"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/config"
	"github.com/harvester/pcidevices/pkg/deviceplugins"
	v1beta1gen "github.com/harvester/pcidevices/pkg/generated/controllers/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/iommu"
)

var (
	// the pcidevice-controller runs 2 threads for all the registered handlers
	// as a result there may be cases when processing multiple pcideviceclaims
	// for same device types, there is a race condition in creating/updating the
	// deviceplugin to register additional pcidevice addresses.
	// the lock has been introduced to ensure serial updates to the deviceplugin map
	// stored in the handler.
	// the lock is called during pcideviceclaim creation and deletion operations
	// to ensure that the deviceplugin updates are performed serially.
	// this in turn helps ensure that the correct device capacity / allocation
	// is updated in the corev1.NodeStatus.Allocatable and corev1.NodeStatus.Capacity
	lock sync.Mutex
)

const (
	vfioPCIDriver = "vfio-pci"
	DefaultNS     = "harvester-system"
	KubevirtCR    = "kubevirt"
)

type Controller struct {
	PCIDeviceClaims v1beta1gen.PCIDeviceClaimController
}

type Handler struct {
	ctx           context.Context
	pdcClient     v1beta1gen.PCIDeviceClaimController
	pdClient      v1beta1gen.PCIDeviceClient
	virtClient    kubecli.KubevirtClient
	nodeName      string
	devicePlugins map[string]*deviceplugins.PCIDevicePlugin
}

func Register(ctx context.Context, management *config.FactoryManager) error {
	pdcClient := management.DeviceFactory.Devices().V1beta1().PCIDeviceClaim()
	pdClient := management.DeviceFactory.Devices().V1beta1().PCIDevice()

	logrus.Info("Registering PCI Device Claims controller")
	nodeName := os.Getenv(v1beta1.NodeEnvVarName)
	clientConfig := kubecli.DefaultClientConfig(&pflag.FlagSet{})
	virtClient, err := kubecli.GetKubevirtClientFromClientConfig(clientConfig)
	if err != nil {
		msg := fmt.Sprintf("cannot obtain KubeVirt client: %v", err)
		return errors.New(msg)
	}

	handler := &Handler{
		ctx:           ctx,
		pdcClient:     pdcClient,
		pdClient:      pdClient,
		nodeName:      nodeName,
		virtClient:    virtClient,
		devicePlugins: make(map[string]*deviceplugins.PCIDevicePlugin),
	}

	pdcClient.OnRemove(ctx, "PCIDeviceClaimOnRemove", handler.OnRemove)
	pdcClient.OnChange(ctx, "PCIDeviceClaimReconcile", handler.reconcilePCIDeviceClaims)
	// Watch to check for updates to pcidevices. This can happen on reboot as devices are set to reflect the correct
	// driver in use by said device. This helps ensure that associated claim is reconciled to trigger rebind if needed
	relatedresource.WatchClusterScoped(ctx, "PCIDeviceToClaimReconcile", handler.OnDeviceChange, pdcClient, pdClient)
	err = handler.unbindOrphanedPCIDevices()
	if err != nil {
		return err
	}
	// Load VFIO drivers when controller starts instead of repeatedly in the reconcile loop
	loadVfioDrivers()
	return nil
}

// When a PCIDeviceClaim is removed, we need to unbind the device from the vfio-pci driver
func (h *Handler) OnRemove(_ string, pdc *v1beta1.PCIDeviceClaim) (*v1beta1.PCIDeviceClaim, error) {
	if pdc == nil || pdc.DeletionTimestamp == nil {
		return pdc, nil
	}

	// need to requeue object to ensure correct node picks up and cleanup/rebind is executed
	if pdc.Spec.NodeName != h.nodeName {
		return pdc, fmt.Errorf("controller %s cannot process claims for node %s", h.nodeName, pdc.Spec.NodeName)
	}

	// Get PCIDevice for the PCIDeviceClaim
	pd, err := h.getPCIDeviceForClaim(pdc)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logrus.Infof("pcidevice for pcideviceclaim %s not found, it may have been deleted already", pdc.Name)
			// device not found, nothing to do
			// we can't disable it either
			return pdc, nil
		}
		logrus.Errorf("Error getting claim's device: %s", err)
		return pdc, err
	}

	lock.Lock()
	defer lock.Unlock()

	// Disable PCI Passthrough by unbinding from the vfio-pci device driver
	if !skipDeviceBindingOp(pdc) {
		err = h.disablePassthrough(pd)
		if err != nil {
			return pdc, err
		}
	}
	// Find the DevicePlugin
	resourceName := pd.Status.ResourceName
	if val, ok := pdc.Annotations[v1beta1.PCIDeviceOverrideResourceName]; ok {
		resourceName = val
	}

	dp := deviceplugins.Find(
		resourceName,
		h.devicePlugins,
	)

	if dp != nil {
		err = dp.RemoveDevice(pd, pdc)
		if err != nil {
			return pdc, err
		}
		// Check if that was the last device, and then shut down the dp
		time.Sleep(5 * time.Second)
		if dp.GetCount() == 0 {
			err := dp.Stop()
			if err != nil {
				return pdc, err
			}
			delete(h.devicePlugins, resourceName)
		}
	}

	// For DisableResourcePooling claims, remove the per-device override annotation that was
	// set on PCIDevice by ensureIndividualDeviceResourceName during claim creation.
	// Since PCIDeviceClaim is immutable (create/delete only), pdc.Spec.DisableResourcePooling
	// at deletion time is always the same value as at creation time.
	// Note: vGPU claims do NOT set DisableResourcePooling; their annotation lifecycle is
	// managed entirely by the vgpu controller.
	if pdc.Spec.DisableResourcePooling {
		if err := h.cleanupIndividualDeviceResourceName(pd); err != nil {
			return pdc, fmt.Errorf("error cleaning up individual device resource name: %v", err)
		}
	}

	return pdc, nil
}

func loadVfioDrivers() {
	for _, driver := range []string{"vfio-pci", "vfio_iommu_type1"} {
		logrus.Infof("Loading driver %s", driver)
		if err := kmodule.Probe(driver, ""); err != nil {
			logrus.Error(err)
		}
	}
}

func checkVFIOModules() (bool, error) {
	return checkModulesExists("/proc/modules", []string{"vfio_pci", "vfio_iommu_type1"})
}

// checkModulesExists checks the /proc/modules file to see if a module exists
func checkModulesExists(filename string, modules []string) (bool, error) {
	fd, err := os.Open(filename)
	if err != nil {
		return false, fmt.Errorf("failed to open /proc/modules: %v", err)
	}
	defer fd.Close()

	mark := map[string]struct{}{}
	scanner := bufio.NewScanner(fd)
	for scanner.Scan() {
		line := scanner.Text()
		for _, module := range modules {
			if strings.Contains(line, module) {
				mark[module] = struct{}{}
			}
		}
		if len(mark) == len(modules) {
			return true, nil
		}
	}

	if err := scanner.Err(); err != nil {
		return false, fmt.Errorf("failed to read /proc/modules: %v", err)
	}

	return false, nil
}

func bindDeviceToVFIOPCIDriver(pd *v1beta1.PCIDevice) error {
	vfioPCIDriverPath := pciDriverPath(vfioPCIDriver)
	if deviceBoundToDriver(vfioPCIDriverPath, pd.Status.Address) {
		return nil
	}

	// Prefer driver_override + drivers_probe: it only affects this device, and the kernel attaches the
	// device to its IOMMU during the probe. On kernels that create IOMMU groups at probe time (for
	// example arm64 with ACPI/IORT), a device without a driver has no IOMMU group until this happens.
	logrus.Infof("Binding device %s [%s] to vfio-pci with driver_override", pd.Name, pd.Status.Address)
	if err := writeSysfs(filepath.Join(pciDevicePath(pd.Status.Address), "driver_override"), vfioPCIDriver); err != nil {
		logrus.Warnf("error setting driver_override on %s: %v", pd.Status.Address, err)
	} else if err := probeDevice(pd.Status.Address); err != nil {
		logrus.Warnf("error probing device %s: %v", pd.Status.Address, err)
	}
	if deviceBoundToDriver(vfioPCIDriverPath, pd.Status.Address) {
		return nil
	}

	vendorID := pd.Status.VendorID
	deviceID := pd.Status.DeviceID
	id := fmt.Sprintf("%s %s", vendorID, deviceID)
	logrus.Infof("Binding device %s [%s] to vfio-pci with new_id (device is bound to %q)", pd.Name, id, boundDriver(pd.Status.Address))

	newIDFile, err := os.OpenFile(filepath.Join(vfioPCIDriverPath, "new_id"), os.O_WRONLY, 0200)
	if err != nil {
		return fmt.Errorf("error opening new_id file: %v", err)
	}
	defer newIDFile.Close()
	_, err = newIDFile.WriteString(id)
	if err != nil && !os.IsExist(err) {
		return fmt.Errorf("error writing to new_id file: %v", err)
	}

	logrus.Infof("Binding device %s vfio-pci", pd.Status.Address)
	file, err := os.OpenFile(filepath.Join(vfioPCIDriverPath, "bind"), os.O_WRONLY, 0200)
	if err != nil {
		return fmt.Errorf("error opening bind file: %s", err)
	}
	_, err = file.WriteString(pd.Status.Address)
	if err != nil {
		file.Close()
		return fmt.Errorf("error writing to bind file: %s", err)
	}
	file.Close()

	if !deviceBoundToDriver(vfioPCIDriverPath, pd.Status.Address) {
		return fmt.Errorf("no device %s found at /sys/bus/pci/drivers/vfio-pci", pd.Status.Address)
	}
	return nil
}

// Enabling passthrough for a PCI Device requires two steps:
// 1. Bind the device to the vfio-pci driver in the host
// 2. Add device to DevicePlugin so KubeVirt will recognize it
func (h Handler) enablePassthrough(pd *v1beta1.PCIDevice) (*v1beta1.PCIDevice, error) {
	err := bindDeviceToVFIOPCIDriver(pd)
	if err != nil {
		return pd, err
	}
	pdCopy := pd.DeepCopy()
	pdCopy.Status.KernelDriverInUse = vfioPCIDriver
	// the IOMMU group may only exist, or may have a new number, once the device is bound. If the
	// lookup fails, reconcilePCIDeviceClaims refreshes the group on the next attempt.
	if group, err := getGroupMap(pd.Status.Address); err == nil {
		pdCopy.Status.IOMMUGroup = group
	} else {
		logrus.Warnf("error looking up the IOMMU group of %s after binding vfio-pci: %v", pd.Status.Address, err)
	}
	return h.pdClient.UpdateStatus(pdCopy)
}

// disablePassthrough will unbind and bind device to the original driver
func (h *Handler) disablePassthrough(pd *v1beta1.PCIDevice) error {
	err := unbindDeviceFromDriver(pd.Status.Address, vfioPCIDriver)
	if err != nil {
		return fmt.Errorf("failed unbinding driver: (%s)", err)
	}

	if err := clearDriverOverride(pd.Status.Address); err != nil {
		return fmt.Errorf("failed clearing driver_override: (%s)", err)
	}

	return h.bindDeviceToOriginalDriver(pd)
}

// clearDriverOverride removes a driver_override set by bindDeviceToVFIOPCIDriver, so that the
// original driver can bind the device again.
func clearDriverOverride(addr string) error {
	err := writeSysfs(filepath.Join(pciDevicePath(addr), "driver_override"), "\n")
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// This function unbinds the device with PCI Address addr from the given driver
// NOTE: this function assumes that addr is on THIS NODE, only call for PCI addrs on this node
func unbindDeviceFromDriver(addr string, driver string) error {
	driverPath := pciDriverPath(driver)
	// Check if device at addr is already bound to driver
	if !deviceBoundToDriver(driverPath, addr) {
		return nil
	}
	path := fmt.Sprintf("%s/unbind", driverPath)
	file, err := os.OpenFile(path, os.O_WRONLY, 0200)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString(addr)
	if err != nil {
		return err
	}

	if deviceBoundToDriver(driverPath, addr) {
		return fmt.Errorf("device still bound to driver, will check again")
	}
	return nil
}

func pciDeviceIsClaimed(pd *v1beta1.PCIDevice, pdcs *v1beta1.PCIDeviceClaimList, nodeName string) bool {
	for _, pdc := range pdcs.Items {
		if pd.Status.NodeName != nodeName {
			continue
		}
		if pdc.OwnerReferences == nil {
			return false
		}
		if pdc.OwnerReferences[0].Name == pd.Name {
			return true
		}
	}
	return false
}

// A PCI Device is considered orphaned if it is bound to vfio-pci,
// but has no PCIDeviceClaim. The assumption is that this controller
// will manage all PCI passthrough, and consider orphaned devices invalid
func getOrphanedPCIDevices(
	pdcs *v1beta1.PCIDeviceClaimList,
	pds *v1beta1.PCIDeviceList, nodeName string) (*v1beta1.PCIDeviceList, error) {
	pdsOrphaned := v1beta1.PCIDeviceList{}
	for i := range pds.Items {
		pd := pds.Items[i] // fix G601: Implicit memory aliasing in for loop. (gosec)
		isVfioPci := pd.Status.KernelDriverInUse == "vfio-pci"
		isOnThisNode := nodeName == pd.Status.NodeName
		if isVfioPci && isOnThisNode && !pciDeviceIsClaimed(&pd, pdcs, nodeName) {
			pdsOrphaned.Items = append(pdsOrphaned.Items, *pd.DeepCopy())
		}
	}
	return &pdsOrphaned, nil
}

// ensureIndividualDeviceResourceName sets a unique resource name (<vendor-prefix>/<pd.Name>)
// on the PCIDevice annotation and Status.ResourceName when DisableResourcePooling is enabled.
// Cleanup is handled by cleanupIndividualDeviceResourceName on claim deletion.
func (h *Handler) ensureIndividualDeviceResourceName(pd *v1beta1.PCIDevice) (*v1beta1.PCIDevice, error) {
	parts := strings.SplitN(pd.Status.ResourceName, "/", 2)
	individualResourceName := pd.Name
	if len(parts) == 2 {
		individualResourceName = parts[0] + "/" + pd.Name
	}

	pdCopy := pd.DeepCopy()
	if pdCopy.Annotations == nil {
		pdCopy.Annotations = make(map[string]string)
	}
	pdCopy.Annotations[v1beta1.PCIDeviceOverrideResourceName] = individualResourceName
	updated, err := h.pdClient.Update(pdCopy)
	if err != nil {
		return pd, err
	}

	updated.Status.ResourceName = individualResourceName
	updated, err = h.pdClient.UpdateStatus(updated)
	if err != nil {
		return updated, err
	}

	return updated, nil
}

// cleanupIndividualDeviceResourceName removes the PCIDeviceOverrideResourceName annotation from the
// PCIDevice when a DisableResourcePooling claim is deleted. Once the annotation is gone, the pcidevice
// controller will revert Status.ResourceName to the auto-generated value on its next reconcile cycle.
// Only called for DisableResourcePooling claims — vGPU annotation cleanup is handled by the vgpu controller.
func (h *Handler) cleanupIndividualDeviceResourceName(pd *v1beta1.PCIDevice) error {
	if pd.Annotations == nil {
		return nil
	}
	if _, ok := pd.Annotations[v1beta1.PCIDeviceOverrideResourceName]; !ok {
		return nil
	}
	pdCopy := pd.DeepCopy()
	delete(pdCopy.Annotations, v1beta1.PCIDeviceOverrideResourceName)
	_, err := h.pdClient.Update(pdCopy)
	return err
}

// getGroupMap looks up the IOMMU group of a PCI address. Unit tests replace it.
var getGroupMap = iommu.GetGroupMap

func checkGroupMap(pd *v1beta1.PCIDevice) error {
	group, err := getGroupMap(pd.Status.Address)
	if err != nil {
		return err
	}

	if group != pd.Status.IOMMUGroup {
		return fmt.Errorf("group mismatch: sys %s pd %s", group, pd.Status.IOMMUGroup)
	}
	return nil
}

// refreshIOMMUGroup records the IOMMU group that the kernel reports for the device in the PCIDevice
// status. Without overwrite, it only fills in an empty status group, for example when the group was
// created by binding vfio-pci and an earlier lookup failed. A device without a group is left as is.
func (h *Handler) refreshIOMMUGroup(pd *v1beta1.PCIDevice, overwrite bool) (*v1beta1.PCIDevice, error) {
	if pd.Status.IOMMUGroup != "" && !overwrite {
		return pd, nil
	}
	group, err := getGroupMap(pd.Status.Address)
	if err != nil {
		if errors.Is(err, iommu.ErrGroupNotFound) {
			return pd, nil
		}
		return pd, err
	}
	if group == pd.Status.IOMMUGroup {
		return pd, nil
	}
	logrus.Infof("recording IOMMU group %s for pcidevice %s (was %q)", group, pd.Name, pd.Status.IOMMUGroup)
	pdCopy := pd.DeepCopy()
	pdCopy.Status.IOMMUGroup = group
	return h.pdClient.UpdateStatus(pdCopy)
}

func (h *Handler) reconcilePCIDeviceClaims(_ string, pdc *v1beta1.PCIDeviceClaim) (*v1beta1.PCIDeviceClaim, error) {

	if pdc == nil || pdc.DeletionTimestamp != nil || (pdc.Spec.NodeName != h.nodeName) {
		return pdc, nil
	}

	if found, err := checkVFIOModules(); !found {
		if err != nil {
			return pdc, fmt.Errorf("error checking vfio modules: %v", err)
		}
		logrus.Infof("Modules not loaded, retrying in 3 seconds")
		loadVfioDrivers()
		h.pdcClient.EnqueueAfter(pdc.Name, 3*time.Second)
		return pdc, nil
	}

	pdcCopy := pdc.DeepCopy()
	// Get the PCIDevice object for the PCIDeviceClaim
	pd, err := h.getPCIDeviceForClaim(pdc)
	if pd == nil {
		return pdc, err
	}
	// driver the device uses before passthrough, recorded as KernelDriverToUnbind
	driverBeforePassthrough := driverBeforePassthroughOf(pd)

	pd, err = h.refreshIOMMUGroup(pd, false)
	if err != nil {
		return pdc, err
	}

	groupErr := checkGroupMap(pd)
	if groupErr != nil {
		// Some kernels (for example arm64 with ACPI/IORT) create the IOMMU group of a device only when
		// a driver probes it. Bind the device to vfio-pci first, then check the group again.
		if !errors.Is(groupErr, iommu.ErrGroupNotFound) || skipDeviceBindingOp(pdc) {
			return pdc, groupErr
		}
		logrus.Infof("pcidevice %s has no IOMMU group, binding it to vfio-pci before checking again", pd.Name)
	}

	// When DisableResourcePooling is set, persist the per-device resource name on the
	// PCIDevice object so that the frontend (and any other consumer) can read
	// pd.Status.ResourceName uniformly without needing claim-level awareness.
	if pdc.Spec.DisableResourcePooling {
		pd, err = h.ensureIndividualDeviceResourceName(pd)
		if err != nil {
			return pdc, fmt.Errorf("error setting individual device resource name: %v", err)
		}
	}

	lock.Lock()
	defer lock.Unlock()

	if err := h.permitHostDeviceInKubeVirt(pd); err != nil {
		return pdc, fmt.Errorf("error updating kubevirt CR: %v", err)
	}

	// Find the DevicePlugin
	resourceName := pd.Status.ResourceName

	// Enable PCI Passthrough on the device by binding it to vfio-pci driver
	// for certain devices like nvidia vGPUs on kernel 6.8+ the vGPU is passed
	// through as a normal PCIdevice but we need to skip binding to vfio driver
	if !skipDeviceBindingOp(pdc) {
		pd, err = h.attemptToEnablePassthrough(pd, pdc)
		if err != nil {
			return pdc, err
		}
		if groupErr != nil {
			// the group was missing before the bind, so record whatever group the bind created
			pd, err = h.refreshIOMMUGroup(pd, true)
			if err != nil {
				return pdc, err
			}
			if err := checkGroupMap(pd); err != nil {
				return pdc, err
			}
		}
	} else {
		// because device is not going to be bound to vfio
		// this is likely a vgpu device
		// so we are going to check resourceName generated by vgpu controller from pdc annotation
		// and pdc as enabled
		pdc.Status.PassthroughEnabled = true
		if val, ok := pdc.Annotations[v1beta1.PCIDeviceOverrideResourceName]; ok {
			resourceName = val
		}

	}

	dp := deviceplugins.Find(
		resourceName,
		h.devicePlugins,
	)
	if dp == nil {
		pds := []*v1beta1.PCIDevice{pd}
		dp, err = h.createDevicePlugin(pds, pdc, resourceName)
		if err != nil {
			return pdc, err
		}
		// new plugin created. Need to store state.
		h.devicePlugins[resourceName] = dp
	} else {
		// Add the Device to the DevicePlugin
		if err := dp.AddDevice(pd, pdc); err != nil {
			return pdc, err
		}
	}

	if !pdcCopy.Status.PassthroughEnabled {
		pdcCopy.Status.PassthroughEnabled = true
		pdcCopy.Status.KernelDriverToUnbind = driverBeforePassthrough
		return h.pdcClient.UpdateStatus(pdcCopy)
	}

	return pdc, nil
}

func (h *Handler) createDevicePlugin(
	pds []*v1beta1.PCIDevice,
	pdc *v1beta1.PCIDeviceClaim,
	resourceName string,
) (*deviceplugins.PCIDevicePlugin, error) {
	dp := deviceplugins.Create(h.ctx, resourceName, pdc.Spec.Address, pds)
	// Start the DevicePlugin
	if pdc.Status.PassthroughEnabled && !dp.Started() {
		err := h.startDevicePlugin(dp)
		if err != nil {
			return nil, err
		}
	}
	return dp, nil
}

func (h *Handler) permitHostDeviceInKubeVirt(pd *v1beta1.PCIDevice) error {
	logrus.Infof("Adding %s to KubeVirt list of permitted devices", pd.Name)
	kv, err := h.virtClient.KubeVirt(DefaultNS).Get(h.ctx, KubevirtCR, metav1.GetOptions{})
	if err != nil {
		msg := fmt.Sprintf("cannot obtain KubeVirt CR: %v", err)
		return errors.New(msg)
	}

	kvCopy := reconcileKubevirtCR(kv, pd)
	if !reflect.DeepEqual(kv.Spec.Configuration.PermittedHostDevices, kvCopy.Spec.Configuration.PermittedHostDevices) {
		_, err := h.virtClient.KubeVirt(DefaultNS).Update(h.ctx, kvCopy, metav1.UpdateOptions{})
		return err
	}

	return nil
}

func reconcileKubevirtCR(kvObj *kubevirtv1.KubeVirt, pd *v1beta1.PCIDevice) *kubevirtv1.KubeVirt {
	kv := kvObj.DeepCopy()
	if kv.Spec.Configuration.PermittedHostDevices == nil {
		kv.Spec.Configuration.PermittedHostDevices = &kubevirtv1.PermittedHostDevices{
			PciHostDevices: []kubevirtv1.PciHostDevice{},
		}
	}

	resourceName := pd.Status.ResourceName

	for i := range kv.Spec.Configuration.PermittedHostDevices.PciHostDevices {
		if kv.Spec.Configuration.PermittedHostDevices.PciHostDevices[i].ResourceName == resourceName {
			// resourceName exists already in kubevirt cr
			// ensure external resource provider is set to true for the device
			kv.Spec.Configuration.PermittedHostDevices.PciHostDevices[i].ExternalResourceProvider = true
			return kv
		}
	}

	vendorID := pd.Status.VendorID
	deviceID := pd.Status.DeviceID
	devToPermit := kubevirtv1.PciHostDevice{
		PCIVendorSelector:        fmt.Sprintf("%s:%s", vendorID, deviceID),
		ResourceName:             resourceName,
		ExternalResourceProvider: true,
	}
	kv.Spec.Configuration.PermittedHostDevices.PciHostDevices = append(kv.Spec.Configuration.PermittedHostDevices.PciHostDevices, devToPermit)

	return kv
}

func (h *Handler) getPCIDeviceForClaim(pdc *v1beta1.PCIDeviceClaim) (*v1beta1.PCIDevice, error) {
	// Get PCIDevice for the PCIDeviceClaim
	if pdc.OwnerReferences == nil {
		msg := fmt.Sprintf("Cannot find PCIDevice that owns %s", pdc.Name)
		return nil, errors.New(msg)
	}
	name := pdc.OwnerReferences[0].Name
	pd, err := h.pdClient.Get(name, metav1.GetOptions{})
	if err != nil {
		logrus.Errorf("error getting claim's device: %s", err)
		return nil, err
	}
	return pd, nil
}

func (h *Handler) startDevicePlugin(
	dp *deviceplugins.PCIDevicePlugin,
) error {
	if dp.Started() {
		return nil
	}
	// Start the plugin
	stop := make(chan struct{})
	go func() {
		err := dp.Start(stop)
		if err != nil {
			logrus.Errorf("error starting %s device plugin: %s", dp.GetDeviceName(), err)
		}
		// TODO: test if deleting this stops the DevicePlugin
		<-stop
	}()
	dp.SetStarted(stop)
	return nil
}

func (h *Handler) attemptToEnablePassthrough(pd *v1beta1.PCIDevice, pdc *v1beta1.PCIDeviceClaim) (*v1beta1.PCIDevice, error) {
	if !deviceBoundToDriver(pciDriverPath(vfioPCIDriver), pd.Status.Address) {
		logrus.Infof("Enabling passthrough for PDC: %s", pdc.Name)
		// Only unbind from driver is a driver is currently in use
		if strings.TrimSpace(pd.Status.KernelDriverInUse) != "" {
			err := unbindDeviceFromDriver(pd.Status.Address, pd.Status.KernelDriverInUse)
			if err != nil {
				return pd, err
			}
		}

		originalDriver, ok := pd.Annotations[v1beta1.PciDeviceDriver]
		if ok {
			err := unbindDeviceFromDriver(pd.Status.Address, originalDriver)
			if err != nil {
				return pd, err
			}
		}
		// Enable PCI Passthrough by binding the device to the vfio-pci driver
		updated, err := h.enablePassthrough(pd)
		if err != nil {
			return pd, err
		}
		pd = updated
	}

	pdc.Status.PassthroughEnabled = true
	return pd, nil

}

// driverBeforePassthroughOf returns the driver the device used before passthrough.
// A reconcile that retries after the device was already bound to vfio-pci sees
// vfio-pci in the status, so fall back to the driver recorded at discovery.
func driverBeforePassthroughOf(pd *v1beta1.PCIDevice) string {
	driver := pd.Status.KernelDriverInUse
	if driver == vfioPCIDriver {
		if original := pd.Annotations[v1beta1.PciDeviceDriver]; original != "" && original != vfioPCIDriver {
			return original
		}
	}
	return driver
}

func (h *Handler) unbindOrphanedPCIDevices() error {
	pdcs, err := h.pdcClient.List(metav1.ListOptions{})
	if err != nil {
		return err
	}
	pds, err := h.pdClient.List(metav1.ListOptions{})
	if err != nil {
		return err
	}
	orphanedPCIDevices, err := getOrphanedPCIDevices(pdcs, pds, h.nodeName)
	if err != nil {
		return err
	}
	for _, pd := range orphanedPCIDevices.Items {
		if err := unbindOrphanedPCIDevice(pd.Status.Address); err != nil {
			return err
		}
	}
	return nil
}

// unbindOrphanedPCIDevice unbinds an unclaimed device from vfio-pci and clears the driver_override
// set by bindDeviceToVFIOPCIDriver, so that its native driver can bind it again.
func unbindOrphanedPCIDevice(addr string) error {
	if err := unbindDeviceFromDriver(addr, vfioPCIDriver); err != nil {
		return err
	}
	if err := clearDriverOverride(addr); err != nil {
		return fmt.Errorf("failed clearing driver_override of %s: %w", addr, err)
	}
	return nil
}

// OnDeviceChange will watch the PCIDevice objects and trigger a reconcile of related PCIDeviceClaims if the underlying PCIDevice objects has a change.
// this can happen at reboot when device driver is updated to reflect in use device driver
func (h *Handler) OnDeviceChange(_ string, _ string, obj runtime.Object) ([]relatedresource.Key, error) {
	if pd, ok := obj.(*v1beta1.PCIDevice); ok {
		if pd.Status.NodeName == h.nodeName && pd.Status.KernelDriverInUse != vfioPCIDriver {
			pdcList, err := h.pdcClient.List(metav1.ListOptions{LabelSelector: fmt.Sprintf("nodename=%s", h.nodeName)})
			if err != nil {
				return nil, fmt.Errorf("error listing PCIDeviceClaims during device watch: %v", err)
			}
			var rr []relatedresource.Key
			for _, v := range pdcList.Items {
				for _, owner := range v.GetOwnerReferences() {
					if owner.Kind == pd.Kind && owner.APIVersion == pd.APIVersion && owner.Name == pd.Name {
						rr = append(rr, relatedresource.NewKey(v.Namespace, v.Name))
					}
				}
			}
			return rr, nil
		}
	}

	return nil, nil
}

func (h *Handler) bindDeviceToOriginalDriver(pd *v1beta1.PCIDevice) error {
	address := pd.Status.Address
	orgDriver, ok := pd.Annotations[v1beta1.PciDeviceDriver]

	if !ok {
		logrus.Infof("no annotation %s found for original device driver on pcidevice %s, ignoring bind to original driver", v1beta1.PciDeviceDriver, pd.Name)
		return nil
	}

	if orgDriver == "" {
		logrus.Debugf("no original driver present on pcidevice: %s", pd.Name)
		return nil
	}

	orgDriverPath := "/sys/bus/pci/drivers/" + orgDriver
	if deviceBoundToDriver(orgDriverPath, address) {
		return nil
	}

	logrus.Debugf("Binding device %s [%s] to %s", pd.Name, address, orgDriver)
	file, err := os.OpenFile(fmt.Sprintf("/sys/bus/pci/drivers/%s/bind", orgDriver), os.O_WRONLY, 0200)
	if err != nil {
		logrus.Errorf("Error opening bind file: %s", err)
		return err
	}
	_, err = file.WriteString(address)
	if err != nil {
		logrus.Errorf("Error writing to bind file: %s", err)
		file.Close()
		return err
	}
	file.Close()
	pdCopy := pd.DeepCopy()

	// update to reflect the original driver
	pdCopy.Status.KernelDriverInUse = orgDriver
	_, err = h.pdClient.UpdateStatus(pdCopy)
	return err
}

func deviceBoundToDriver(driverPath string, pciAddress string) bool {
	_, err := os.Stat(fmt.Sprintf("%s/%s", driverPath, pciAddress))
	return err == nil
}

func skipDeviceBindingOp(pd *v1beta1.PCIDeviceClaim) bool {
	if pd.Annotations == nil {
		return false
	}

	if _, ok := pd.Annotations[v1beta1.SkipVFIOBindingAnnotationKey]; ok {
		return true
	}

	return false
}
