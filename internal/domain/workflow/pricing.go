// pricing.go is pumbaa's own reading of what a VM cost, next to Cromwell's.
//
// Cromwell prices an attempt from the cloud's price list, but only its cores
// and memory, and only for the machine families it knows: an accelerator is
// left out without a word, and an unknown family (G2, E2, ...) is reported as
// a rate of -1. The list price fills exactly those two holes and otherwise
// takes Cromwell's rate as it is, so the two totals differ only where
// Cromwell's is incomplete.
package workflow

import (
	"maps"
	"sort"
	"strings"
	"time"
)

// MachineSpec identifies a machine type to price.
type MachineSpec struct {
	Type   string // e.g. "g2-standard-8"
	Region string
	Spot   bool

	// Where the type can be looked up. Not part of its identity: a type has
	// the same shape in every project and zone that offers it.
	Project string
	Zones   []string
}

// GPUSpec identifies an accelerator to price.
type GPUSpec struct {
	Type   string // e.g. "nvidia-l4"
	Region string
	Spot   bool
}

// machineKey is what makes two MachineSpecs the same price.
type machineKey struct {
	machineType string
	region      string
	spot        bool
}

func (s MachineSpec) key() machineKey {
	return machineKey{machineType: s.Type, region: s.Region, spot: s.Spot}
}

// PricingNeeds is what a workflow needs looked up before its list price can
// be told: nothing at all when Cromwell priced every attempt and none carried
// an accelerator.
type PricingNeeds struct {
	Machines []MachineSpec
	GPUs     []GPUSpec
}

// Empty reports whether there is nothing to look up.
func (n PricingNeeds) Empty() bool {
	return len(n.Machines) == 0 && len(n.GPUs) == 0
}

// Without returns the needs that are not in known, so that a refresh asks
// only for what an earlier answer did not cover.
func (n PricingNeeds) Without(known *PriceList) PricingNeeds {
	if known == nil {
		return n
	}
	var rest PricingNeeds
	for _, m := range n.Machines {
		if !known.answeredMachine(m) {
			rest.Machines = append(rest.Machines, m)
		}
	}
	for _, g := range n.GPUs {
		if !known.answeredGPU(g) {
			rest.GPUs = append(rest.GPUs, g)
		}
	}
	return rest
}

// MachineRate is the hourly list price of a machine type: its cores, its
// memory and the accelerators built into it.
type MachineRate struct {
	PerHour float64
	// GPUPerHour is the part of PerHour that is the built-in accelerators.
	GPUPerHour  float64
	BuiltInGPUs int
}

// PricingGap is something that could not be priced, and why.
type PricingGap struct {
	What string
	Why  string
}

// PriceList is the answer to a PricingNeeds: the rates that were found, the
// ones that were not, and how old the prices are. A nil list means list
// prices were never asked for.
type PriceList struct {
	// AsOf is when the prices were read from the provider. Zero when no
	// price was needed.
	AsOf time.Time

	machines map[machineKey]MachineRate
	gpus     map[GPUSpec]float64
	gaps     map[string]string // what → why, one per spec that failed
}

// NewPriceList returns an empty list, ready to be filled.
func NewPriceList() *PriceList {
	return &PriceList{
		machines: make(map[machineKey]MachineRate),
		gpus:     make(map[GPUSpec]float64),
		gaps:     make(map[string]string),
	}
}

// SetMachine records the hourly rate of a machine type.
func (p *PriceList) SetMachine(spec MachineSpec, rate MachineRate) {
	p.machines[spec.key()] = rate
	delete(p.gaps, machineLabel(spec))
}

// SetGPU records the hourly rate of one accelerator.
func (p *PriceList) SetGPU(spec GPUSpec, perHour float64) {
	p.gpus[spec] = perHour
	delete(p.gaps, gpuLabel(spec))
}

// MissMachine records that a machine type could not be priced.
func (p *PriceList) MissMachine(spec MachineSpec, why string) {
	p.gaps[machineLabel(spec)] = why
}

// MissGPU records that an accelerator could not be priced.
func (p *PriceList) MissGPU(spec GPUSpec, why string) {
	p.gaps[gpuLabel(spec)] = why
}

// Gaps lists what could not be priced, in a stable order.
func (p *PriceList) Gaps() []PricingGap {
	if p == nil {
		return nil
	}
	gaps := make([]PricingGap, 0, len(p.gaps))
	for what, why := range p.gaps {
		gaps = append(gaps, PricingGap{What: what, Why: why})
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i].What < gaps[j].What })
	return gaps
}

