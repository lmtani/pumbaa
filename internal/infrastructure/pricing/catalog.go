package pricing

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The price list has no field that says "this is the core of a G2": a SKU is
// told apart by its description alone. catalog.go is the reading of those
// descriptions into (resource, product, region, spot) keys, and of machine
// and accelerator type names into the same products, so the two can meet.

const (
	resourceCPU = "cpu"
	resourceRAM = "ram"
	resourceGPU = "gpu"
)

// rate is the hourly list price of one unit of a resource: a core, a GiB of
// memory, an accelerator.
type rate struct {
	Resource   string
	Product    string // "g2", "n2d custom", "l4"
	Region     string
	Spot       bool
	USDPerHour float64
	SKU        string // the description it was read from
}

// machineShape is what a machine type is made of.
type machineShape struct {
	Name     string
	CPUs     int
	MemoryMB int
	GPUType  string // the accelerator built into the type, if any
	GPUCount int
}

// sku is the part of a price-list entry that is read.
type sku struct {
	Description string `json:"description"`
	Category    struct {
		ResourceFamily string `json:"resourceFamily"`
		ResourceGroup  string `json:"resourceGroup"`
		UsageType      string `json:"usageType"`
	} `json:"category"`
	ServiceRegions []string `json:"serviceRegions"`
	PricingInfo    []struct {
		PricingExpression struct {
			UsageUnit   string `json:"usageUnit"`
			TieredRates []struct {
				UnitPrice struct {
					Units string `json:"units"`
					Nanos int64  `json:"nanos"`
				} `json:"unitPrice"`
			} `json:"tieredRates"`
		} `json:"pricingExpression"`
	} `json:"pricingInfo"`
}

var (
	// "Spot Preemptible G2 Instance Core running in Americas",
	// "Compute optimized Ram running in Iowa".
	vmSKU = regexp.MustCompile(`^(?:Spot Preemptible )?(.+?) (?:Instance )?(Core|Ram) running in .+$`)
	// "Nvidia L4 GPU running in Americas",
	// "Nvidia Tesla T4 GPU attached to Spot Preemptible VMs running in Iowa".
	gpuSKU = regexp.MustCompile(`^(.+?) GPU (?:running|attached to Spot Preemptible VMs running) in .+$`)
	// "custom-8-24576", "n2-custom-4-16384".
	customType = regexp.MustCompile(`^(?:([a-z0-9]+)-)?custom-(\d+)-(\d+)$`)
)

// otherOffers mark the SKUs that are a different way of buying the same
// resource — a dedicated host, a reservation, a commitment — or a surcharge
// on top of it.
var otherOffers = []string{"Sole Tenancy", "Premium", "DWS", "Reserved", "Commit", "Extended", "Upgrade"}

// productAliases are the families the price list names in words.
var productAliases = map[string]string{
	"custom":            "n1 custom",
	"n1 predefined":     "n1",
	"compute optimized": "c2",
	"memory-optimized":  "m1",
}

// rateCollector turns price-list entries into rates. Two entries that read
// as the same key at different prices cannot be told apart from their
// descriptions (M1 and M2 are both "Memory-optimized"): neither is kept,
// because a rate that may be the other machine's is worse than none.
type rateCollector struct {
	rates     map[rateKey]rate
	ambiguous map[rateKey]bool
}

type rateKey struct {
	resource, product, region string
	spot                      bool
}

func newRateCollector() *rateCollector {
	return &rateCollector{rates: make(map[rateKey]rate), ambiguous: make(map[rateKey]bool)}
}

// add reads one price-list entry, ignoring what is not the on-demand or spot
// price of a core, of memory or of an accelerator.
func (c *rateCollector) add(s sku) {
	if s.Category.ResourceFamily != "Compute" {
		return
	}
	var spot bool
	switch s.Category.UsageType {
	case "OnDemand":
	case "Preemptible":
		spot = true
	default:
		return
	}

	var resource, product string
	switch s.Category.ResourceGroup {
	case "CPU", "RAM", "N1Standard":
		m := vmSKU.FindStringSubmatch(s.Description)
		if m == nil || isOtherOffer(m[1]) {
			return
		}
		product = vmProduct(m[1])
		resource = resourceCPU
		if m[2] == "Ram" {
			resource = resourceRAM
		}
	case "GPU":
		m := gpuSKU.FindStringSubmatch(s.Description)
		if m == nil || isOtherOffer(m[1]) {
			return
		}
		product = gpuProduct(strings.Fields(m[1]))
		resource = resourceGPU
	default:
		return
	}
	if product == "" {
		return
	}

	usd, ok := unitPrice(s, resource)
	if !ok {
		return
	}
	for _, region := range s.ServiceRegions {
		key := rateKey{resource: resource, product: product, region: region, spot: spot}
		if c.ambiguous[key] {
			continue
		}
		if kept, seen := c.rates[key]; seen && kept.USDPerHour != usd {
			delete(c.rates, key)
			c.ambiguous[key] = true
			continue
		}
		c.rates[key] = rate{
			Resource: resource, Product: product, Region: region, Spot: spot,
			USDPerHour: usd, SKU: s.Description,
		}
	}
}

