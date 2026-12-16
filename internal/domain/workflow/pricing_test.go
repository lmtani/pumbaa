package workflow

import (
	"math"
	"testing"
	"time"
)

const jobInUSEast1 = "projects/my-project/locations/us-east1/jobs/job-1"

// g2Call is an attempt on a machine Cromwell cannot price: it reports -1.
func g2Call(hours float64) Call {
	s, e := hoursApart("2026-07-06T06:00:00Z", hours)
	return Call{
		Name: "WF.Variants", ShardIndex: -1, Attempt: 1, Status: StatusSucceeded,
		Start: s, End: e, VMStartTime: s, VMEndTime: e,
		VMCostPerHour: -1, MachineType: "g2-standard-8", GPUType: "nvidia-l4", GPUCount: 1,
		Zones: "us-east1-b,us-east1-c", JobID: jobInUSEast1,
		CPU: "8", Memory: "24 GB",
	}
}

// n1Call is an attempt Cromwell priced: cores and memory.
func n1Call(name string, hours, rate float64) Call {
	s, e := hoursApart("2026-07-06T06:00:00Z", hours)
	return Call{
		Name: name, ShardIndex: -1, Attempt: 1, Status: StatusSucceeded,
		Start: s, End: e, VMStartTime: s, VMEndTime: e,
		VMCostPerHour: rate, Zones: "us-east1-b", JobID: jobInUSEast1,
	}
}

func approx(got, want float64) bool { return math.Abs(got-want) < 1e-9 }

func TestQuoteTakesCromwellsRateWhenItIsComplete(t *testing.T) {
	quote, ok := NewPriceList().Quote(n1Call("WF.Align", 1, 0.25))
	if !ok || quote.Basis != QuoteCromwell || !approx(quote.PerHour, 0.25) || quote.GPUPerHour != 0 {
		t.Errorf("Quote = %+v (%v), want Cromwell's 0.25 as it is", quote, ok)
	}
}

// Cromwell's rate never includes the accelerator: the list price adds it.
func TestQuoteAddsTheGPUCromwellLeavesOut(t *testing.T) {
	call := n1Call("WF.Infer", 1, 0.25)
	call.GPUType, call.GPUCount = "nvidia-tesla-t4", 2

	list := NewPriceList()
	list.SetGPU(GPUSpec{Type: "nvidia-tesla-t4", Region: "us-east1"}, 0.35)
	quote, ok := list.Quote(call)
	if !ok || quote.Basis != QuoteCromwellPlusGPU || !approx(quote.PerHour, 0.95) || !approx(quote.GPUPerHour, 0.70) {
		t.Errorf("Quote = %+v (%v), want 0.25 + 2×0.35", quote, ok)
	}

	// With no price for the accelerator, Cromwell's figure stands rather
	// than the task dropping out of the dollars.
	quote, ok = NewPriceList().Quote(call)
	if !ok || quote.Basis != QuoteCromwell || !approx(quote.PerHour, 0.25) {
		t.Errorf("Quote without the GPU price = %+v (%v), want Cromwell's 0.25", quote, ok)
	}
}

func TestQuotePricesTheMachineCromwellCouldNot(t *testing.T) {
	call := g2Call(1)
	spec := MachineSpec{Type: "g2-standard-8", Region: "us-east1"}

	if _, ok := NewPriceList().Quote(call); ok {
		t.Error("Quote without the machine's price reported a price")
	}

	// The L4 is built into the type: its price is in the machine's rate, and
	// the gpuType/gpuCount attributes name that same one, not a second.
	list := NewPriceList()
	list.SetMachine(spec, MachineRate{PerHour: 0.85, GPUPerHour: 0.56, BuiltInGPUs: 1})
	list.SetGPU(GPUSpec{Type: "nvidia-l4", Region: "us-east1"}, 0.56)
	quote, ok := list.Quote(call)
	if !ok || quote.Basis != QuoteCatalog || !approx(quote.PerHour, 0.85) || !approx(quote.GPUPerHour, 0.56) {
		t.Errorf("Quote = %+v (%v), want the machine's 0.85 with its GPU counted once", quote, ok)
	}

	// A type with none built in gets the attached ones on top — and no
	// price at all when theirs is missing, since half would read as whole.
	bare := NewPriceList()
	bare.SetMachine(spec, MachineRate{PerHour: 0.29})
	if quote, ok := bare.Quote(call); ok {
		t.Errorf("Quote with the attached GPU unpriced = %+v, want none", quote)
	}
	bare.SetGPU(GPUSpec{Type: "nvidia-l4", Region: "us-east1"}, 0.56)
	if quote, ok := bare.Quote(call); !ok || !approx(quote.PerHour, 0.85) {
		t.Errorf("Quote = %+v (%v), want 0.29 + 0.56", quote, ok)
	}
}

