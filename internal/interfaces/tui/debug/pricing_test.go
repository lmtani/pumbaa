package debug

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// countingPricer prices every machine at $0.85/h, $0.56 of it the built-in
// GPU, and records what it was asked each time. A machine type in miss is
// not priced, for the reason given.
type countingPricer struct {
	asked []workflow.PricingNeeds
	miss  map[string]string
}

func (p *countingPricer) PriceVMs(_ context.Context, needs workflow.PricingNeeds) *workflow.PriceList {
	p.asked = append(p.asked, needs)
	list := workflow.NewPriceList()
	list.AsOf = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	for _, m := range needs.Machines {
		if why, ok := p.miss[m.Type]; ok {
			list.MissMachine(m, why)
			continue
		}
		list.SetMachine(m, workflow.MachineRate{PerHour: 0.85, GPUPerHour: 0.56, BuiltInGPUs: 1})
	}
	for _, g := range needs.GPUs {
		list.SetGPU(g, 0.56)
	}
	return list
}

// gpuCall is two hours on a machine Cromwell cannot price.
func gpuCall(name string) workflow.Call {
	return workflow.Call{
		Name: name, ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
		Start: at(0), End: at(120), VMStartTime: at(0), VMEndTime: at(120),
		VMCostPerHour: -1, MachineType: "g2-standard-8", GPUType: "nvidia-l4", GPUCount: 1,
		Zones: "us-east1-b", JobID: "projects/p/locations/us-east1/jobs/j", CPU: "8", Memory: "24 GB",
	}
}

// pricedCall is two hours Cromwell priced at $0.25/h.
func pricedCall(name string) workflow.Call {
	return workflow.Call{
		Name: name, ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
		Start: at(0), End: at(120), VMStartTime: at(0), VMEndTime: at(120), VMCostPerHour: 0.25,
	}
}

func pricingModel(t *testing.T, wf *WorkflowMetadata, fetcher *fakeFetcher, pricer *countingPricer) Model {
	t.Helper()
	m := timelineTestModel(t, wf, fetcher, 160, 50)
	if pricer != nil {
		m.SetVMPricer(pricer)
	}
	return m
}

// The run of the bug report: one task on a G2, which Cromwell prices at -1.
// The modal says what Cromwell could not do and shows pumbaa's reading next
// to it; the header carries the estimate.
func TestCostModalShowsTheListPriceNextToCromwells(t *testing.T) {
	wf := &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Variants": {gpuCall("GPU.Variants")}}}
	pricer := &countingPricer{}
	m := pricingModel(t, wf, &fakeFetcher{}, pricer)

	// Before the prices arrive the task is still a resource-hours guess, and
	// the modal says a lookup is under way.
	updated, _ := m.Update(costLoadedMsg{workflowID: "gpu", cost: workflow.ServerCost{
		Problems: []string{"Couldn't find valid vmCostPerHour for GPU.Variants.-1.1"}}})
	m = pressKey(t, updated.(Model), "$")
	before := m.buildCostContent()
	if !strings.Contains(before, "Reading list prices") || !strings.Contains(before, "rh") {
		t.Errorf("before the prices arrive:\n%s", before)
	}
	if !strings.Contains(before, "Cromwell could not price everything: Couldn't find valid vmCostPerHour") {
		t.Errorf("the modal should say what Cromwell could not price:\n%s", before)
	}
	if strings.Contains(m.renderHeader(), "≈$") {
		t.Error("the header shows an estimate before any price arrived")
	}

	m = settle(m, m.priceCmd(m.metadata))
	after := m.buildCostContent()
	for _, want := range []string{"Pumbaa estimate:", "≈$1.70", "at list prices of 2026-12-16", "1 attempt Cromwell could not price, the whole machine at list price (GPUs $1.12 of it)", "Cromwell", "2.0h"} {
		if !strings.Contains(after, want) {
			t.Errorf("after the prices arrive, missing %q:\n%s", want, after)
		}
	}
	for _, gone := range []string{"Reading list prices", "resource-hours", "rh"} {
		if strings.Contains(after, gone) {
			t.Errorf("after the prices arrive, %q should be gone:\n%s", gone, after)
		}
	}
	if !strings.Contains(m.renderHeader(), "≈$1.7000") {
		t.Errorf("the header should carry the estimate:\n%s", m.renderHeader())
	}
	if len(pricer.asked) != 1 {
		t.Errorf("pricer asked %d times, want once", len(pricer.asked))
	}
}

