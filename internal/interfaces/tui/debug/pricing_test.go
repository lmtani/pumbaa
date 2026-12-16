package debug

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// countingPricer prices every machine at $0.85/h, $0.56 of it the built-in
// GPU, and records what it was asked each time.
type countingPricer struct {
	asked []workflow.PricingNeeds
}

func (p *countingPricer) PriceVMs(_ context.Context, needs workflow.PricingNeeds) *workflow.PriceList {
	p.asked = append(p.asked, needs)
	list := workflow.NewPriceList()
	list.AsOf = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	for _, m := range needs.Machines {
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
	updated, _ := m.Update(costLoadedMsg{cost: workflow.ServerCost{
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
	for _, want := range []string{"Pumbaa estimate:", "≈$1.70", "at list prices of 2026-12-16", "GPUs included ($1.12)", "Cromwell", "2.0h"} {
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