// list returns the collected rates in a stable order.
func (c *rateCollector) list() []rate {
	out := make([]rate, 0, len(c.rates))
	for _, r := range c.rates {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Resource != b.Resource {
			return a.Resource < b.Resource
		}
		if a.Product != b.Product {
			return a.Product < b.Product
		}
		if a.Region != b.Region {
			return a.Region < b.Region
		}
		return !a.Spot && b.Spot
	})
	return out
}

func isOtherOffer(label string) bool {
	for _, word := range otherOffers {
		if strings.Contains(label, word) {
			return true
		}
	}
	return false
}

// vmProduct reads the family out of a core or memory SKU's label: "G2",
// "N2D AMD", "E2 Custom", "M3 Memory-optimized". Empty when the label says
// more than a family and "custom".
func vmProduct(label string) string {
	label = strings.ToLower(label)
	if alias, ok := productAliases[label]; ok {
		return alias
	}
	words := strings.Fields(label)
	if len(words) == 0 {
		return ""
	}
	product := words[0]
	for _, word := range words[1:] {
		switch word {
		case "amd", "arm", "memory-optimized":
			// The maker of the CPU, or what the family is for: already
			// said by the family's name.
		case "custom":
			product += " custom"
		default:
			return ""
		}
	}
	return product
}

// gpuProduct reduces an accelerator's name to the words that tell it apart,
// in a fixed order: the price list says "Nvidia H100 80GB Mega" where the
// accelerator type is nvidia-h100-mega-80gb.
func gpuProduct(words []string) string {
	var kept []string
	for _, word := range words {
		word = strings.ToLower(word)
		if word == "nvidia" || word == "tesla" || word == "" {
			continue
		}
		kept = append(kept, word)
	}
	sort.Strings(kept)
	return strings.Join(kept, " ")
}

// gibPerGB converts a price per decimal gigabyte into one per GiB.
const gibPerGB = 1.073741824

// unitPrice is the SKU's price per hour of one core, GiB or accelerator.
// A SKU priced at nothing is one the region does not sell.
func unitPrice(s sku, resource string) (float64, bool) {
	if len(s.PricingInfo) == 0 {
		return 0, false
	}
	expr := s.PricingInfo[0].PricingExpression
	if len(expr.TieredRates) == 0 {
		return 0, false
	}
	price := expr.TieredRates[len(expr.TieredRates)-1].UnitPrice
	units, err := strconv.ParseFloat(price.Units, 64)
	if err != nil && price.Units != "" {
		return 0, false
	}
	usd := units + float64(price.Nanos)/1e9

	switch {
	case resource == resourceRAM && expr.UsageUnit == "GiBy.h":
	case resource == resourceRAM && expr.UsageUnit == "GBy.h":
		usd *= gibPerGB
	case resource != resourceRAM && expr.UsageUnit == "h":
	default:
		return 0, false
	}
	return usd, usd > 0
}

// machineProduct is the price-list product of a machine type: its family,
// with "custom" when the type is one.
func machineProduct(machineType string) string {
	name := strings.ToLower(machineType)
	if m := customType.FindStringSubmatch(name); m != nil {
		if m[1] == "" {
			return "n1 custom"
		}
		return m[1] + " custom"
	}
	family, _, _ := strings.Cut(name, "-")
	if family == "m2" {
		// Listed under the same words as M1.
		return "m1"
	}
	return family
}

// customShape reads the shape a custom machine type carries in its name.
func customShape(machineType string) (machineShape, bool) {
	m := customType.FindStringSubmatch(strings.ToLower(machineType))
	if m == nil {
		return machineShape{}, false
	}
	cpus, errCPU := strconv.Atoi(m[2])
	memory, errMem := strconv.Atoi(m[3])
	if errCPU != nil || errMem != nil || cpus <= 0 || memory <= 0 {
		return machineShape{}, false
	}
	return machineShape{Name: machineType, CPUs: cpus, MemoryMB: memory}, true
}
