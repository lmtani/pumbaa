package pricing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// fixtureRates reads the fixture — real price-list entries of two regions —
// the way a sync does.
func fixtureRates(t *testing.T) map[rateKey]rate {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "skus.json"))
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var fixture struct {
		SKUs []sku `json:"skus"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	collector := newRateCollector()
	for _, s := range fixture.SKUs {
		collector.add(s)
	}
	rates := make(map[rateKey]rate)
	for _, r := range collector.list() {
		rates[rateKey{resource: r.Resource, product: r.Product, region: r.Region, spot: r.Spot}] = r
	}
	return rates
}

// Each rate must come from the plain on-demand or spot SKU of its product,
// not from the dedicated-host, reservation, commitment or custom one that
// sits next to it in the price list under almost the same words.
func TestRatesAreReadFromTheRightSKU(t *testing.T) {
	rates := fixtureRates(t)
	tests := []struct {
		key rateKey
		sku string
		usd float64
	}{
		{rateKey{resourceCPU, "g2", "us-east1", false}, "G2 Instance Core running in Americas", 0.024988212},
		{rateKey{resourceRAM, "g2", "us-east1", false}, "G2 Instance Ram running in Americas", 0.002927448},
		{rateKey{resourceCPU, "g2", "us-east1", true}, "Spot Preemptible G2 Instance Core running in Americas", 0.01495},
		{rateKey{resourceCPU, "g2 custom", "us-east1", false}, "G2 Custom Instance Core running in Americas", 0.02623762},
		{rateKey{resourceGPU, "l4", "us-east1", false}, "Nvidia L4 GPU running in Americas", 0.560040239},
		{rateKey{resourceGPU, "l4", "us-east1", true}, "Nvidia L4 GPU attached to Spot Preemptible VMs running in Americas", 0.3352},
		{rateKey{resourceGPU, "t4", "us-east4", false}, "Nvidia Tesla T4 GPU running in Virginia", 0.37},
		{rateKey{resourceCPU, "n1", "us-east1", false}, "N1 Predefined Instance Core running in Americas", 0.031611},
		{rateKey{resourceRAM, "n1 custom", "us-east1", false}, "Custom Instance Ram running in Americas", 0.004446},
		{rateKey{resourceCPU, "n2d", "us-east1", false}, "N2D AMD Instance Core running in Americas", 0},
		{rateKey{resourceCPU, "c2", "us-east1", false}, "Compute optimized Core running in Americas", 0},
	}
	for _, tt := range tests {
		got, ok := rates[tt.key]
		if !ok {
			t.Errorf("%+v: no rate", tt.key)
			continue
		}
		if got.SKU != tt.sku {
			t.Errorf("%+v read from %q, want %q", tt.key, got.SKU, tt.sku)
		}
		if tt.usd != 0 && !near(got.USDPerHour, tt.usd) {
			t.Errorf("%+v = %v, want %v", tt.key, got.USDPerHour, tt.usd)
		}
	}
}

// M1 and M2 are both listed as "Memory-optimized", at different prices:
// where the price list has both, neither can be trusted.
func TestAnAmbiguousProductHasNoRate(t *testing.T) {
	rates := fixtureRates(t)
	if r, ok := rates[rateKey{resourceCPU, "m1", "us-east4", false}]; ok {
		t.Errorf("m1 cores in us-east4 = %+v, want no rate: two SKUs read the same", r)
	}
}

func TestMachineAndAcceleratorNamesMeetThePriceList(t *testing.T) {
	machines := map[string]string{
		"g2-standard-8":     "g2",
		"n1-standard-4":     "n1",
		"custom-8-24576":    "n1 custom",
		"n2-custom-4-16384": "n2 custom",
		"n2d-highmem-8":     "n2d",
		"c2-standard-16":    "c2",
		"m2-ultramem-208":   "m1",
		"E2-Standard-2":     "e2",
	}
	for name, want := range machines {
		if got := machineProduct(name); got != want {
			t.Errorf("machineProduct(%q) = %q, want %q", name, got, want)
		}
	}

	// The accelerator type and the price list put the same words in a
	// different order.
	accelerators := map[string][]string{
		"nvidia-l4":             {"Nvidia", "L4"},
		"nvidia-tesla-t4":       {"Nvidia", "Tesla", "T4"},
		"nvidia-a100-80gb":      {"Nvidia", "Tesla", "A100", "80GB"},
		"nvidia-h100-mega-80gb": {"Nvidia", "H100", "80GB", "Mega"},
	}
	for name, listed := range accelerators {
		fromType := gpuProduct(splitDash(name))
		if fromList := gpuProduct(listed); fromType != fromList {
			t.Errorf("%s reads as %q, its SKU as %q", name, fromType, fromList)
		}
	}
}

func splitDash(s string) []string {
	var parts []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '-' {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return parts
}

func TestCustomShape(t *testing.T) {
	shape, ok := customShape("n2-custom-4-16384")
	if !ok || shape.CPUs != 4 || shape.MemoryMB != 16384 {
		t.Errorf("customShape = %+v (%v), want 4 cores and 16384 MB", shape, ok)
	}
	for _, name := range []string{"g2-standard-8", "custom-0-1024", "custom-2-65536-ext", "custom"} {
		if shape, ok := customShape(name); ok {
			t.Errorf("customShape(%q) = %+v, want none", name, shape)
		}
	}
}
