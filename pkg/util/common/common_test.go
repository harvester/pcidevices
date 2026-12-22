package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func Test_GeneratevGPUDeviceName(t *testing.T) {
	assert := require.New(t)

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "standard GPU name with spaces and dash",
			input:    "NVIDIA A2-8Q",
			expected: "nvidia.com/NVIDIA_A2-8Q",
		},
		{
			name:     "GPU name with slashes and dots",
			input:    "NVIDIA A100-SXM4-40GB/1.0",
			expected: "nvidia.com/NVIDIA_A100-SXM4-40GB_1_0",
		},
		{
			name:     "GPU name with plus sign (+me media engine profile)",
			input:    "MIG 1g.23gb+me",
			expected: "nvidia.com/MIG_1g_23gbme",
		},
		{
			name:     "GPU name with special invalid characters",
			input:    "GPU@Test#1$!%*",
			expected: "nvidia.com/GPUTest1",
		},
		{
			name:     "GPU name with leading and trailing whitespace",
			input:    "   NVIDIA L40S-48Q   ",
			expected: "nvidia.com/NVIDIA_L40S-48Q",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := GeneratevGPUDeviceName(tt.input)
			assert.Equal(tt.expected, result)
		})
	}
}