// A run Cromwell priced whole asks the pricer nothing and looks as it always
// did: one column, no second total.
func TestNothingToPriceIsNoLookupAndNoSecondColumn(t *testing.T) {
	wf := &WorkflowMetadata{ID: "plain", Name: "Plain", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"Plain.Align": {pricedCall("Plain.Align")}}}
	pricer := &countingPricer{}
	m := pricingModel(t, wf, &fakeFetcher{}, pricer)

	if cmd := m.priceCmd(m.metadata); cmd != nil {
		t.Error("a run with nothing to price should start no lookup")
	}
	m = pressKey(t, m, "$")
	content := m.buildCostContent()
	if strings.Contains(content, "Pumbaa") || strings.Contains(content, "Reading list prices") || strings.Contains(content, "≈") {
		t.Errorf("nothing was priced by pumbaa, yet the modal says:\n%s", content)
	}
	if !strings.Contains(content, "Accounted here: $0.50") {
		t.Errorf("Cromwell's figure should be shown as before:\n%s", content)
	}
	if len(pricer.asked) != 0 {
		t.Errorf("pricer asked %d times, want never", len(pricer.asked))
	}
}

// Without a pricer the breakdown is Cromwell's alone, as before.
func TestCostModalWithoutAPricer(t *testing.T) {
	wf := &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Variants": {gpuCall("GPU.Variants")}}}
	m := pressKey(t, pricingModel(t, wf, &fakeFetcher{}, nil), "$")

	content := m.buildCostContent()
	if strings.Contains(content, "Pumbaa") || strings.Contains(content, "Reading list prices") {
		t.Errorf("no pricer, yet the modal says:\n%s", content)
	}
	if !strings.Contains(content, "rh") {
		t.Errorf("the task should fall back to resource-hours:\n%s", content)
	}
}

// The GPU task sits in a subworkflow the tree has not loaded. The header
// must not show a total that leaves it out; once the cost modal has fetched
// the expanded metadata, the subworkflow's machine is priced too.
func TestSubworkflowMachinesArePricedOnceExpanded(t *testing.T) {
	sub := &WorkflowMetadata{ID: "sub", Name: "Sub", Calls: map[string][]workflow.Call{
		"Sub.Variants": {gpuCall("Sub.Variants")},
	}}
	root := func(inline *WorkflowMetadata) *WorkflowMetadata {
		subCall := workflow.Call{Name: "Main.Sub", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
			Start: at(0), End: at(120), SubWorkflowID: "sub", SubWorkflowMetadata: inline}
		return &WorkflowMetadata{ID: "main", Name: "Main", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
			Calls: map[string][]workflow.Call{
				"Main.Align": {pricedCall("Main.Align")},
				"Main.Sub":   {subCall},
			}}
	}
	fetcher := &fakeFetcher{expanded: map[string]*WorkflowMetadata{"sub": sub, "main": root(sub)}}
	pricer := &countingPricer{}
	m := pricingModel(t, root(nil), fetcher, pricer)

	if cmd := m.priceCmd(m.metadata); cmd != nil {
		t.Fatal("the root alone has nothing to price")
	}
	if strings.Contains(m.renderHeader(), "≈$") {
		t.Error("the header shows an estimate that cannot include the subworkflow")
	}

	m = pressKey(t, m, "$") // fetches the expanded metadata, then its prices
	content := m.buildCostContent()
	if !strings.Contains(content, "Pumbaa estimate:") || !strings.Contains(content, "≈$2.20") {
		t.Errorf("the subworkflow's machine should be priced (0.50 + 2h × 0.85):\n%s", content)
	}
	if !strings.Contains(m.renderHeader(), "≈$2.2000") {
		t.Errorf("the header should carry the complete estimate:\n%s", m.renderHeader())
	}
	if len(pricer.asked) != 1 || len(pricer.asked[0].Machines) != 1 {
		t.Errorf("pricer asked %+v, want the subworkflow's machine once", pricer.asked)
	}

	// Opening the modal again asks nothing: the answer is already here.
	m = pressKey(t, escape(m), "$")
	if len(pricer.asked) != 1 {
		t.Errorf("reopening the modal asked the pricer again (%d times)", len(pricer.asked))
	}
}

