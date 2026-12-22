package deviceplugins

/* This file was part of the KubeVirt project, copied to this project
 * to get around private package issues.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 *
 * Copyright 2023 SUSE, LLC.
 *
 */

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/sirupsen/logrus"
	"google.golang.org/grpc"
	"kubevirt.io/client-go/log"
	"kubevirt.io/kubevirt/pkg/util"
	pluginapi "kubevirt.io/kubevirt/pkg/virt-handler/device-manager/deviceplugin/v1beta1"

	"github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
)

const (
	vfioDevicePath    = "/dev/vfio/"
	vfioMount         = "/dev/vfio/vfio"
	pciBasePath       = "/sys/bus/pci/devices"
	connectionTimeout = 120 * time.Second // Google gRPC default timeout
	PCIResourcePrefix = "PCI_RESOURCE"
)

type PCIDevice struct {
	pciID      string
	driver     string
	pciAddress string
	iommuGroup string
	numaNode   int
	isVGPU     bool
}

type PCIDevicePlugin struct {
	pcidevs             []*PCIDevice
	devs                []*pluginapi.Device
	server              *grpc.Server
	socketPath          string
	stop                <-chan struct{}
	health              chan deviceHealth
	devicePath          string
	resourceName        string
	done                chan struct{}
	deviceRoot          string
	sysDevRoot          string
	healthCheckInterval time.Duration
	iommuToPCIMap       map[string]string
	initialized         bool
	lock                *sync.Mutex
	deregistered        chan struct{}
	starter             *DeviceStarter
	ctx                 context.Context
}

type DeviceStarter struct {
	started  bool
	stopChan chan struct{}
	backoff  []time.Duration
}

func (dp *PCIDevicePlugin) GetPCIDevices() []*PCIDevice {
	return dp.pcidevs
}

// Not adding more data to the struct, it's big enough already
func (dp *PCIDevicePlugin) GetCount() int {
	var count int
	for _, dev := range dp.devs {
		if dev.Health == pluginapi.Healthy {
			count++
		}
	}
	return count
}

func (d *PCIDevice) GetID() string {
	return d.pciID
}

func (dp *PCIDevicePlugin) SetSysDevRoot(root string) {
	dp.sysDevRoot = root
}

func (dp *PCIDevicePlugin) SetHealthCheckInterval(interval time.Duration) {
	dp.healthCheckInterval = interval
}

func NewPCIDevicePlugin(ctx context.Context, pciDevices []*PCIDevice, resourceName string) *PCIDevicePlugin {
	serverSock := SocketPath(strings.ReplaceAll(resourceName, "/", "-"))
	iommuToPCIMap := make(map[string]string)

	initHandler()

	devs := constructDPIdevices(pciDevices, iommuToPCIMap)
	dpi := &PCIDevicePlugin{
		pcidevs:             pciDevices,
		devs:                devs,
		socketPath:          serverSock,
		resourceName:        resourceName,
		devicePath:          vfioDevicePath,
		deviceRoot:          util.HostRootMount,
		sysDevRoot:          v1beta1.SysDevRoot,
		healthCheckInterval: 2 * time.Second,
		iommuToPCIMap:       iommuToPCIMap,
		health:              make(chan deviceHealth),
		initialized:         false,
		lock:                &sync.Mutex{},
		starter: &DeviceStarter{
			started:  false,
			stopChan: make(chan struct{}),
			backoff:  defaultBackoffTime,
		},
		ctx: ctx,
	}
	return dpi
}

func constructDPIdevices(pciDevices []*PCIDevice, iommuToPCIMap map[string]string) (devs []*pluginapi.Device) {
	for _, pciDevice := range pciDevices {
		iommuToPCIMap[pciDevice.pciAddress] = pciDevice.iommuGroup
		dpiDev := &pluginapi.Device{
			ID:     string(pciDevice.pciID),
			Health: pluginapi.Unhealthy,
		}
		if pciDevice.numaNode >= 0 {
			numaInfo := &pluginapi.NUMANode{
				ID: int64(pciDevice.numaNode),
			}
			dpiDev.Topology = &pluginapi.TopologyInfo{
				Nodes: []*pluginapi.NUMANode{numaInfo},
			}
		}
		devs = append(devs, dpiDev)
	}
	return
}

var defaultBackoffTime = []time.Duration{1 * time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second}

// Set Started is used after a call to Start. It's purpose is to set the private starter properly
func (dp *PCIDevicePlugin) SetStarted(stop chan struct{}) {
	c := dp.starter
	c.stopChan = stop
	c.started = true
	logrus.Infof("Started DevicePlugin: %s", dp.resourceName)
}