// Spot and on-demand are different prices of the same machine.
func TestQuoteIsPerProvisioningModel(t *testing.T) {
	list := NewPriceList()
	list.SetMachine(MachineSpec{Type: "g2-standard-8", Region: "us-east1", Spot: true}, MachineRate{PerHour: 0.51, BuiltInGPUs: 1})

	onDemand := g2Call(1)
	if _, ok := list.Quote(onDemand); ok {
		t.Error("an on-demand attempt was priced at the spot rate")
	}
	spot := g2Call(1)
	spot.RanPreemptible = true
	if quote, ok := list.Quote(spot); !ok || !approx(quote.PerHour, 0.51) {
		t.Errorf("spot Quote = %+v (%v), want 0.51", quote, ok)
	}
}

func TestQuoteNeedsAVM(t *testing.T) {
	list := NewPriceList()
	list.SetMachine(MachineSpec{Type: "g2-standard-8", Region: "us-east1"}, MachineRate{PerHour: 0.85})

	hit := g2Call(1)
	hit.CacheHit, hit.VMCostPerHour, hit.VMStartTime = true, 0, time.Time{}
	if quote, ok := list.Quote(hit); ok {
		t.Errorf("a cache hit was priced: %+v", quote)
	}

	// A custom machine Cromwell sized itself is not recorded: not guessed.
	sized := g2Call(1)
	sized.MachineType = ""
	if quote, ok := list.Quote(sized); ok {
		t.Errorf("an attempt with no machine type was priced: %+v", quote)
	}

	var none *PriceList
	if _, ok := none.Quote(n1Call("WF.Align", 1, 0.25)); ok {
		t.Error("a nil list priced an attempt")
	}
}

func TestPricingNeedsAsksOnlyForWhatCromwellLeftOut(t *testing.T) {
	gpuTask := n1Call("WF.Infer", 1, 0.25)
	gpuTask.GPUType, gpuTask.GPUCount = "nvidia-tesla-t4", 1
	cacheHit := g2Call(1)
	cacheHit.CacheHit = true

	wf := &Workflow{Calls: map[string][]Call{
		"WF.Align": {n1Call("WF.Align", 1, 0.25)},
		"WF.Infer": {gpuTask, gpuTask}, // two shards, one need
		"WF.Sub": {{Name: "WF.Sub", SubWorkflowMetadata: &Workflow{Calls: map[string][]Call{
			"Sub.Variants": {g2Call(1)},
			"Sub.Cached":   {cacheHit},
		}}}},
	}}

	needs := wf.PricingNeeds()
	if len(needs.Machines) != 1 || needs.Machines[0].Type != "g2-standard-8" {
		t.Fatalf("machines = %+v, want the one Cromwell could not price", needs.Machines)
	}
	machine := needs.Machines[0]
	if machine.Region != "us-east1" || machine.Project != "my-project" || len(machine.Zones) != 2 || machine.Spot {
		t.Errorf("machine spec = %+v, want us-east1, my-project, both zones, on demand", machine)
	}
	if len(needs.GPUs) != 2 {
		t.Fatalf("GPUs = %+v, want the T4 attached to the N1 and the L4 named on the G2", needs.GPUs)
	}

	// A workflow Cromwell priced whole, with no accelerator, needs nothing.
	plain := &Workflow{Calls: map[string][]Call{"WF.Align": {n1Call("WF.Align", 1, 0.25)}}}
	if needs := plain.PricingNeeds(); !needs.Empty() {
		t.Errorf("needs = %+v, want none", needs)
	}
}

// What an earlier answer covered — priced or not — is not asked again.
func TestNeedsWithoutWhatIsAnswered(t *testing.T) {
	machine := MachineSpec{Type: "g2-standard-8", Region: "us-east1"}
	l4 := GPUSpec{Type: "nvidia-l4", Region: "us-east1"}
	t4 := GPUSpec{Type: "nvidia-tesla-t4", Region: "us-east1"}
	needs := PricingNeeds{Machines: []MachineSpec{machine}, GPUs: []GPUSpec{l4, t4}}

	if rest := needs.Without(nil); len(rest.Machines) != 1 || len(rest.GPUs) != 2 {
		t.Errorf("Without(nil) = %+v, want everything", rest)
	}

	known := NewPriceList()
	known.SetMachine(machine, MachineRate{PerHour: 0.85})
	known.MissGPU(l4, "no such accelerator")
	rest := needs.Without(known)
	if len(rest.Machines) != 0 || len(rest.GPUs) != 1 || rest.GPUs[0] != t4 {
		t.Errorf("Without = %+v, want only the T4", rest)
	}
}