// An answer for another screen's workflow is not this screen's.
func TestPricesForAnotherWorkflowAreIgnored(t *testing.T) {
	wf := &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Variants": {gpuCall("GPU.Variants")}}}
	m := pricingModel(t, wf, &fakeFetcher{}, &countingPricer{})

	other := workflow.NewPriceList()
	other.SetMachine(workflow.MachineSpec{Type: "g2-standard-8", Region: "us-east1"}, workflow.MachineRate{PerHour: 99, BuiltInGPUs: 1})
	updated, _ := m.Update(pricesLoadedMsg{workflowID: "someone-else", prices: other})
	m = updated.(Model)

	if m.prices != nil || m.listPriceTotal != 0 || m.pricesInFlight != 1 {
		t.Errorf("prices = %v, header total %v, in flight %d; want this screen still waiting for its own",
			m.prices, m.listPriceTotal, m.pricesInFlight)
	}
}

// nestedGPUFixture is a root whose GPU task sits in a subworkflow the tree has
// not loaded, as in the run that prompted this: Cromwell prices the rest and
// reports the task it could not.
func nestedGPUFixture() (*WorkflowMetadata, *fakeFetcher) {
	sub := &WorkflowMetadata{ID: "sub", Name: "Sub", Calls: map[string][]workflow.Call{
		"Sub.Variants": {gpuCall("Sub.Variants")},
	}}
	root := func(inline *WorkflowMetadata) *WorkflowMetadata {
		subCall := workflow.Call{Name: "Main.Sub", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
			Start: at(0), End: at(120), SubWorkflowID: "sub", SubWorkflowMetadata: inline}
		return &WorkflowMetadata{ID: "main", Name: "Main", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
			Calls: map[string][]workflow.Call{
				"Main.Align": {pricedCall("Main.Align")},
				"Main.Sub":   {subCall},
			}}
	}
	return root(nil), &fakeFetcher{expanded: map[string]*WorkflowMetadata{"sub": sub, "main": root(sub)}}
}

// couldNotPrice is Cromwell's answer for it: a total of zero and the problem,
// not an error.
var couldNotPrice = costLoadedMsg{workflowID: "main", cost: workflow.ServerCost{
	Problems: []string{"Couldn't find valid vmCostPerHour for Sub.Variants.-1.1"}}}

// The GPU task is inside a subworkflow the screen does not load on opening,
// so nothing asked for its price and the header showed Cromwell's short total
// alone until the cost breakdown was opened. Cromwell saying it could not
// price some calls is the cue to go and get them.
func TestHeaderGetsTheEstimateWithoutOpeningTheBreakdown(t *testing.T) {
	root, fetcher := nestedGPUFixture()
	pricer := &countingPricer{}
	m := pricingModel(t, root, fetcher, pricer)

	updated, cmd := m.Update(couldNotPrice)
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("Cromwell could not price a call the root does not hold: the subworkflows should be fetched")
	}
	if header := m.renderHeader(); !strings.Contains(header, "$— ⚠") || strings.Contains(header, "≈$") {
		t.Errorf("until the estimate arrives the header should flag Cromwell's total as short:\n%s", header)
	}

	m = settle(m, cmd)

	if header := m.renderHeader(); !strings.Contains(header, "≈$2.2000") || strings.Contains(header, "⚠") {
		t.Errorf("the header should carry the estimate (0.50 + 2h × 0.85) and drop the flag:\n%s", header)
	}
	if got := strings.Join(fetcher.fetches, ","); got != "main expand=true" {
		t.Errorf("fetches = %q, want the expanded root once", got)
	}
	if m.activeModal != ModalNone {
		t.Error("nothing should have been opened for it")
	}

	// The breakdown, opened later, reuses both answers.
	m = pressKey(t, m, "$")
	if len(fetcher.fetches) != 1 || len(pricer.asked) != 1 {
		t.Errorf("opening the breakdown asked again: fetches %v, pricer %d times", fetcher.fetches, len(pricer.asked))
	}
}