func (dp *PCIDevicePlugin) Started() bool {
	return dp.starter.started
}

func (dp *PCIDevicePlugin) Stop() error {
	return dp.stopDevicePlugin()
}

// Start starts the device plugin
func (dp *PCIDevicePlugin) Start(stop <-chan struct{}) (err error) {
	logger := log.DefaultLogger()
	dp.stop = stop
	dp.done = make(chan struct{})
	dp.deregistered = make(chan struct{})

	err = dp.cleanup()
	if err != nil {
		return err
	}

	sock, err := net.Listen("unix", dp.socketPath)
	if err != nil {
		return fmt.Errorf("error creating GRPC server socket: %v", err)
	}

	dp.server = grpc.NewServer([]grpc.ServerOption{}...)

	pluginapi.RegisterDevicePluginServer(dp.server, dp)

	errChan := make(chan error, 1)

	go func() {
		errChan <- dp.server.Serve(sock)
	}()

	err = waitForGRPCServer(dp.ctx, dp.socketPath, connectionTimeout)
	if err != nil {
		return fmt.Errorf("error starting the GRPC server: %v", err)
	}

	err = dp.register()
	if err != nil {
		return fmt.Errorf("error registering with device plugin manager: %v", err)
	}

	dp.setInitialized(true)
	logger.Infof("Initialized DevicePlugin: %s", dp.resourceName)
	dp.starter.started = true
	err = <-errChan

	return err
}

func (dp *PCIDevicePlugin) ListAndWatch(_ *pluginapi.Empty, s pluginapi.DevicePlugin_ListAndWatchServer) error {

	errChan := make(chan error, 1)
	go func() {
		errChan <- dp.healthCheck()
	}()

	emptyList := []*pluginapi.Device{}
	// never hold dp.lock across s.Send: it can block on gRPC flow control
	err := s.Send(&pluginapi.ListAndWatchResponse{Devices: dp.snapshotDevices()})
	if err != nil {
		return err
	}
	done := false
	for {
		select {
		case devHealth := <-dp.health:
			devs := dp.updateHealth(devHealth)
			if err := s.Send(&pluginapi.ListAndWatchResponse{Devices: devs}); err != nil {
				return err
			}
		case <-dp.stop:
			done = true
		case <-dp.done:
			done = true
		}
		if done {
			break
		}
	}
	// Send empty list to increase the chance that the kubelet acts fast on stopped device plugins
	// There exists no explicit way to deregister devices
	if err := s.Send(&pluginapi.ListAndWatchResponse{Devices: emptyList}); err != nil {
		log.DefaultLogger().Reason(err).Infof("%s device plugin failed to deregister: %s", dp.resourceName, err)
	}
	close(dp.deregistered)
	return <-errChan
}

func (dp *PCIDevicePlugin) Allocate(_ context.Context, r *pluginapi.AllocateRequest) (*pluginapi.AllocateResponse, error) {
	logrus.Debugf("Allocate request %s", r.String())
	resourceNameEnvVar := util.ResourceNameToEnvVar(PCIResourcePrefix, dp.resourceName)
	allocatedDevices := []string{}
	resp := new(pluginapi.AllocateResponse)
	containerResponse := new(pluginapi.ContainerAllocateResponse)

	for _, request := range r.ContainerRequests {
		deviceSpecs := make([]*pluginapi.DeviceSpec, 0)
		for _, devID := range request.DevicesIDs {
			// translate device's iommu group to its pci address
			logrus.Debugf("looking up deviceID %s in map %v", devID, dp.iommuToPCIMap)
			iommuGroup, exist := dp.iommuToPCIMap[devID] // not finding device ids
			if exist {
				// if device exists, check if there other devices
				// in the same iommuGroup, and append these too
				allocatedDevices = append(allocatedDevices, devID)
				for devPCIAddress, ig := range dp.iommuToPCIMap {
					if ig == iommuGroup {
						allocatedDevices = append(allocatedDevices, devPCIAddress)
					}
				}
				deviceSpecs = append(deviceSpecs, formatVFIODeviceSpecs(iommuGroup)...)
			} else {
				continue // break execution of loop as we are not handling this device
			}
		}
		containerResponse.Devices = deviceSpecs
		envVar := make(map[string]string)
		envVar[resourceNameEnvVar] = strings.Join(allocatedDevices, ",")

		containerResponse.Envs = envVar
		resp.ContainerResponses = append(resp.ContainerResponses, containerResponse)
	}
	logrus.Debugf("Allocate response %v", resp)
	return resp, nil
}

func (dp *PCIDevicePlugin) isVGPUDevice(pciDev *PCIDevice) bool {
	if pciDev.isVGPU {
		return true
	}
	// Check sysfs: if /sys/bus/pci/devices/<pciAddress>/nvidia exists
	nvidiaDir := filepath.Join(dp.sysDevRoot, pciDev.pciAddress, "nvidia")
	if _, err := os.Stat(nvidiaDir); err == nil {
		pciDev.isVGPU = true
		return true
	}
	return false
}

func (dp *PCIDevicePlugin) checkDeviceHealth(pciDev *PCIDevice) string {
	if dp.isVGPUDevice(pciDev) {
		vgpuTypePath := filepath.Join(dp.sysDevRoot, pciDev.pciAddress, "nvidia", v1beta1.CurrentVGPUType)
		data, err := os.ReadFile(vgpuTypePath)
		if err != nil {
			return pluginapi.Unhealthy
		}
		currentType := strings.TrimSpace(string(data))
		if currentType == "" || currentType == "0" {
			return pluginapi.Unhealthy
		}
		return pluginapi.Healthy
	}

	// Regular PCI passthrough device
	iommuGroup, ok := dp.iommuToPCIMap[pciDev.pciAddress]
	if !ok || iommuGroup == "" {
		return pluginapi.Unhealthy
	}
	vfioDevice := filepath.Join(dp.deviceRoot, dp.devicePath, iommuGroup)
	if _, err := os.Stat(vfioDevice); err == nil {
		return pluginapi.Healthy
	}
	return pluginapi.Unhealthy
}

// snapshotDevices returns a deep copy of dp.devs taken under lock, so the
// result can be sent to kubelet without holding the lock.
func (dp *PCIDevicePlugin) snapshotDevices() []*pluginapi.Device {
	dp.lock.Lock()
	defer dp.lock.Unlock()
	return dp.snapshotDevicesLocked()
}

func (dp *PCIDevicePlugin) snapshotDevicesLocked() []*pluginapi.Device {
	devs := make([]*pluginapi.Device, 0, len(dp.devs))
	for _, dev := range dp.devs {
		devs = append(devs, &pluginapi.Device{ID: dev.ID, Health: dev.Health, Topology: dev.Topology})
	}
	return devs
}

// updateHealth applies a health update and returns a snapshot of all devices.
func (dp *PCIDevicePlugin) updateHealth(h deviceHealth) []*pluginapi.Device {
	dp.lock.Lock()
	defer dp.lock.Unlock()
	for _, dev := range dp.devs {
		if h.DevID == dev.ID {
			dev.Health = h.Health
		}
	}
	return dp.snapshotDevicesLocked()
}

// snapshotPCIDevices returns a copy of the pcidevs slice, safe to iterate
// while AddDevice appends to the original.
func (dp *PCIDevicePlugin) snapshotPCIDevices() []*PCIDevice {
	dp.lock.Lock()
	defer dp.lock.Unlock()
	return append([]*PCIDevice(nil), dp.pcidevs...)
}

// currentHealth returns the health last advertised for the device, under lock.
func (dp *PCIDevicePlugin) currentHealth(id string) (string, bool) {
	dp.lock.Lock()
	defer dp.lock.Unlock()
	for _, dev := range dp.devs {
		if dev.ID == id {
			return dev.Health, true
		}
	}
	return "", false
}

func (dp *PCIDevicePlugin) healthCheck() error {
	logger := log.DefaultLogger()
	monitoredDevices := make(map[string]string)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("failed to creating a fsnotify watcher: %v", err)
	}
	defer watcher.Close()

	// This way we don't have to mount /dev from the node
	devicePath := filepath.Join(dp.deviceRoot, dp.devicePath)

	// Start watching the files before we check for their existence to avoid races
	dirName := filepath.Dir(devicePath)
	if err := watcher.Add(dirName); err != nil {
		logger.Reason(err).Warningf("failed to add device root path %s to watcher", dirName)
	}

	if _, err := os.Stat(devicePath); err == nil {
		_ = watcher.Add(devicePath)
	}

	// probe all devices
	for _, dev := range dp.devs {
		// get iommuGroup from PCI Addr
		for pciAddr, iommuGroup := range dp.iommuToPCIMap {
			if pciAddr == dev.ID {
				vfioDevice := filepath.Join(devicePath, iommuGroup)
				if _, err := os.Stat(vfioDevice); err == nil {
					_ = watcher.Add(vfioDevice)
				}
				monitoredDevices[dev.ID] = vfioDevice
			}
		}
	}

	dirName = filepath.Dir(dp.socketPath)
	if err := watcher.Add(dirName); err != nil {
		return fmt.Errorf("failed to add the device-plugin kubelet path to the watcher: %v", err)
	}
	if _, err := os.Stat(dp.socketPath); err == nil {
		_ = watcher.Add(dp.socketPath)
	}

	interval := dp.healthCheckInterval
	if interval == 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Run initial health check for all devices
	for _, pciDev := range dp.snapshotPCIDevices() {
		health := dp.checkDeviceHealth(pciDev)
		if health == pluginapi.Healthy {
			select {
			case dp.health <- deviceHealth{
				DevID:  pciDev.pciAddress,
				Health: pluginapi.Healthy,
			}:
			case <-dp.stop:
				return nil
			}
		}
	}

	for {
		select {
		case <-dp.stop:
			return nil
		case <-ticker.C:
			for _, pciDev := range dp.snapshotPCIDevices() {
				health := dp.checkDeviceHealth(pciDev)
				if current, ok := dp.currentHealth(pciDev.pciAddress); ok && current != health {
					logger.Infof("device %s health changed to %s for plugin %s", pciDev.pciAddress, health, dp.resourceName)
					select {
					case dp.health <- deviceHealth{
						DevID:  pciDev.pciAddress,
						Health: health,
					}:
					case <-dp.stop:
						return nil
					}
				}
			}
		case err := <-watcher.Errors:
			logger.Reason(err).Errorf("error watching devices and device plugin directory")
		case event := <-watcher.Events:
			logger.V(4).Infof("health Event: %v", event)
			if monDevID, exist := monitoredDevices[event.Name]; exist {
				if event.Op == fsnotify.Create {
					for _, pciDev := range dp.pcidevs {
						if pciDev.pciAddress == monDevID {
							health := dp.checkDeviceHealth(pciDev)
							if health == pluginapi.Healthy {
								logger.Infof("monitored device %s appeared and healthy", dp.resourceName)
								select {
								case dp.health <- deviceHealth{
									DevID:  monDevID,
									Health: pluginapi.Healthy,
								}:
								case <-dp.stop:
									return nil
								}
							}
						}
					}
				} else if (event.Op == fsnotify.Remove) || (event.Op == fsnotify.Rename) {
					logger.Infof("monitored device %s disappeared", dp.resourceName)
					select {
					case dp.health <- deviceHealth{
						DevID:  monDevID,
						Health: pluginapi.Unhealthy,
					}:
					case <-dp.stop:
						return nil
					}
				}
			} else if event.Name == dp.socketPath && event.Op == fsnotify.Remove {
				logger.Infof("device socket file for device %s was removed, kubelet probably restarted.", dp.resourceName)
				return nil
			}
		}
	}
}

func (dp *PCIDevicePlugin) GetDevicePath() string {
	return dp.devicePath
}

func (dp *PCIDevicePlugin) GetDeviceName() string {
	return dp.resourceName
}

// Stop stops the gRPC server
func (dp *PCIDevicePlugin) stopDevicePlugin() error {
	defer func() {
		if !IsChanClosed(dp.done) {
			close(dp.done)
		}
	}()

	// Give the device plugin one second to properly deregister
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	select {
	case <-dp.deregistered:
	case <-ticker.C:
	}

	dp.server.Stop()
	dp.setInitialized(false)
	return dp.cleanup()
}

// Register the device plugin for the given resourceName with Kubelet.
func (dp *PCIDevicePlugin) register() error {
	conn, err := gRPCConnect(dp.ctx, pluginapi.KubeletSocket, connectionTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()

	client := pluginapi.NewRegistrationClient(conn)
	reqt := &pluginapi.RegisterRequest{
		Version:      pluginapi.Version,
		Endpoint:     path.Base(dp.socketPath),
		ResourceName: dp.resourceName,
	}

	_, err = client.Register(context.Background(), reqt)
	if err != nil {
		return err
	}
	return nil
}

func (dp *PCIDevicePlugin) cleanup() error {
	if err := os.Remove(dp.socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return nil
}

func (dp *PCIDevicePlugin) GetDevicePluginOptions(_ context.Context, _ *pluginapi.Empty) (*pluginapi.DevicePluginOptions, error) {
	options := &pluginapi.DevicePluginOptions{
		PreStartRequired: false,
	}
	return options, nil
}

func (dp *PCIDevicePlugin) PreStartContainer(_ context.Context, _ *pluginapi.PreStartContainerRequest) (*pluginapi.PreStartContainerResponse, error) {
	res := &pluginapi.PreStartContainerResponse{}
	return res, nil
}

func (dp *PCIDevicePlugin) GetInitialized() bool {
	dp.lock.Lock()
	defer dp.lock.Unlock()
	return dp.initialized
}

func (dp *PCIDevicePlugin) setInitialized(initialized bool) {
	dp.lock.Lock()
	dp.initialized = initialized
	dp.lock.Unlock()
}
