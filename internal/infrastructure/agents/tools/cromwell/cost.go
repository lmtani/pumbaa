package cromwell

import (
	"context"
	"math"
	"time"

	"github.com/lmtani/pumbaa/internal/application/ports"
	"github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/infrastructure/agents/tools/types"
)

// CostHandler handles the "cost" action: the per-task cost breakdown,
// keeping Cromwell's dollars, the list price and resource-hour estimates in
// separate fields.
type CostHandler struct {
	fetcher ports.WorkflowMetadataFetcher
	pricer  ports.VMPricer // optional: nil reports Cromwell's figures alone
}

// NewCostHandler creates a new CostHandler. pricer may be nil.
func NewCostHandler(fetcher ports.WorkflowMetadataFetcher, pricer ports.VMPricer) *CostHandler {
	return &CostHandler{fetcher: fetcher, pricer: pricer}
}

// Handle implements types.Handler.
func (h *CostHandler) Handle(ctx context.Context, input types.Input) (types.Output, error) {
	const action = "cost"
	if input.WorkflowID == "" {
		return types.NewErrorOutput(action, "workflow_id is required"), nil
	}

	wf, err := fetchExpandedWorkflow(ctx, h.fetcher, input.WorkflowID)
	if err != nil {
		return types.NewErrorOutput(action, err.Error()), nil
	}

	var prices *workflow.PriceList
	if h.pricer != nil {
		prices = h.pricer.PriceVMs(ctx, wf.PricingNeeds())
	}
	b := wf.CalculateCostBreakdownWith(prices)
	// The list price is worth a field of its own only where it says
	// something Cromwell's figure does not.
	listDiffers := b.ListPriceDiffers()

	tasks := make([]map[string]any, 0, len(b.Tasks))
	for _, t := range b.Tasks {
		entry := map[string]any{
			"task":     t.Name,
			"percent":  round1(t.Percent),
			"vm_hours": round1(t.VMHours),
			"shards":   t.ShardCount,
			"attempts": t.AttemptCount,
		}
		if t.ActualCost > 0 {
			entry["cost_usd"] = round2(t.ActualCost)
		}
		if listDiffers && t.ListCost > 0 {
			entry["list_price_usd"] = round2(t.ListCost)
			if t.GPUCost > 0 {
				entry["gpu_usd"] = round2(t.GPUCost)
			}
		}
		if t.EstimatedCost > 0 {
			entry["estimated_resource_hours"] = round2(t.EstimatedCost)
		}
		if !t.Preemptible {
			entry["on_demand"] = true
		}
		tasks = append(tasks, entry)
	}

	data := map[string]any{
		"id":             input.WorkflowID,
		"status":         string(wf.Status),
		"total_cost_usd": round2(b.ActualTotal),
		"tasks":          tasks,
		"note":           "running tasks accrue cost up to now; cost_usd comes from Cromwell's VM rates (cores and memory only), estimated_resource_hours is a dimensionless fallback (cpu×memGB×hours), never added to dollars",
	}
	if listDiffers {
		data["list_price_total_usd"] = round2(b.ListTotal)
		if b.GPUTotal > 0 {
			data["gpu_total_usd"] = round2(b.GPUTotal)
		}
		if !b.PricesAsOf.IsZero() {
			data["list_prices_as_of"] = b.PricesAsOf.Format(time.DateOnly)
		}
		// What the total is made of: where Cromwell priced the VM its own
		// figure is taken as it is, not computed again.
		parts := map[string]any{"cromwell_rates_usd": round2(b.ListParts.Cromwell)}
		if b.ListParts.AddedGPU > 0 {
			parts["gpus_cromwell_left_out_usd"] = round2(b.ListParts.AddedGPU)
		}
		if b.ListParts.CatalogAttempts > 0 {
			parts["machines_cromwell_could_not_price_usd"] = round2(b.ListParts.Catalog)
			parts["machines_cromwell_could_not_price_attempts"] = b.ListParts.CatalogAttempts
		}
		data["list_price_parts"] = parts
		data["list_price_note"] = "list_price_usd is Cromwell's own figure wherever Cromwell priced the VM (taken as it is: pumbaa does not check it), plus what pumbaa priced itself from the cloud's public price list: the GPUs Cromwell never prices and the machine types it cannot price (list_price_parts splits the total this way). It is the more complete figure — prefer it, say it is an estimate at list prices, and never add it to cost_usd"
	}
	if len(b.PricingGaps) > 0 {
		gaps := make([]map[string]string, 0, len(b.PricingGaps))
		for _, gap := range b.PricingGaps {
			gaps = append(gaps, map[string]string{"what": gap.What, "why": gap.Why})
		}
		data["list_price_gaps"] = gaps
	}
	if b.EstimatedTotal > 0 {
		data["estimated_total_resource_hours"] = round2(b.EstimatedTotal)
	}
	if b.SubworkflowsPending > 0 {
		data["subworkflows_not_included"] = b.SubworkflowsPending
	}

	// The API total is authoritative when the server provides it, and its
	// problems say why it may be short.
	if api, err := h.fetcher.GetWorkflowCost(ctx, input.WorkflowID); err == nil {
		if api.Total > 0 {
			data["api_total"] = round2(api.Total)
			data["api_currency"] = api.Currency
		}
		if len(api.Problems) > 0 {
			// Cromwell lists one problem per attempt it could not price: a
			// large scatter would fill the context with near-copies.
			data["api_cost_problems"] = api.Problems[:min(len(api.Problems), maxCostProblems)]
			if len(api.Problems) > maxCostProblems {
				data["api_cost_problem_count"] = len(api.Problems)
			}
		}
	}

	return types.NewSuccessOutput(action, data), nil
}

// maxCostProblems is how many of the server's cost problems are passed on.
const maxCostProblems = 5

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }
