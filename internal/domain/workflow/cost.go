// cost.go contains per-task cost breakdown logic for a workflow. It reuses
// the same attempt-cost estimate as the preemption analysis, but aggregates
// every task (preemptible or not) so users can see where the money goes.
package workflow

import (
	"math"
	"sort"
	"strconv"
	"time"
)

// TaskCost is a Value Object with the aggregated cost of one task (summed
// across its shards and attempts). Real dollars and resource estimates are
// different units, so they are kept in separate fields and never added
// together.
type TaskCost struct {
	Name          string
	ActualCost    float64 // Dollars as Cromwell tells them: vmCostPerHour × billed hours (cores and memory only)
	EstimatedCost float64 // Resource-hours (cpu × memGB × hours) for attempts with no dollars from either source
	// ListCost is the task in dollars at the provider's list prices
	// (pricing.go): Cromwell's own figure where it is complete, plus the
	// accelerators it leaves out and the machines it cannot price. Zero when
	// no price list was applied.
	ListCost float64
	// GPUCost is the part of ListCost that is accelerators.
	GPUCost      float64
	VMHours      float64 // Sum of billed compute time across shards/attempts, in hours
	ShardCount   int     // Number of shards
	AttemptCount int     // Total attempts across shards
	Preemptible  bool    // True if the task ran on preemptible VMs
	// Percent is the task's share within its unit: of the list-price dollars
	// when a price list was applied, else of Cromwell's dollars when any
	// exist, otherwise of the estimated resource-hours.
	Percent float64
}

// CostBreakdown is a Value Object with per-task costs for a workflow,
// sorted by actual cost (then estimate) descending.
type CostBreakdown struct {
	Tasks []TaskCost
	// ActualTotal is the sum of real dollar costs (reconstructed from loaded
	// metadata). EstimatedTotal is the sum of resource-hours estimates — a
	// different unit, reported separately and never added to ActualTotal.
	ActualTotal    float64
	EstimatedTotal float64
	// ListTotal and GPUTotal sum the tasks' ListCost and GPUCost. They are
	// dollars like ActualTotal, but a second reading of the same VMs, not
	// more of them: shown next to it, never added to it.
	ListTotal float64
	GPUTotal  float64
	// ListParts says what ListTotal is made of: how much of it is Cromwell's
	// own figure and how much pumbaa priced itself.
	ListParts ListParts
	// PricesAsOf is when the list prices were read from the provider; zero
	// when none was needed. PricingGaps is what could not be priced.
	PricesAsOf  time.Time
	PricingGaps []PricingGap
	// UnpricedAttempts counts the attempts that ran on a VM Cromwell gave no
	// rate for and the list could not price either: neither total has them.
	UnpricedAttempts int
	// listPriced is whether a price list was applied at all: without one the
	// list-price fields are empty, not a second opinion of zero dollars.
	listPriced bool
	// SubworkflowsPending is the number of subworkflow calls whose metadata
	// was not loaded, so their tasks are absent from this breakdown.
	SubworkflowsPending int
}

// ListParts splits the list-price total by where each dollar came from.
// Cromwell + AddedGPU + Catalog is ListTotal.
type ListParts struct {
	// Cromwell is Cromwell's own rates, taken as they are wherever it priced
	// the VM: the same dollars as ActualTotal, not a second calculation.
	Cromwell float64
	// AddedGPU is the accelerators Cromwell leaves out of the VMs it priced.
	AddedGPU float64
	// Catalog is the machines Cromwell could not price, at list price, and
	// CatalogGPU the accelerator part of it.
	Catalog         float64
	CatalogGPU      float64
	CatalogAttempts int
}

// ServerCost is the workflow's total as the server itself tells it, and what
// it could not price on the way there: Cromwell answers a total of zero and a
// list of problems rather than an error when a VM rate is missing.
type ServerCost struct {
	Total    float64
	Currency string
	Problems []string
}

// HasEstimates reports whether any attempt lacked real cost data and fell
// back to the resource-hours estimate.
func (b *CostBreakdown) HasEstimates() bool {
	return b.EstimatedTotal > 0
}

// ListPriceIncomplete reports whether the list-price total leaves part of the
// run out: something the price list could not price, or an attempt neither
// Cromwell nor the list put a rate on. Such a total is a floor, not the run's.
func (b *CostBreakdown) ListPriceIncomplete() bool {
	return b.listPriced && (len(b.PricingGaps) > 0 || b.UnpricedAttempts > 0)
}