func TestSubworkflowsAreNotFetchedForTheEstimateWhenThereIsNoNeed(t *testing.T) {
	// Cromwell priced everything: nothing says the estimate would differ.
	root, fetcher := nestedGPUFixture()
	m := pricingModel(t, root, fetcher, &countingPricer{})
	if _, cmd := m.Update(costLoadedMsg{workflowID: "main", cost: workflow.ServerCost{Total: 0.50}}); cmd != nil {
		t.Error("no problem reported: the subworkflows should not be fetched on opening")
	}

	// Watching: each refresh drops what was fetched, and the whole run would
	// be downloaded again every time.
	m = pricingModel(t, root, fetcher, &countingPricer{})
	m.watchActive = true
	if _, cmd := m.Update(couldNotPrice); cmd != nil {
		t.Error("while watching the subworkflows should be left for the breakdown to fetch")
	}

	// No pricer: there would be no estimate to show for it.
	m = pricingModel(t, root, fetcher, nil)
	updated, cmd := m.Update(couldNotPrice)
	if cmd != nil {
		t.Error("without a pricer there is nothing to fetch the subworkflows for")
	}
	if header := updated.(Model).renderHeader(); !strings.Contains(header, "$— ⚠") {
		t.Errorf("Cromwell's total is short all the same, and the header should say so:\n%s", header)
	}
	if len(fetcher.fetches) != 0 {
		t.Errorf("fetches = %v, want none", fetcher.fetches)
	}
}

// The details of a task used to say nothing of its machine or its GPU, and to
// show no cost at all where Cromwell had no rate.
func TestTaskDetailsShowTheMachineTheGPUAndBothCosts(t *testing.T) {
	onDemand := gpuCall("GPU.Variants")
	spot := pricedCall("GPU.Align")
	spot.RanPreemptible, spot.Zones, spot.Preemptible = true, "us-east1-b", "3"
	wf := &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Variants": {onDemand}, "GPU.Align": {spot}}}
	m := pricingModel(t, wf, &fakeFetcher{}, &countingPricer{})

	// Before the prices arrive.
	details := m.renderDetailsContent(treeNode(t, m, "Variants"))
	for _, want := range []string{"Machine: g2-standard-8", "GPU: 1 × nvidia-l4", "Ran on: on-demand VM", "Cromwell: no rate for this VM", "looking up list prices"} {
		if !strings.Contains(details, want) {
			t.Errorf("GPU task before the prices, missing %q:\n%s", want, details)
		}
	}

	m = settle(m, m.priceCmd(m.metadata))

	details = m.renderDetailsContent(treeNode(t, m, "Variants"))
	for _, want := range []string{"Pumbaa: ≈$0.8500/h at list prices", "of which GPU: $0.5600/h", "This attempt: ≈$1.70 over 2h0m"} {
		if !strings.Contains(details, want) {
			t.Errorf("GPU task after the prices, missing %q:\n%s", want, details)
		}
	}
	if strings.Contains(details, "looking up") {
		t.Errorf("the lookup is over:\n%s", details)
	}

	// A task Cromwell priced whole: its rate, as before, and no second reading.
	details = m.renderDetailsContent(treeNode(t, m, "Align"))
	for _, want := range []string{"Ran on: spot VM", "VM Cost/Hour: $0.2500", "This attempt: $0.50 over 2h0m"} {
		if !strings.Contains(details, want) {
			t.Errorf("priced task, missing %q:\n%s", want, details)
		}
	}
	for _, gone := range []string{"Pumbaa", "Machine:", "GPU:"} {
		if strings.Contains(details, gone) {
			t.Errorf("priced task should not mention %q:\n%s", gone, details)
		}
	}
}

// A GPU attached to a machine Cromwell does price: its rate stands, flagged as
// leaving the GPU out, with the list price next to it.
func TestTaskDetailsAddTheGPUCromwellLeavesOut(t *testing.T) {
	call := pricedCall("GPU.Train")
	call.GPUType, call.GPUCount, call.Zones = "nvidia-tesla-t4", 2, "us-east1-b"
	wf := &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Train": {call}}}
	m := pricingModel(t, wf, &fakeFetcher{}, &countingPricer{})
	m = settle(m, m.priceCmd(m.metadata))

	details := m.renderDetailsContent(treeNode(t, m, "Train"))

	for _, want := range []string{
		"GPU: 2 × nvidia-tesla-t4",
		"VM Cost/Hour: $0.2500 (Cromwell, no GPU)",
		"Pumbaa: ≈$1.3700/h at list prices", // 0.25 + 2 × 0.56
		"of which GPU: $1.1200/h",
		"This attempt: $0.50 by Cromwell · ≈$2.74 with the GPU over 2h0m",
	} {
		if !strings.Contains(details, want) {
			t.Errorf("missing %q:\n%s", want, details)
		}
	}
}

