package deviceplugins

import (
	"context"

	"github.com/sirupsen/logrus"
	pluginapi "kubevirt.io/kubevirt/pkg/virt-handler/device-manager/deviceplugin/v1beta1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

func (dp *PCIDevicePlugin) MarkPCIDeviceAsHealthy(_ string, pciAddress string) {
	go func() {
		dp.health <- deviceHealth{
			DevID:  pciAddress,
			Health: pluginapi.Healthy,
		}
	}()
}

func (dp *PCIDevicePlugin) MarkPCIDeviceAsUnhealthy(pciAddress string) {
	go func() {
		dp.health <- deviceHealth{
			DevID:  pciAddress,
			Health: pluginapi.Unhealthy,
		}
	}()
}

// Looks for a PCIDevicePlugin with that resourceName, and returns it, or an error if it doesn't exist
func Find(
	resourceName string,
	dps map[string]*PCIDevicePlugin,
) *PCIDevicePlugin {
	dp, found := dps[resourceName]
	if !found {
		return nil
	}
	return dp
}

// Creates a new PCIDevicePlugin with that resourceName, and returns it
func Create(ctx context.Context,
	resourceName string,
	pciAddressInitial string, // the initial PCI address, kept for API compatibility
	pdsWithSameResourceName []*v1beta1.PCIDevice,
) *PCIDevicePlugin {
	// Check if there are any PCIDevicePlugins with that resourceName
	pcidevs := make([]*PCIDevice, 0, len(pdsWithSameResourceName))
	for _, pd := range pdsWithSameResourceName {
		isVGPU := false
		if pd.Labels != nil && pd.Labels[v1beta1.ParentSRIOVGPUDeviceLabel] != "" {
			isVGPU = true
		}
		pcidevs = append(pcidevs, &PCIDevice{
			pciID:      pd.Status.Address,
			driver:     pd.Status.KernelDriverInUse,
			pciAddress: pd.Status.Address, // this redundancy is here to distinguish between the ID and the PCI Address. They have the same value but mean different things
			iommuGroup: pd.Status.IOMMUGroup,
			isVGPU:     isVGPU,
		})
	}
	// Create the DevicePlugin - initial health is determined by healthCheck()
	dp := NewPCIDevicePlugin(ctx, pcidevs, resourceName)
	return dp
}

// This function adds the PCIDevice to the device plugin, or creates the device plugin if it doesn't exist
func (dp *PCIDevicePlugin) AddDevice(pd *v1beta1.PCIDevice, pdc *v1beta1.PCIDeviceClaim) error {
	dp.lock.Lock()
	defer dp.lock.Unlock()

	_, exists := dp.iommuToPCIMap[pd.Status.Address]

	// made AddDevice idempotent to make reconciles easier
	// if device address doesnt exist in iommuGroupMap then it needs to be added
	// if it exists then no-op
	if !exists {
		resourceName := pd.Status.ResourceName
		if pdc != nil && pdc.Annotations != nil {
			if val, ok := pdc.Annotations[v1beta1.PCIDeviceOverrideResourceName]; ok {
				resourceName = val
			}
		}
		logrus.Infof("Adding new claimed %s to device plugin", resourceName)

		isVGPU := false
		if pd.Labels != nil && pd.Labels[v1beta1.ParentSRIOVGPUDeviceLabel] != "" {
			isVGPU = true
		} else if pdc != nil {
			if pdc.Labels != nil && pdc.Labels[v1beta1.ParentSRIOVGPUDeviceLabel] != "" {
				isVGPU = true
			} else if _, ok := pdc.Annotations[v1beta1.SkipVFIOBindingAnnotationKey]; ok {
				// same presence-only semantics as skipDeviceBindingOp
				isVGPU = true
			}
		}

		pcidev := &PCIDevice{
			pciID:      pd.Status.Address,
			driver:     pd.Status.KernelDriverInUse,
			pciAddress: pd.Status.Address,
			iommuGroup: pd.Status.IOMMUGroup,
			isVGPU:     isVGPU,
		}
		pcidevs := []*PCIDevice{pcidev}
		devs := constructDPIdevices(pcidevs, dp.iommuToPCIMap)
		dp.pcidevs = append(dp.pcidevs, pcidev)
		dp.devs = append(dp.devs, devs...)

		// If device plugin is already running and the added device is currently healthy,
		// notify the health channel
		if dp.Started() {
			health := dp.checkDeviceHealth(pcidev)
			if health == pluginapi.Healthy {
				go func(addr string) {
					select {
					case dp.health <- deviceHealth{
						DevID:  addr,
						Health: pluginapi.Healthy,
					}:
					case <-dp.stop:
					}
				}(pd.Status.Address)
			}
		}
	}

	return nil
}

// This function adds the PCIDevice to the device plugin, or creates the device plugin if it doesn't exist
func (dp *PCIDevicePlugin) RemoveDevice(pd *v1beta1.PCIDevice, pdc *v1beta1.PCIDeviceClaim) error {
	resourceName := pd.Status.ResourceName
	if dp != nil {
		logrus.Infof("Removing %s from device plugin", resourceName)
		dp.MarkPCIDeviceAsUnhealthy(pdc.Spec.Address)
	}
	return nil
}