// ListPriceDiffers reports whether the list prices tell a different total
// than Cromwell's rates do — an accelerator Cromwell left out, or a machine
// it could not price. When they agree there is one number to show.
func (b *CostBreakdown) ListPriceDiffers() bool {
	return b.listPriced && math.Abs(b.ListTotal-b.ActualTotal) >= 0.005
}

// CalculateCostBreakdown aggregates the cost of every task in the workflow,
// recursing into any loaded subworkflow metadata. Subworkflow calls whose
// metadata has not been fetched are counted in SubworkflowsPending so callers
// can tell the breakdown is partial.
func (w *Workflow) CalculateCostBreakdown() *CostBreakdown {
	return w.CalculateCostBreakdownWith(nil)
}

// CalculateCostBreakdownWith is CalculateCostBreakdown with the list prices
// applied next to Cromwell's. A nil list leaves the list-price fields zero.
func (w *Workflow) CalculateCostBreakdownWith(prices *PriceList) *CostBreakdown {
	type agg struct {
		actual    float64
		estimated float64
		list      float64
		gpu       float64
		vmHours   float64
		shards    map[string]bool
		attempts  int
		preempt   bool
	}
	aggregations := make(map[string]*agg)
	var order []string
	pending, unpriced := 0, 0
	var parts ListParts
	// A single anchor for the whole traversal: running attempts accrue their
	// cost up to this instant.
	now := time.Now()

	// scope identifies the (sub)workflow instance a call belongs to, so that
	// shards of same-named tasks in different subworkflow instances are not
	// collapsed together (a scattered subworkflow runs the same task many
	// times, each at shard -1 of its own instance).
	var walk func(calls map[string][]Call, scope string)
	walk = func(calls map[string][]Call, scope string) {
		for callName, callList := range calls {
			short := preemptionShortTaskName(callName)
			for _, call := range callList {
				if call.SubWorkflowMetadata != nil {
					walk(call.SubWorkflowMetadata.Calls, subworkflowScope(scope, callName, call.ShardIndex))
					continue
				}
				if call.SubWorkflowID != "" {
					// A subworkflow call whose metadata was not loaded.
					pending++
					continue
				}

				a := aggregations[short]
				if a == nil {
					a = &agg{shards: make(map[string]bool)}
					aggregations[short] = a
					order = append(order, short)
				}
				cost := priceAttempt(call, prices, now)
				if cost.unpriced {
					unpriced++
				}
				parts.add(cost)
				a.actual += cost.actual
				a.estimated += cost.estimated
				a.list += cost.list
				a.gpu += cost.gpu
				a.vmHours += cost.hours
				a.attempts++
				a.shards[scope+strconv.Itoa(call.ShardIndex)] = true
				if IsPreemptible(call.Preemptible) {
					a.preempt = true
				}
			}
		}
	}
	walk(w.Calls, "")

	breakdown := &CostBreakdown{
		SubworkflowsPending: pending,
		PricingGaps:         prices.Gaps(),
		UnpricedAttempts:    unpriced,
		ListParts:           parts,
	}
	if prices != nil {
		breakdown.PricesAsOf = prices.AsOf
		breakdown.listPriced = true
	}
	for _, name := range order {
		a := aggregations[name]
		breakdown.ActualTotal += a.actual
		breakdown.EstimatedTotal += a.estimated
		breakdown.ListTotal += a.list
		breakdown.GPUTotal += a.gpu
		breakdown.Tasks = append(breakdown.Tasks, TaskCost{
			Name:          name,
			ActualCost:    a.actual,
			EstimatedCost: a.estimated,
			ListCost:      a.list,
			GPUCost:       a.gpu,
			VMHours:       a.vmHours,
			ShardCount:    len(a.shards),
			AttemptCount:  a.attempts,
			Preemptible:   a.preempt,
		})
	}

	// Percent within a single unit: prefer the list price, the most complete
	// dollars there are, then Cromwell's; when the workflow has neither (e.g.
	// a backend that reports no cost), fall back to the estimate so relative
	// weights are still meaningful.
	for i := range breakdown.Tasks {
		switch {
		case breakdown.ListTotal > 0:
			breakdown.Tasks[i].Percent = breakdown.Tasks[i].ListCost / breakdown.ListTotal * 100
		case breakdown.ActualTotal > 0:
			breakdown.Tasks[i].Percent = breakdown.Tasks[i].ActualCost / breakdown.ActualTotal * 100
		case breakdown.EstimatedTotal > 0:
			breakdown.Tasks[i].Percent = breakdown.Tasks[i].EstimatedCost / breakdown.EstimatedTotal * 100
		}
	}

	sort.Slice(breakdown.Tasks, func(i, j int) bool {
		if breakdown.Tasks[i].ListCost != breakdown.Tasks[j].ListCost {
			return breakdown.Tasks[i].ListCost > breakdown.Tasks[j].ListCost
		}
		if breakdown.Tasks[i].ActualCost != breakdown.Tasks[j].ActualCost {
			return breakdown.Tasks[i].ActualCost > breakdown.Tasks[j].ActualCost
		}
		return breakdown.Tasks[i].EstimatedCost > breakdown.Tasks[j].EstimatedCost
	})

	return breakdown
}

