package v1beta1

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/jaypipes/ghw/pkg/pci"
	"github.com/jaypipes/pcidb"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNewPCIDeviceForName(t *testing.T) {
	type args struct {
		dev      *pci.Device
		hostname string
	}
	tests := []struct {
		name string
		args args
		want PCIDevice
	}{
		{
			name: "Metadata is present",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "8086",
						Name: "Intel Corporation",
					},
					Product: &pcidb.Product{
						ID:   "1521",
						Name: "I350 Gigabit Network Connection",
					},
					Class: &pcidb.Class{
						ID:   "02",
						Name: "Network controller",
					},
					Subclass: &pcidb.Subclass{
						ID:   "00",
						Name: "Ethernet controller",
					},
					Driver: "fake",
				},
				hostname: "deepgreen",
			},
			want: PCIDevice{
				ObjectMeta: v1.ObjectMeta{
					Name: "deepgreen-001f6",
					Annotations: map[string]string{
						PciDeviceDriver: "fake",
					},
				},
				Status: PCIDeviceStatus{
					NodeName:          "deepgreen",
					VendorID:          "8086",
					DeviceID:          "1521",
					ClassID:           "0200",
					ResourceName:      "intel.com/I350_GIGABIT_NETWORK_CONNECTION",
					Description:       "Ethernet controller: Intel Corporation I350 Gigabit Network Connection",
					Address:           "00:1f.6",
					KernelDriverInUse: "fake",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NewPCIDeviceForHostname(tt.args.dev, tt.args.hostname)
			t.Log(got)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("\nNewPCIDeviceForHostname() = %v,\nwant %v", got, tt.want)
			}
		})
	}
}

func TestDescriptionForVendorDevice(t *testing.T) {
	type args struct {
		dev *pci.Device
	}
	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "NVIDIA A100",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "10de",
						Name: "NVIDIA Corporation",
					},
					Product: &pcidb.Product{
						ID:   "20b0",
						Name: "GA100 [A100 SXM4 40GB]",
					},
				},
			},
			want: "nvidia.com/GA100_A100_SXM4_40GB",
		},
		{
			name: "NVIDIA GeForce GTX 1060",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "10de",
						Name: "NVIDIA Corporation",
					},
					Product: &pcidb.Product{
						ID:   "1c02",
						Name: "GP106 [GeForce GTX 1060 3GB]",
					},
				},
			},
			want: "nvidia.com/GP106_GEFORCE_GTX_1060_3GB",
		},
		{
			name: "NVIDIA RTX A4500 Embedded GPU trailing space",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "10de",
						Name: "NVIDIA Corporation",
					},
					Product: &pcidb.Product{
						ID:   "24fa",
						Name: "GA104 [RTX A4500 Embedded GPU ]",
					},
				},
			},
			want: "nvidia.com/GA104_RTX_A4500_EMBEDDED_GPU",
		},
		{
			name: "product name sanitizes to empty string",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "1234",
						Name: "Test Vendor",
					},
					Product: &pcidb.Product{
						ID:   "5678",
						Name: "!!!",
					},
				},
			},
			want: "test.com/5678",
		},
		{
			name: "AMD Radeon X850",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "1002",
						Name: "Advanced Micro Devices, Inc. [AMD/ATI]",
					},
					Product: &pcidb.Product{
						ID:   "4b49",
						Name: "R481 [Radeon X850 XT AGP]",
					},
				},
			},
			want: "amd.com/R481_RADEON_X850_XT_AGP",
		},
		{
			name: "Intel I350 Gigabit Network Connection",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "8086",
						Name: "Intel Corporation",
					},
					Product: &pcidb.Product{
						ID:   "1521",
						Name: "I350 Gigabit Network Connection",
					},
				},
			},
			want: "intel.com/I350_GIGABIT_NETWORK_CONNECTION",
		},
		{
			name: "Mellanox MT2892",
			args: args{
				dev: &pci.Device{
					Address: "00:1f.6",
					Vendor: &pcidb.Vendor{
						ID:   "15b3",
						Name: "Mellanox Technologies",
					},
					Product: &pcidb.Product{
						ID:   "0212",
						Name: "MT2892 Family [ConnectX-6 Dx Flash Recovery]",
					},
				},
			},
			want: "mellanox.com/MT2892_FAMILY_CONNECTX6_DX_FLASH_RECOVERY",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resourceName(
				tt.args.dev,
			)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("\ndescription() = %v,\nwant %v", got, tt.want)
			}
		})
	}
}

func Test_trimResourceName(t *testing.T) {
	tests := []struct {
		name           string
		vendorCleaned  string
		productCleaned string
		ID             string
		want           string
	}{
		{
			name:           "long virtual function name",
			vendorCleaned:  "broadcom.com",
			productCleaned: "NETXTREME_II_BCM57810_10_GIGABIT_ETHERNET_VIRTUAL_FUNCTION",
			ID:             "16af",
			want:           "broadcom.com/NETXTREME_II_BCM57810_10_GIGABIT_ETHERNET_VF",
		},
		{

			name:           "shorter product name",
			vendorCleaned:  "broadcom.com",
			productCleaned: "NETXTREME_II_BCM57810_10_GIGABIT_ETHERNET",
			ID:             "16af",
			want:           "broadcom.com/NETXTREME_II_BCM57810_10_GIGABIT_ETHERNET",
		},
		{

			name:           "long product name",
			vendorCleaned:  "broadcom.com",
			productCleaned: "NETXTREME_II_BCM57810_10_GIGABIT_ETHERNET_REALLY_REALLY_LONG_NAME",
			ID:             "16af",
			want:           "broadcom.com/16af",
		},
	}

	assert := require.New(t)
	for _, tt := range tests {
		resourceName := trimResourceNameIfNeeded(tt.vendorCleaned, tt.productCleaned, tt.ID)
		assert.Equal(tt.want, resourceName, fmt.Sprintf("expected resourceName did not match specified for case: %s", tt.name))
	}
}

func TestPCIDeviceStatusUpdateIOMMUGroup(t *testing.T) {
	assert := require.New(t)
	dev := &pci.Device{
		Address:  "0000:01:00.0",
		Vendor:   &pcidb.Vendor{ID: "10de", Name: "NVIDIA Corporation"},
		Product:  &pcidb.Product{ID: "25b6", Name: "GA107GL [A2 / A16]"},
		Class:    &pcidb.Class{ID: "03", Name: "Display controller"},
		Subclass: &pcidb.Subclass{ID: "02", Name: "3D controller"},
	}

	status := PCIDeviceStatus{}
	status.Update(dev, "node1", map[string]int{"0000:01:00.0": 45}, "")
	assert.Equal("45", status.IOMMUGroup)

	// after a reboot the device has no group until a driver probes it: the old number must not stay
	status.Update(dev, "node1", map[string]int{"0001:01:00.3": 45}, "")
	assert.Equal("", status.IOMMUGroup)
}
