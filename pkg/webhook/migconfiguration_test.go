package webhook

import (
	"github.com/stretchr/testify/require"

	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devicesv1beta1 "github.com/harvester/pcidevices/pkg/apis/devices.harvesterhci.io/v1beta1"
	"github.com/harvester/pcidevices/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/pcidevices/pkg/util/fakeclients"
)

var (
	migConfig1 = &devicesv1beta1.MigConfiguration{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1-000004000",
		},
		Spec: devicesv1beta1.MigConfigurationSpec{
			Enabled:    false,
			NodeName:   "node1",
			GPUAddress: "0000:04:00.0",
			ProfileSpec: []devicesv1beta1.MigProfileRequest{
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb",
						ID:   19,
					},
					Requested: 0,
				},
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb+me",
						ID:   20,
					},
					Requested: 0,
				},
			},
		},
		Status: devicesv1beta1.MigConfigurationStatus{
			ProfileStatus: []devicesv1beta1.MigProfileStatus{
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb",
						ID:   19,
					},
					Available: 7,
					Total:     7,
				},
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb+me",
						ID:   20,
					},
					Available: 2,
					Total:     2,
				},
			},
		},
	}

	migConfig2 = &devicesv1beta1.MigConfiguration{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1-000005000",
		},
		Spec: devicesv1beta1.MigConfigurationSpec{
			Enabled:    true,
			NodeName:   "node1",
			GPUAddress: "0000:05:00.0",
			ProfileSpec: []devicesv1beta1.MigProfileRequest{
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb",
						ID:   19,
					},
					Requested: 0,
				},
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb+me",
						ID:   20,
					},
					Requested: 0,
				},
			},
		},
		Status: devicesv1beta1.MigConfigurationStatus{
			ProfileStatus: []devicesv1beta1.MigProfileStatus{
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb",
						ID:   19,
					},
					Available: 7,
					Total:     7,
				},
				{
					MigProfiles: devicesv1beta1.MigProfiles{
						Name: "MIG 1g.5gb+me",
						ID:   20,
					},
					Available: 1,
					Total:     1,
				},
			},
		},
	}

	vGPUList = &devicesv1beta1.VGPUDeviceList{
		Items: []devicesv1beta1.VGPUDevice{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node1-vgpu1",
					Labels: map[string]string{
						devicesv1beta1.ParentSRIOVGPUDeviceLabel: migConfig1.Name,
					},
				},
				Spec: devicesv1beta1.VGPUDeviceSpec{
					Enabled: true,
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node1-vgpu2",
					Labels: map[string]string{
						devicesv1beta1.ParentSRIOVGPUDeviceLabel: migConfig1.Name,
					},
				},
				Spec: devicesv1beta1.VGPUDeviceSpec{
					Enabled: false,
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node1-vgpu3",
					Labels: map[string]string{
						devicesv1beta1.ParentSRIOVGPUDeviceLabel: migConfig2.Name,
					},
				},
				Spec: devicesv1beta1.VGPUDeviceSpec{
					Enabled: false,
				},
			},
		},
	}

	fakeClient   = fake.NewSimpleClientset(vGPUList)
	migValidator = NewMIGConfigurationValidator(fakeclients.VGPUDeviceCache(fakeClient.DevicesV1beta1().VGPUDevices))
)

func Test_ValidateMaxMIGProfiles(t *testing.T) {
	migConfig1Copy := migConfig1.DeepCopy()
	migConfig1Copy.Spec.ProfileSpec[0].Requested = 6
	migConfig1Copy.Spec.ProfileSpec[1].Requested = 1
	migConfig1Copy.Spec.Enabled = true
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig1, migConfig1Copy)
	assert.NoError(err, "expected no error during migconfiguration validation")
}

// Test_ExceedMaxMIGProfiles checks if total number of MIG instances requested exceeds 7
// but each individual instance type is within the limit of available count for that
// particular instance
func Test_ExceedMaxMIGProfiles(t *testing.T) {
	migConfig1Copy := migConfig1.DeepCopy()
	migConfig1Copy.Spec.ProfileSpec[0].Requested = 6
	migConfig1Copy.Spec.ProfileSpec[1].Requested = 2
	migConfig1Copy.Spec.Enabled = true
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig1, migConfig1Copy)
	assert.Error(err, "expected error as max mig profiles have been exceeded")
}

