package resumable

import (
	"math"
	"testing"

	api "github.com/cocell-ai/cell-box/api/v1alpha1"
	core "k8s.io/api/core/v1"
)

func TestResourceLimitsDetermineWarmFingerprint(t *testing.T) {
	hashes := map[string]string{}
	for _, tc := range []struct {
		name   string
		cpu    float64
		memory int64
		limits int
	}{
		{"omitted", 0, 0, 0},
		{"CPU only", 0.5, 0, 1},
		{"memory only", 0, 256, 1},
		{"both", 0.5, 256, 2},
		{"caller chosen values", 2048, 2097152, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, spec, _ := fixture(t)
			spec.CPU, spec.MemoryMiB = tc.cpu, tc.memory
			cold, err := buildWanted(spec)
			if err != nil {
				t.Fatal(err)
			}
			hash := api.WarmSpecFingerprint(cold)
			if previous, exists := hashes[hash]; exists {
				t.Fatalf("%s shares a warm pool with %s despite different resource limits", tc.name, previous)
			}
			hashes[hash] = tc.name
			resources := cold.Spec.Container.Resources
			if len(resources.Limits) != tc.limits || resources.Limits.Cpu().MilliValue() != int64(tc.cpu*1000) || resources.Limits.Memory().Value() != tc.memory*1024*1024 {
				t.Fatalf("Pod limits differ from caller values: %#v", resources.Limits)
			}
			for _, name := range []core.ResourceName{core.ResourceCPU, core.ResourceMemory} {
				request, exists := resources.Requests[name]
				if !exists || !request.IsZero() {
					t.Fatalf("Pod has nonzero or defaulted %s request", name)
				}
			}
		})
	}
}

func TestResourceLimitsRejectInvalidValuesAndUnitOverflow(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cpu    float64
		memory int64
	}{
		{"negative CPU", -1, 0},
		{"NaN CPU", math.NaN(), 0},
		{"infinite CPU", math.Inf(1), 0},
		{"negative memory", 0, -1},
		{"CPU unit overflow", math.MaxFloat64, 0},
		{"memory unit overflow", 0, math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, spec, _ := fixture(t)
			spec.CPU, spec.MemoryMiB = tc.cpu, tc.memory
			if _, err := buildWanted(spec); err == nil {
				t.Fatal("invalid resource limit was accepted")
			}
		})
	}
}