// WithoutGaps returns the list without what it could not price, so that the
// next lookup asks for it again: a failure (no credentials yet, a network
// error, a timeout) should not stick for as long as the list is kept. Nil
// stays nil.
func (p *PriceList) WithoutGaps() *PriceList {
	if p == nil || len(p.gaps) == 0 {
		return p
	}
	out := NewPriceList()
	out.AsOf = p.AsOf
	maps.Copy(out.machines, p.machines)
	maps.Copy(out.gpus, p.gpus)
	return out
}

// Merged returns a list with everything in p and in other; where both speak
// of the same spec, other wins. Either may be nil.
func (p *PriceList) Merged(other *PriceList) *PriceList {
	if p == nil {
		return other
	}
	if other == nil {
		return p
	}
	out := NewPriceList()
	for _, src := range []*PriceList{p, other} {
		maps.Copy(out.machines, src.machines)
		maps.Copy(out.gpus, src.gpus)
		maps.Copy(out.gaps, src.gaps)
	}
	// A gap survives only while no list has the rate.
	for k := range out.machines {
		delete(out.gaps, machineLabel(MachineSpec{Type: k.machineType, Region: k.region, Spot: k.spot}))
	}
	for k := range out.gpus {
		delete(out.gaps, gpuLabel(k))
	}
	// The oldest price in use is the honest date for the whole list.
	out.AsOf = p.AsOf
	if out.AsOf.IsZero() || (!other.AsOf.IsZero() && other.AsOf.Before(out.AsOf)) {
		out.AsOf = other.AsOf
	}
	return out
}

func (p *PriceList) answeredMachine(spec MachineSpec) bool {
	if _, ok := p.machines[spec.key()]; ok {
		return true
	}
	_, missed := p.gaps[machineLabel(spec)]
	return missed
}

func (p *PriceList) answeredGPU(spec GPUSpec) bool {
	if _, ok := p.gpus[spec]; ok {
		return true
	}
	_, missed := p.gaps[gpuLabel(spec)]
	return missed
}

func machineLabel(spec MachineSpec) string {
	return specLabel(spec.Type, spec.Region, spec.Spot)
}

func gpuLabel(spec GPUSpec) string {
	return specLabel(spec.Type, spec.Region, spec.Spot)
}

func specLabel(name, region string, spot bool) string {
	label := name
	if region != "" {
		label += " in " + region
	}
	if spot {
		label += " (spot)"
	}
	return label
}

// QuoteBasis says where an attempt's list price came from.
type QuoteBasis int

const (
	// QuoteCromwell is Cromwell's own rate: there was nothing to add.
	QuoteCromwell QuoteBasis = iota + 1
	// QuoteCromwellPlusGPU is Cromwell's rate plus the accelerators it
	// leaves out.
	QuoteCromwellPlusGPU
	// QuoteCatalog is the whole machine priced from the provider's list,
	// because Cromwell reported no rate for it.
	QuoteCatalog
)

// VMQuote is the hourly list price of the VM an attempt ran on.
type VMQuote struct {
	PerHour float64
	// GPUPerHour is the part of PerHour that is accelerators.
	GPUPerHour float64
	Basis      QuoteBasis
}

// AttemptPrice is what one attempt cost by each reading, over its billable VM
// time: Cromwell's own rate next to the list price. The two are never summed.
type AttemptPrice struct {
	// Hours is the billable VM time; zero for a cache hit.
	Hours float64
	// Cromwell is the dollars at Cromwell's rate; zero when it had none.
	Cromwell float64
	// NoCromwellRate says Cromwell tried to price the VM and could not.
	NoCromwellRate bool
	// Quote is the hourly list price, and List and GPU the dollars at it over
	// Hours. Quoted is false when the list has no price for this VM.
	Quote  VMQuote
	Quoted bool
	List   float64
	GPU    float64
}

// Attempt prices one attempt both ways, anchoring a running one at now, as the
// breakdown does for a whole run. p may be nil: then only Cromwell's side is
// filled.
func (p *PriceList) Attempt(call Call) AttemptPrice {
	cost := priceAttempt(call, p, time.Now())
	price := AttemptPrice{
		Hours:          cost.hours,
		Cromwell:       cost.actual,
		NoCromwellRate: call.VMCostPerHour < 0,
		List:           cost.list,
		GPU:            cost.gpu,
	}
	price.Quote, price.Quoted = p.Quote(call)
	return price
}