// Test_ExceedIndividualMigProfiles checks if request exceeds individual available
// count for the particular MIG instance type
func Test_ExceedIndividualMigProfiles(t *testing.T) {
	migConfig1Copy := migConfig1.DeepCopy()
	migConfig1Copy.Spec.ProfileSpec[1].Requested = 3
	migConfig1Copy.Spec.Enabled = true
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig1, migConfig1Copy)
	assert.Error(err, "expected error as max instances of a particular MIG profile have been exceeded")
}

// Test_ExceedIndividualMigProfilesWithDisabledGPU checks a condition where max mig instance profiles for a particular instance have been exceeded
// but no error is reported as MIGConfiguration is not enabled so
// no actual work is expected from executor
func Test_ExceedIndividualMigProfilesWithDisabledGPU(t *testing.T) {
	migConfig1Copy := migConfig1.DeepCopy()
	migConfig1Copy.Spec.ProfileSpec[0].Requested = 8
	migConfig1Copy.Spec.Enabled = false
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig1, migConfig1Copy)
	assert.Error(err, "expected error as max instances of a particular MIG profile have been exceeded")
}

// Test_DisableMigConfigurationWithInUseVGPU checks if MIGConfiguration managed instance may be in use with a vGPU
// and blocks the attempt to disable MIG Configuration
func Test_DisableMigConfigurationWithInUseVGPU(t *testing.T) {
	migConfig1Copy := migConfig1.DeepCopy()
	migConfig1Copy.Spec.Enabled = true
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig1Copy, migConfig1)
	assert.Error(err, "expected error while disable MIG configuration as there is a VGPUDevice using the MIG profile")
}

// Test_DisableMigConfigurationWithoutInUseVGPU checks if MIGConfiguration managed instance may be in use with a vGPU
// and allows the attempt to disable MIG Configuration since no associated vGPU is enabled
func Test_DisableMigConfigurationWithoutInUseVGPU(t *testing.T) {
	migConfig2Copy := migConfig2.DeepCopy()
	migConfig2Copy.Spec.Enabled = false
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig2, migConfig2Copy)
	assert.NoError(err, "expected no error while disabling MIGConfiguration")
}

// Test_DynamicMaxMIGProfilesOnModernGPU verifies that on modern multi-die architectures
// reporting higher instance totals, requested instances beyond 7 are permitted up to the hardware total.
func Test_DynamicMaxMIGProfilesOnModernGPU(t *testing.T) {
	modernConfig := migConfig1.DeepCopy()
	modernConfig.Status.ProfileStatus = []devicesv1beta1.MigProfileStatus{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 1g.23gb",
				ID:   30,
			},
			Available: 14,
			Total:     14,
		},
	}
	modernConfigCopy := modernConfig.DeepCopy()
	modernConfigCopy.Spec.ProfileSpec = []devicesv1beta1.MigProfileRequest{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 1g.23gb",
				ID:   30,
			},
			Requested: 10,
		},
	}
	modernConfigCopy.Spec.Enabled = true
	assert := require.New(t)
	err := migValidator.Update(nil, modernConfig, modernConfigCopy)
	assert.NoError(err, "expected no error when requesting 10 instances on modern GPU supporting 14")
}

// Test_ExceedCombinedComputeSlices checks if mixed profile requests exceed total GPU compute slices
// even when total instance count is <= 7 (e.g. two 3g profiles + one 2g profile = 8 slices > 7).
func Test_ExceedCombinedComputeSlices(t *testing.T) {
	mixedConfig := migConfig1.DeepCopy()
	mixedConfig.Status.ProfileStatus = []devicesv1beta1.MigProfileStatus{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 3g.20gb",
				ID:   9,
			},
			Available: 2,
			Total:     2,
		},
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 2g.10gb",
				ID:   14,
			},
			Available: 3,
			Total:     3,
		},
	}
	mixedConfig.Spec.ProfileSpec = []devicesv1beta1.MigProfileRequest{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 3g.20gb",
				ID:   9,
			},
			Requested: 2, // 2 * 3 = 6 slices
		},
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 2g.10gb",
				ID:   14,
			},
			Requested: 1, // 1 * 2 = 2 slices, total = 8 slices > 7
		},
	}
	mixedConfig.Spec.Enabled = true
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig1, mixedConfig)
	assert.ErrorContains(err, "Combined requested GPU compute slices (8) exceeds available GPU slices (7)")
}