// A subworkflow loaded into the tree brings machines nothing asked about yet.
func TestLoadingASubworkflowIntoTheTreePricesItsMachines(t *testing.T) {
	root, fetcher := nestedGPUFixture()
	pricer := &countingPricer{}
	m := pricingModel(t, root, fetcher, pricer)

	m = settle(m, m.fetchSubWorkflowMetadata(treeNode(t, m, "Sub")))

	if len(pricer.asked) != 1 || len(pricer.asked[0].Machines) != 1 {
		t.Fatalf("pricer asked %+v, want the subworkflow's machine once", pricer.asked)
	}
	if details := m.renderDetailsContent(treeNode(t, m, "Variants")); !strings.Contains(details, "Pumbaa: ≈$0.8500/h") {
		t.Errorf("the task's details should have its list price:\n%s", details)
	}
}

func TestAttemptDollarsKeepsFractionsOfACent(t *testing.T) {
	for usd, want := range map[float64]string{0.0021: "$0.0021", 0.5: "$0.50", 12.345: "$12.35"} {
		if got := attemptDollars(usd); got != want {
			t.Errorf("attemptDollars(%v) = %q, want %q", usd, got, want)
		}
	}
}

// The screen was put under another one while the subworkflows were on their
// way: the answer went to the screen on top. Back on top it asks again,
// or the header would keep Cromwell's short total until the breakdown was
// opened.
func TestEstimateIsAskedForAgainAfterTheScreenWasParked(t *testing.T) {
	root, fetcher := nestedGPUFixture()
	m := pricingModel(t, root, fetcher, &countingPricer{})
	updated, lost := m.Update(couldNotPrice)
	m = updated.(Model)
	if lost == nil {
		t.Fatal("the subworkflows should be on their way")
	}

	m.Suspend()
	m = settle(m, m.Reactivate())

	if header := m.renderHeader(); !strings.Contains(header, "≈$2.2000") {
		t.Errorf("back on top the header should get its estimate, fetches = %v:\n%s", fetcher.fetches, header)
	}
}