func TestMergedKeepsRatesAndTheOldestDate(t *testing.T) {
	machine := MachineSpec{Type: "g2-standard-8", Region: "us-east1"}
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	first := NewPriceList()
	first.AsOf = old
	first.MissMachine(machine, "no credentials")
	first.MissGPU(GPUSpec{Type: "nvidia-rtx", Region: "us-east1"}, "not in the price list")

	second := NewPriceList()
	second.AsOf = old.Add(48 * time.Hour)
	second.SetMachine(machine, MachineRate{PerHour: 0.85, BuiltInGPUs: 1})

	merged := first.Merged(second)
	if _, ok := merged.Quote(g2Call(1)); !ok {
		t.Error("the merged list lost the machine's rate")
	}
	gaps := merged.Gaps()
	if len(gaps) != 1 || gaps[0].What != "nvidia-rtx in us-east1" {
		t.Errorf("gaps = %+v, want only the accelerator: the machine was priced since", gaps)
	}
	if !merged.AsOf.Equal(old) {
		t.Errorf("AsOf = %v, want the oldest reading %v", merged.AsOf, old)
	}

	var none *PriceList
	if none.Merged(second) != second || second.Merged(nil) != second {
		t.Error("merging with nil should return the other list")
	}
}

func TestRegionComesFromTheZoneThenTheJob(t *testing.T) {
	tests := []struct {
		zones, jobID, want string
	}{
		{"us-east1-b,us-east1-c", "projects/p/locations/us-central1/jobs/j", "us-east1"},
		{"europe-west4-a", "", "europe-west4"},
		{"", "projects/p/locations/us-central1/jobs/j", "us-central1"},
		{"", "local-1234", ""},
	}
	for _, tt := range tests {
		if got := (Call{Zones: tt.zones, JobID: tt.jobID}).Region(); got != tt.want {
			t.Errorf("Region(zones %q, job %q) = %q, want %q", tt.zones, tt.jobID, got, tt.want)
		}
	}
}

// The breakdown tells both readings of the same VMs: Cromwell's dollars and
// the list price, which is Cromwell's plus what it leaves out.
func TestCostBreakdownWithListPrices(t *testing.T) {
	gpuTask := n1Call("WF.Infer", 2, 0.25)
	gpuTask.GPUType, gpuTask.GPUCount = "nvidia-tesla-t4", 1
	local := Call{Name: "WF.Local", ShardIndex: -1, Attempt: 1, Status: StatusSucceeded, CPU: "2", Memory: "4 GB"}
	local.Start, local.End = hoursApart("2026-07-06T06:00:00Z", 1)

	wf := &Workflow{Calls: map[string][]Call{
		"WF.Align":    {n1Call("WF.Align", 4, 0.25)}, // $1.00 either way
		"WF.Infer":    {gpuTask},                     // $0.50 for Cromwell, + 2h × $0.35 of GPU
		"WF.Variants": {g2Call(2)},                   // nothing for Cromwell, 2h × $0.85
		"WF.Local":    {local},                       // no dollars from anyone
	}}

	list := NewPriceList()
	list.AsOf = time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	list.SetGPU(GPUSpec{Type: "nvidia-tesla-t4", Region: "us-east1"}, 0.35)
	list.SetMachine(MachineSpec{Type: "g2-standard-8", Region: "us-east1"}, MachineRate{PerHour: 0.85, GPUPerHour: 0.56, BuiltInGPUs: 1})
	list.MissGPU(GPUSpec{Type: "nvidia-l4", Region: "us-east1"}, "not asked for in this test")

	b := wf.CalculateCostBreakdownWith(list)

	if !approx(b.ActualTotal, 1.50) {
		t.Errorf("ActualTotal = %v, want 1.50: Cromwell's dollars are untouched", b.ActualTotal)
	}
	if !approx(b.ListTotal, 1.00+1.20+1.70) {
		t.Errorf("ListTotal = %v, want 3.90", b.ListTotal)
	}
	if !approx(b.GPUTotal, 0.70+1.12) {
		t.Errorf("GPUTotal = %v, want 1.82", b.GPUTotal)
	}
	if !b.ListPriceDiffers() {
		t.Error("ListPriceDiffers = false, want true")
	}
	if !b.PricesAsOf.Equal(list.AsOf) || len(b.PricingGaps) != 1 {
		t.Errorf("PricesAsOf %v, gaps %+v; want the list's date and its one gap", b.PricesAsOf, b.PricingGaps)
	}

	// Most expensive at list prices first; the unpriced task last.
	order := []string{"Variants", "Infer", "Align", "Local"}
	for i, name := range order {
		if b.Tasks[i].Name != name {
			t.Fatalf("task %d = %s, want %s (order %v)", i, b.Tasks[i].Name, name, order)
		}
	}
	variants, local2 := b.Tasks[0], b.Tasks[3]
	if variants.ActualCost != 0 || !approx(variants.ListCost, 1.70) || variants.EstimatedCost != 0 {
		t.Errorf("Variants = %+v, want only a list price: it is no longer a resource-hours guess", variants)
	}
	if !approx(variants.VMHours, 2) {
		t.Errorf("Variants VMHours = %v, want 2", variants.VMHours)
	}
	if !approx(variants.Percent, 1.70/3.90*100) {
		t.Errorf("Variants percent = %v, want its share of the list total", variants.Percent)
	}
	if local2.ListCost != 0 || local2.EstimatedCost == 0 {
		t.Errorf("Local = %+v, want a resource-hours estimate and no dollars", local2)
	}
}