// Test_DisableOverAllocatedMIGConfiguration verifies that if an existing configuration
// has over-allocated compute slices, disabling it is permitted for recovery.
func Test_DisableOverAllocatedMIGConfiguration(t *testing.T) {
	overAllocated := migConfig2.DeepCopy()
	overAllocated.Spec.Enabled = true
	overAllocated.Spec.ProfileSpec = []devicesv1beta1.MigProfileRequest{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 3g.20gb",
				ID:   9,
			},
			Requested: 2, // 6 slices
		},
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 2g.10gb",
				ID:   14,
			},
			Requested: 1, // 2 slices -> total 8 > 7
		},
	}

	disabling := overAllocated.DeepCopy()
	disabling.Spec.Enabled = false

	assert := require.New(t)
	err := migValidator.Update(nil, overAllocated, disabling)
	assert.NoError(err, "expected disabling to succeed even if existing configuration was over-allocated")
}

// Test_ExceedCombinedComputeSlices_MismatchedName verifies that slice accounting resolves
// requested profile IDs against Status.ProfileStatus canonical names rather than trusting
// potentially misleading or inaccurate names in the request.
func Test_ExceedCombinedComputeSlices_MismatchedName(t *testing.T) {
	mixedConfig := migConfig1.DeepCopy()
	mixedConfig.Status.ProfileStatus = []devicesv1beta1.MigProfileStatus{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 3g.20gb",
				ID:   9,
			},
			Available: 2,
			Total:     2,
		},
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 2g.10gb",
				ID:   14,
			},
			Available: 3,
			Total:     3,
		},
	}
	// The request supplies misleading names like "MIG 1g.5gb", but IDs 9 (3g) and 14 (2g)
	// require 2*3 + 1*2 = 8 compute slices, which exceeds the 7-slice GPU capacity.
	mixedConfig.Spec.ProfileSpec = []devicesv1beta1.MigProfileRequest{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 1g.5gb",
				ID:   9,
			},
			Requested: 2,
		},
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 1g.5gb",
				ID:   14,
			},
			Requested: 1,
		},
	}
	mixedConfig.Spec.Enabled = true
	assert := require.New(t)
	err := migValidator.Update(nil, migConfig1, mixedConfig)
	assert.ErrorContains(err, "Combined requested GPU compute slices (8) exceeds available GPU slices (7)")
}

// Test_MetadataOnlyUpdate_DoesNotRevalidateSlices verifies that metadata updates (labels, annotations)
// to an already-enabled configuration do not revalidate slice capacity.
func Test_MetadataOnlyUpdate_DoesNotRevalidateSlices(t *testing.T) {
	enabledConfig := migConfig2.DeepCopy()
	enabledConfig.Spec.Enabled = true
	enabledConfig.Spec.ProfileSpec = []devicesv1beta1.MigProfileRequest{
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 3g.20gb",
				ID:   9,
			},
			Requested: 2,
		},
		{
			MigProfiles: devicesv1beta1.MigProfiles{
				Name: "MIG 2g.10gb",
				ID:   14,
			},
			Requested: 1,
		},
	}
	enabledConfig.Status.ProfileStatus = []devicesv1beta1.MigProfileStatus{
		{
			MigProfiles: enabledConfig.Spec.ProfileSpec[0].MigProfiles,
			Available:   2,
			Total:       2,
		},
		{
			MigProfiles: enabledConfig.Spec.ProfileSpec[1].MigProfiles,
			Available:   3,
			Total:       3,
		},
	}

	updatedMetadataConfig := enabledConfig.DeepCopy()
	if updatedMetadataConfig.Labels == nil {
		updatedMetadataConfig.Labels = make(map[string]string)
	}
	updatedMetadataConfig.Labels["custom-label"] = "test-value"

	assert := require.New(t)
	err := migValidator.Update(nil, enabledConfig, updatedMetadataConfig)
	assert.NoError(err, "expected metadata-only update on enabled configuration to succeed without revalidation")
}

// Test_DisableAndModifyProfileSpec_Rejected verifies that attempting to modify ProfileSpec
// while disabling a synced configuration is rejected by the immutability guard.
func Test_DisableAndModifyProfileSpec_Rejected(t *testing.T) {
	syncedConfig := migConfig2.DeepCopy()
	syncedConfig.Spec.Enabled = true
	syncedConfig.Status.Status = devicesv1beta1.MIGConfigurationSynced

	disablingAndModifying := syncedConfig.DeepCopy()
	disablingAndModifying.Spec.Enabled = false
	disablingAndModifying.Spec.ProfileSpec[0].Requested = 2

	assert := require.New(t)
	err := migValidator.Update(nil, syncedConfig, disablingAndModifying)
	assert.ErrorContains(err, "cannot be modified unless configuration is disabled")
}