// An estimate that leaves part of the run out is flagged: it is a floor, not
// the run's cost.
func TestHeaderFlagsAnEstimateThatLeavesPartOfTheRunOut(t *testing.T) {
	shared := gpuCall("GPU.Small")
	shared.MachineType, shared.GPUType, shared.GPUCount = "e2-medium", "", 0
	wf := &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Variants": {gpuCall("GPU.Variants")}, "GPU.Small": {shared}}}
	pricer := &countingPricer{miss: map[string]string{"e2-medium": "e2-medium shares its cores"}}
	m := pricingModel(t, wf, &fakeFetcher{}, pricer)

	m = settle(m, m.priceCmd(m.metadata))

	if header := m.renderHeader(); !strings.Contains(header, "≈$1.7000 ⚠") {
		t.Errorf("the estimate leaves e2-medium out and should say so:\n%s", header)
	}

	// Once everything is priced the flag goes.
	full := pricingModel(t, &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Variants": {gpuCall("GPU.Variants")}}}, &fakeFetcher{}, &countingPricer{})
	full = settle(full, full.priceCmd(full.metadata))
	if header := full.renderHeader(); !strings.Contains(header, "≈$1.7000") || strings.Contains(header, "⚠") {
		t.Errorf("a complete estimate is not flagged:\n%s", header)
	}
}

// A lookup that failed (no credentials yet, a network error) is asked again
// when the breakdown is opened, as the subworkflows are: it used to stick for
// the life of the screen.
func TestOpeningTheBreakdownRetriesWhatCouldNotBePriced(t *testing.T) {
	wf := &WorkflowMetadata{ID: "gpu", Name: "GPU", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{"GPU.Variants": {gpuCall("GPU.Variants")}}}
	pricer := &countingPricer{miss: map[string]string{"g2-standard-8": "no Google credentials"}}
	m := pricingModel(t, wf, &fakeFetcher{}, pricer)
	m = settle(m, m.priceCmd(m.metadata))
	if strings.Contains(m.renderHeader(), "≈$") {
		t.Fatal("nothing could be priced yet")
	}

	pricer.miss = nil // the user logs in
	m = pressKey(t, m, "$")

	if len(pricer.asked) != 2 {
		t.Errorf("pricer asked %d times, want again on opening the breakdown", len(pricer.asked))
	}
	if !strings.Contains(m.renderHeader(), "≈$1.7000") || !strings.Contains(m.buildCostContent(), "Pumbaa estimate:") {
		t.Errorf("the second lookup should have priced it:\n%s\n%s", m.renderHeader(), m.buildCostContent())
	}

	// Nothing left to retry: reopening asks nothing.
	m = pressKey(t, escape(m), "$")
	if len(pricer.asked) != 2 {
		t.Errorf("reopening with nothing missing asked the pricer again (%d times)", len(pricer.asked))
	}
}

// Async messages go to the debug screen on top: another run's /cost answer is
// not this one's, and a failed one does not wipe what was known.
func TestCostAnswersAreMatchedToTheirWorkflow(t *testing.T) {
	root, fetcher := nestedGPUFixture()
	m := pricingModel(t, root, fetcher, &countingPricer{})

	updated, cmd := m.Update(costLoadedMsg{workflowID: "someone-else", cost: workflow.ServerCost{Total: 7, Problems: []string{"x"}}})
	m = updated.(Model)
	if cmd != nil || m.totalCost != 0 || len(m.costProblems) != 0 {
		t.Errorf("another run's answer was taken: total %v, problems %v, cmd %v", m.totalCost, m.costProblems, cmd != nil)
	}

	updated, _ = m.Update(costLoadedMsg{workflowID: "main", cost: workflow.ServerCost{Total: 0.5}})
	updated, _ = updated.(Model).Update(costLoadedMsg{workflowID: "main", err: workflow.ErrConnectionFailed})
	if m = updated.(Model); m.totalCost != 0.5 {
		t.Errorf("a failed refresh wiped the total: %v", m.totalCost)
	}
}

// A screen parked before /cost answered got nothing: back on top it asks
// again, and the problems it reports start the estimate.
func TestAParkedScreenAsksForCromwellsTotalAgain(t *testing.T) {
	root, fetcher := nestedGPUFixture()
	fetcher.cost = couldNotPrice.cost
	m := pricingModel(t, root, fetcher, &countingPricer{})
	m.Suspend() // /cost answered the screen on top

	m = settle(m, m.Reactivate())

	if header := m.renderHeader(); !strings.Contains(header, "$—") || !strings.Contains(header, "≈$2.2000") {
		t.Errorf("back on top the header should have Cromwell's answer and the estimate:\n%s", header)
	}
}

// The estimate is Cromwell's own figure wherever Cromwell priced the VM, not
// a second calculation that happens to agree: the modal says so, splits the
// total by where each dollar came from, and marks the rows it copied.
func TestCostModalSaysWhatTheEstimateIsMadeOf(t *testing.T) {
	n1GPU := pricedCall("Mix.Train")
	n1GPU.GPUType, n1GPU.GPUCount, n1GPU.Zones = "nvidia-tesla-t4", 1, "us-east1-b"
	wf := &WorkflowMetadata{ID: "mix", Name: "Mix", Status: workflow.StatusSucceeded, Start: at(0), End: at(120),
		Calls: map[string][]workflow.Call{
			"Mix.Align":    {pricedCall("Mix.Align")}, // Cromwell's $0.50, taken as it is
			"Mix.Train":    {n1GPU},                   // Cromwell's $0.50 + 2h × $0.56 GPU
			"Mix.Variants": {gpuCall("Mix.Variants")}, // no rate: 2h × $0.85 at list price
		}}
	m := pricingModel(t, wf, &fakeFetcher{}, &countingPricer{})
	m = settle(m, m.priceCmd(m.metadata))
	m = pressKey(t, m, "$")

	content := m.buildCostContent()
	for _, want := range []string{
		"≈$3.82  at list prices of 2026-12-16",
		"$   1.00  Cromwell's own rates where it priced the VM, not checked by pumbaa",
		"pumbaa prices only GPUs and the machines Cromwell could not price",
		"+ $   1.70  1 attempt Cromwell could not price, the whole machine at list price (GPUs $1.12 of it)",
		"+ $   1.12  GPUs Cromwell leaves out of the VMs it priced",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("missing %q:\n%s", want, content)
		}
	}
	rows := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		for _, task := range []string{"Align", "Train", "Variants"} {
			if strings.Contains(line, " "+task+" ") && strings.Contains(line, "[") {
				rows[task] = line
			}
		}
	}
	if !strings.Contains(rows["Align"], "$   0.50      same") {
		t.Errorf("Align is Cromwell's figure and should say so: %q", rows["Align"])
	}
	if !strings.Contains(rows["Train"], "$   0.50  ≈$  1.62") || strings.Contains(rows["Train"], "same") {
		t.Errorf("Train adds the GPU: %q", rows["Train"])
	}
	if !strings.Contains(rows["Variants"], "—  ≈$  1.70") {
		t.Errorf("Variants is priced by pumbaa alone: %q", rows["Variants"])
	}
}