// With nothing for the list price to add, both readings are the same number
// and there is one thing to show.
func TestCostBreakdownListPriceAgreesWhenCromwellIsComplete(t *testing.T) {
	wf := &Workflow{Calls: map[string][]Call{"WF.Align": {n1Call("WF.Align", 4, 0.25)}}}

	b := wf.CalculateCostBreakdownWith(NewPriceList())
	if !approx(b.ListTotal, b.ActualTotal) || b.ListPriceDiffers() {
		t.Errorf("ListTotal %v vs ActualTotal %v: want the same, and no difference to show", b.ListTotal, b.ActualTotal)
	}

	// Without a list at all the list-price side stays empty — which is not
	// a second opinion of zero dollars.
	plain := wf.CalculateCostBreakdown()
	if plain.ListTotal != 0 || plain.Tasks[0].ListCost != 0 {
		t.Errorf("no price list, yet ListTotal = %v", plain.ListTotal)
	}
	if plain.ListPriceDiffers() {
		t.Error("no price list, yet ListPriceDiffers = true")
	}
}

// A task with no dollars from Cromwell still shows how long its VM ran.
func TestCostBreakdownCountsHoursOfUnpricedVMs(t *testing.T) {
	wf := &Workflow{Calls: map[string][]Call{"WF.Variants": {g2Call(3)}}}

	b := wf.CalculateCostBreakdown()
	if got := b.Tasks[0].VMHours; !approx(got, 3) {
		t.Errorf("VMHours = %v, want 3", got)
	}
	if b.Tasks[0].EstimatedCost == 0 {
		t.Error("with no price list the task should fall back to resource-hours")
	}
}

// One attempt priced both ways, for the task's details: the VM Cromwell could
// not price gets its list price, the one it priced whole needs nothing added.
func TestAttemptPricesBothReadings(t *testing.T) {
	list := NewPriceList()
	g2 := g2Call(2)
	list.SetMachine(g2.machineSpec(), MachineRate{PerHour: 0.85, GPUPerHour: 0.56, BuiltInGPUs: 1})

	gpu := list.Attempt(g2)
	if !gpu.NoCromwellRate || gpu.Cromwell != 0 || !gpu.Quoted || gpu.Quote.Basis != QuoteCatalog {
		t.Errorf("G2 attempt = %+v, want no Cromwell rate and a catalog quote", gpu)
	}
	if !approx(gpu.Hours, 2) || !approx(gpu.List, 1.70) || !approx(gpu.GPU, 1.12) {
		t.Errorf("G2 attempt = %.2fh, $%.2f list, $%.2f GPU; want 2h, $1.70, $1.12", gpu.Hours, gpu.List, gpu.GPU)
	}

	plain := list.Attempt(n1Call("WF.Align", 2, 0.25))
	if plain.NoCromwellRate || !approx(plain.Cromwell, 0.50) || !plain.Quoted || plain.Quote.Basis != QuoteCromwell || !approx(plain.List, 0.50) {
		t.Errorf("N1 attempt = %+v, want Cromwell's $0.50 on both sides", plain)
	}

	// Without a price list only Cromwell's side is there.
	var none *PriceList
	if unpriced := none.Attempt(g2); unpriced.Quoted || unpriced.List != 0 || !unpriced.NoCromwellRate || !approx(unpriced.Hours, 2) {
		t.Errorf("without a list = %+v, want the hours and nothing quoted", unpriced)
	}
}