// Quote prices the VM an attempt ran on. It reports false when the attempt
// cannot be priced in dollars at all: no VM ran (a cache hit, a local
// backend), or Cromwell had no rate and the list has none either.
func (p *PriceList) Quote(call Call) (VMQuote, bool) {
	if p == nil || call.CacheHit {
		return VMQuote{}, false
	}

	gpu := call.gpuSpec()
	if call.VMCostPerHour > 0 {
		quote := VMQuote{PerHour: call.VMCostPerHour, Basis: QuoteCromwell}
		if call.GPUCount > 0 && gpu.Type != "" {
			if perGPU, ok := p.gpus[gpu]; ok {
				quote.GPUPerHour = perGPU * float64(call.GPUCount)
				quote.PerHour += quote.GPUPerHour
				quote.Basis = QuoteCromwellPlusGPU
			}
		}
		return quote, true
	}

	if !call.ranOnUnpricedVM() {
		return VMQuote{}, false
	}
	machine, ok := p.machines[call.machineSpec().key()]
	if !ok {
		return VMQuote{}, false
	}
	quote := VMQuote{PerHour: machine.PerHour, GPUPerHour: machine.GPUPerHour, Basis: QuoteCatalog}
	// Accelerators built into the type are in its rate already; the runtime
	// attributes name the same ones, not more.
	if machine.BuiltInGPUs == 0 && call.GPUCount > 0 && gpu.Type != "" {
		perGPU, ok := p.gpus[gpu]
		if !ok {
			// Half a price would read as the whole one.
			return VMQuote{}, false
		}
		quote.GPUPerHour = perGPU * float64(call.GPUCount)
		quote.PerHour += quote.GPUPerHour
	}
	return quote, true
}

// PricingNeeds collects what must be looked up to tell this workflow's list
// price, across the subworkflows that are loaded. Each spec appears once.
func (w *Workflow) PricingNeeds() PricingNeeds {
	var needs PricingNeeds
	seenMachines := make(map[machineKey]bool)
	seenGPUs := make(map[GPUSpec]bool)

	var walk func(calls map[string][]Call)
	walk = func(calls map[string][]Call) {
		for _, callList := range calls {
			for _, call := range callList {
				if call.SubWorkflowMetadata != nil {
					walk(call.SubWorkflowMetadata.Calls)
					continue
				}
				if call.CacheHit {
					continue
				}
				priced := call.VMCostPerHour > 0
				if !priced && !call.ranOnUnpricedVM() {
					continue
				}
				if !priced {
					if m := call.machineSpec(); !seenMachines[m.key()] {
						seenMachines[m.key()] = true
						needs.Machines = append(needs.Machines, m)
					}
				}
				if g := call.gpuSpec(); call.GPUCount > 0 && g.Type != "" && !seenGPUs[g] {
					seenGPUs[g] = true
					needs.GPUs = append(needs.GPUs, g)
				}
			}
		}
	}
	walk(w.Calls)

	sort.Slice(needs.Machines, func(i, j int) bool {
		return machineLabel(needs.Machines[i]) < machineLabel(needs.Machines[j])
	})
	sort.Slice(needs.GPUs, func(i, j int) bool {
		return gpuLabel(needs.GPUs[i]) < gpuLabel(needs.GPUs[j])
	})
	return needs
}

// ranOnUnpricedVM reports whether the attempt ran on a VM that Cromwell gave
// no rate for and whose machine type is known. Cromwell picks a custom type
// itself when the task names none, and does not record which: those stay
// unpriced rather than guessed.
func (c Call) ranOnUnpricedVM() bool {
	if c.VMCostPerHour > 0 || c.MachineType == "" {
		return false
	}
	return c.VMCostPerHour < 0 || !c.VMStartTime.IsZero()
}

func (c Call) machineSpec() MachineSpec {
	return MachineSpec{
		Type:    c.MachineType,
		Region:  c.Region(),
		Spot:    c.RanPreemptible,
		Project: c.cloudProject(),
		Zones:   c.zoneList(),
	}
}

func (c Call) gpuSpec() GPUSpec {
	return GPUSpec{Type: c.GPUType, Region: c.Region(), Spot: c.RanPreemptible}
}

// Region is the cloud region the attempt ran in: the one of its first zone,
// or the location in its job ID when the task names no zone. Empty when
// neither is there.
func (c Call) Region() string {
	if zones := c.zoneList(); len(zones) > 0 {
		// A zone is its region plus a letter: us-east1-b.
		if i := strings.LastIndex(zones[0], "-"); i > 0 {
			return zones[0][:i]
		}
	}
	return jobIDSegment(c.JobID, "locations")
}

func (c Call) zoneList() []string {
	return strings.FieldsFunc(c.Zones, func(r rune) bool { return r == ',' || r == ' ' })
}

// cloudProject is the project in the attempt's job ID
// (projects/<project>/locations/<region>/jobs/<job>).
func (c Call) cloudProject() string {
	return jobIDSegment(c.JobID, "projects")
}

// jobIDSegment returns the path element that follows name in a job ID.
func jobIDSegment(jobID, name string) string {
	parts := strings.Split(jobID, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == name {
			return parts[i+1]
		}
	}
	return ""
}
