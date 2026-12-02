package pcidevice

import (
	"context"
	"testing"

	"github.com/jaypipes/ghw"
	"github.com/jaypipes/ghw/pkg/pci"
	"github.com/jaypipes/pcidb"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1beta1 "github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/pcidevices/pkg/util/fakeclients"
)

const (
	defaultPCIDeviceSnapshot = "../../../tests/snapshots/linux-amd64-e147d239df014921c6cbb49fbc3d6c41.tar.gz"
)

func Test_reconcilePCIDevices(t *testing.T) {
	assert := require.New(t)
	client := fake.NewSimpleClientset()

	pci, err := ghw.PCI(ghw.WithSnapshot(ghw.SnapshotOptions{
		Path: defaultPCIDeviceSnapshot,
	}))
	assert.NoError(err, "expected no error during snapshot loading")

	h := Handler{
		client:                  fakeclients.PCIDevicesClient(client.DevicesV1beta1().PCIDevices),
		sriovNetworkDeviceCache: fakeclients.SriovDevicesCache(client.DevicesV1beta1().SRIOVNetworkDevices),
		pci:                     pci,
		skipAddresses:           []string{"0000:04:00.1"}, //address of eno5 interface in the snapshot
	}

	err = h.ReconcilePCIDevices("TEST_NODE")
	assert.NoError(err, "expected no error during pcidevice reconcile")
	// check if GPU device is created. Default Name is TEST_NODE-000008000
	gpuDevice, err := client.DevicesV1beta1().PCIDevices().Get(context.TODO(), "TEST_NODE-000008000", metav1.GetOptions{})
	assert.NoError(err, "expected no error while listing GPU")
	assert.NotNil(gpuDevice, "expected to find a GPU device")
	_, err = client.DevicesV1beta1().PCIDevices().Get(context.TODO(), "TEST_NODE-000004001", metav1.GetOptions{})
	assert.True(apierrors.IsNotFound(err), "expected to not find the pci address for 000004001")
	t.Log(gpuDevice.Status)
}

func Test_identifyPCIBridgeAddresses(t *testing.T) {
	assert := require.New(t)
	pci, err := ghw.PCI(ghw.WithSnapshot(ghw.SnapshotOptions{
		Path: defaultPCIDeviceSnapshot,
	}))
	assert.NoError(err, "expected no error during snapshot loading")

	devs := IdentifyPCIBridgeDevices(pci)
	assert.Len(devs, 26, "expected to find 26 devices from the snapshot")
}

func Test_reconcilePCIDevicesUpdatesStaleOriginalDriver(t *testing.T) {
	assert := require.New(t)
	// the PCIDevice was created when a DPU sat at this address, the snapshot has an NVIDIA GPU bound to nvidia
	stale := &v1beta1.PCIDevice{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "TEST_NODE-000008000",
			Labels:      map[string]string{"nodename": "TEST_NODE"},
			Annotations: map[string]string{v1beta1.PciDeviceDriver: "mlx5_core"},
		},
		Status: v1beta1.PCIDeviceStatus{
			Address:  "0000:08:00.0",
			VendorID: "15b3",
			DeviceID: "a2d6",
			NodeName: "TEST_NODE",
		},
	}
	client := fake.NewSimpleClientset(stale)

	pci, err := ghw.PCI(ghw.WithSnapshot(ghw.SnapshotOptions{
		Path: defaultPCIDeviceSnapshot,
	}))
	assert.NoError(err, "expected no error during snapshot loading")

	h := Handler{
		client:                  fakeclients.PCIDevicesClient(client.DevicesV1beta1().PCIDevices),
		sriovNetworkDeviceCache: fakeclients.SriovDevicesCache(client.DevicesV1beta1().SRIOVNetworkDevices),
		pci:                     pci,
		skipAddresses:           []string{"0000:04:00.1"},
	}

	assert.NoError(h.ReconcilePCIDevices("TEST_NODE"))
	gpuDevice, err := client.DevicesV1beta1().PCIDevices().Get(context.TODO(), "TEST_NODE-000008000", metav1.GetOptions{})
	assert.NoError(err)
	assert.Equal("nvidia", gpuDevice.Annotations[v1beta1.PciDeviceDriver])
	assert.Equal("10de", gpuDevice.Status.VendorID)
}

func Test_originalDriver(t *testing.T) {
	gpu := func(driver string) *pci.Device {
		return &pci.Device{
			Address: "0000:5e:00.0",
			Vendor:  &pcidb.Vendor{ID: "10de"},
			Product: &pcidb.Product{ID: "25b6"},
			Driver:  driver,
		}
	}
	pd := func(recorded, vendorID string) *v1beta1.PCIDevice {
		return &v1beta1.PCIDevice{
			ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{v1beta1.PciDeviceDriver: recorded}},
			Status:     v1beta1.PCIDeviceStatus{VendorID: vendorID, DeviceID: "25b6"},
		}
	}
	tests := []struct {
		name        string
		pd          *v1beta1.PCIDevice
		dev         *pci.Device
		wantDriver  string
		wantChanged bool
	}{
		{"unchanged", pd("nvidia", "10de"), gpu("nvidia"), "nvidia", false},
		{"bound to vfio-pci keeps the original driver", pd("nvidia", "10de"), gpu("vfio-pci"), "nvidia", false},
		{"unbound keeps the original driver", pd("nvidia", "10de"), gpu(""), "nvidia", false},
		{"bound to another host driver", pd("mlx5_core", "10de"), gpu("nvidia"), "nvidia", true},
		{"driver loaded after the PCIDevice was created", pd("", "10de"), gpu("nvidia"), "nvidia", true},
		{"different device at the address, unbound", pd("mlx5_core", "15b3"), gpu(""), "", true},
		{"different device at the address, bound to vfio-pci", pd("mlx5_core", "15b3"), gpu("vfio-pci"), "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			driver, changed := originalDriver(tt.pd, tt.dev)
			require.Equal(t, tt.wantDriver, driver)
			require.Equal(t, tt.wantChanged, changed)
		})
	}
}