func TestWithoutGapsForgetsOnlyWhatFailed(t *testing.T) {
	list := NewPriceList()
	g2 := g2Call(1)
	list.SetMachine(g2.machineSpec(), MachineRate{PerHour: 0.85, BuiltInGPUs: 1})
	e2 := MachineSpec{Type: "e2-medium", Region: "us-east1"}
	list.MissMachine(e2, "no Google credentials")

	retry := list.WithoutGaps()
	if len(retry.Gaps()) != 0 || len(list.Gaps()) != 1 {
		t.Errorf("gaps: %v after, %v before; want them dropped from the copy only", retry.Gaps(), list.Gaps())
	}
	needs := PricingNeeds{Machines: []MachineSpec{g2.machineSpec(), e2}}.Without(retry)
	if len(needs.Machines) != 1 || needs.Machines[0].Type != "e2-medium" {
		t.Errorf("needs = %+v, want only what failed asked again", needs.Machines)
	}
	var none *PriceList
	if none.WithoutGaps() != nil {
		t.Error("a list never asked for stays nil")
	}
}

// The list-price total is a floor when something in it could not be priced:
// a gap of the list, or a VM Cromwell had no rate for and no type was named.
func TestListPriceIncomplete(t *testing.T) {
	g2 := g2Call(2)
	custom := g2Call(1)
	custom.Name, custom.MachineType, custom.GPUType, custom.GPUCount = "WF.Custom", "", "", 0
	list := NewPriceList()
	list.SetMachine(g2.machineSpec(), MachineRate{PerHour: 0.85, BuiltInGPUs: 1})

	complete := (&Workflow{Calls: map[string][]Call{"WF.Variants": {g2}}}).CalculateCostBreakdownWith(list)
	if complete.ListPriceIncomplete() {
		t.Errorf("everything was priced: %+v", complete)
	}
	partial := (&Workflow{Calls: map[string][]Call{"WF.Variants": {g2}, "WF.Custom": {custom}}}).CalculateCostBreakdownWith(list)
	if !partial.ListPriceIncomplete() || partial.UnpricedAttempts != 1 {
		t.Errorf("the custom machine was priced by no one: incomplete %v, unpriced %d", partial.ListPriceIncomplete(), partial.UnpricedAttempts)
	}
	list.MissGPU(GPUSpec{Type: "nvidia-l4", Region: "us-east1"}, "not in the list")
	if !(&Workflow{Calls: map[string][]Call{"WF.Variants": {g2}}}).CalculateCostBreakdownWith(list).ListPriceIncomplete() {
		t.Error("a gap of the list leaves something out")
	}
	if (&Workflow{Calls: map[string][]Call{"WF.Custom": {custom}}}).CalculateCostBreakdownWith(nil).ListPriceIncomplete() {
		t.Error("without a list there is no list-price total to call incomplete")
	}
}

// The list-price total splits by where each dollar came from, and the parts
// add up to it: Cromwell's rates taken as they are, the GPUs it leaves out,
// and the machines it could not price.
func TestListPartsAddUpToTheListTotal(t *testing.T) {
	g2 := g2Call(2)
	n1 := n1Call("WF.Align", 2, 0.25)
	n1GPU := n1Call("WF.Train", 2, 0.25)
	n1GPU.GPUType, n1GPU.GPUCount = "nvidia-tesla-t4", 1
	list := NewPriceList()
	list.SetMachine(g2.machineSpec(), MachineRate{PerHour: 0.85, GPUPerHour: 0.56, BuiltInGPUs: 1})
	list.SetGPU(n1GPU.gpuSpec(), 0.35)

	b := (&Workflow{Calls: map[string][]Call{"WF.Variants": {g2}, "WF.Align": {n1}, "WF.Train": {n1GPU}}}).CalculateCostBreakdownWith(list)

	p := b.ListParts
	if !approx(p.Cromwell, 1.00) || !approx(p.AddedGPU, 0.70) || !approx(p.Catalog, 1.70) || !approx(p.CatalogGPU, 1.12) || p.CatalogAttempts != 1 {
		t.Errorf("parts = %+v, want Cromwell 1.00, added GPU 0.70, catalog 1.70 (GPU 1.12) in 1 attempt", p)
	}
	if !approx(p.Cromwell+p.AddedGPU+p.Catalog, b.ListTotal) {
		t.Errorf("parts add up to %.4f, list total is %.4f", p.Cromwell+p.AddedGPU+p.Catalog, b.ListTotal)
	}
	if !approx(p.Cromwell, b.ActualTotal) {
		t.Errorf("Cromwell's part %.4f should be its own dollars, %.4f", p.Cromwell, b.ActualTotal)
	}
}