// subworkflowScope extends a scope with one subworkflow call instance —
// name plus the call's own shard index, so each element of a scattered
// subworkflow is a distinct instance.
func subworkflowScope(scope, callName string, shardIndex int) string {
	return scope + callName + "#" + strconv.Itoa(shardIndex) + "/"
}

// attemptCost is one attempt's cost in each of the units it can be told in.
type attemptCost struct {
	actual    float64 // Cromwell's dollars
	estimated float64 // resource-hours, when there are no dollars at all
	list      float64 // list-price dollars
	gpu       float64 // the accelerator part of list
	hours     float64 // billable VM time
	// unpriced: Cromwell had no rate for the VM and the list has none either
	unpriced bool
	// basis is where the list price came from; zero when there is none.
	basis QuoteBasis
}

// add counts one attempt's list price in the part it came from.
func (p *ListParts) add(cost attemptCost) {
	switch cost.basis {
	case QuoteCromwell:
		p.Cromwell += cost.list
	case QuoteCromwellPlusGPU:
		p.Cromwell += cost.list - cost.gpu
		p.AddedGPU += cost.gpu
	case QuoteCatalog:
		p.Catalog += cost.list
		p.CatalogGPU += cost.gpu
		p.CatalogAttempts++
	}
}

// priceAttempt tells one attempt's cost: Cromwell's dollars and the list
// price side by side, and the resource-hours estimate only when neither
// could put a dollar figure on it.
func priceAttempt(call Call, prices *PriceList, now time.Time) attemptCost {
	hours := billableHours(call, now)
	cost := attemptCost{hours: hours}
	if call.VMCostPerHour > 0 && hours > 0 {
		cost.actual = call.VMCostPerHour * hours
	}
	quote, quoted := prices.Quote(call)
	if quoted && hours > 0 {
		cost.list = quote.PerHour * hours
		cost.gpu = quote.GPUPerHour * hours
		cost.basis = quote.Basis
	}
	cost.unpriced = call.VMCostPerHour < 0 && !quoted && !call.CacheHit
	if cost.actual == 0 && cost.list == 0 {
		cost.estimated = resourceHoursEstimate(call, now)
	}
	if call.CacheHit {
		// The window of a cache hit is the copy of its outputs, not a VM.
		cost.hours = 0
	}
	return cost
}

// attemptCostParts splits one attempt's cost into its unit: real dollars when
// Cromwell reported a VM rate and a billable window, or a resource-hours
// estimate otherwise. Exactly one of the two is non-zero.
func attemptCostParts(call Call, now time.Time) (actual, estimated float64) {
	if call.VMCostPerHour > 0 {
		if hours := billableHours(call, now); hours > 0 {
			return call.VMCostPerHour * hours, 0
		}
	}
	return 0, resourceHoursEstimate(call, now)
}

// resourceHoursEstimate is the dimensionless fallback cost (cpu × memGB ×
// hours) used when an attempt has no real cost data.
func resourceHoursEstimate(call Call, now time.Time) float64 {
	cpu := parseCPUFromString(call.CPU)
	if cpu <= 0 {
		cpu = 1
	}
	mem := parseMemoryGBFromString(call.Memory)
	if mem <= 0 {
		mem = 1
	}

	durationHours := billableHours(call, now)
	if durationHours <= 0 {
		durationHours = 0.01 // Minimum 36 seconds
	}

	return cpu * mem * durationHours
}
