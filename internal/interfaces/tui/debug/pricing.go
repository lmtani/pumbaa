package debug

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lmtani/pumbaa/internal/application/ports"
	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// pricingTimeout bounds one answer from the pricer. The first one downloads
// the provider's whole price list, which takes a while; every later one is
// read from the local copy.
const pricingTimeout = 2 * time.Minute

// pricesLoadedMsg carries the list prices for a workflow's VMs. It names the
// workflow so that the answer for one debug screen never lands on another.
type pricesLoadedMsg struct {
	workflowID string
	prices     *workflow.PriceList
}

// SetVMPricer attaches the pricer behind the list-price side of the cost
// breakdown. Optional: without it the breakdown shows Cromwell's figures
// alone. Call it before Init, which starts the first lookup.
func (m *Model) SetVMPricer(pricer ports.VMPricer) {
	m.pricer = pricer
	if m.priceCmd(m.metadata) != nil {
		m.pricesInFlight = 1
	}
}

// priceCmd looks up the list prices wf needs and the screen does not have
// yet. Nil when there is nothing to ask: no pricer, or a workflow whose every
// attempt Cromwell priced whole — the usual case, which costs no request.
//
// The needs are collected here, on the UI goroutine: the command only
// carries them, so it never reads a workflow the screen may be rebuilding.
func (m Model) priceCmd(wf *WorkflowMetadata) tea.Cmd {
	if m.pricer == nil || wf == nil || m.metadata == nil {
		return nil
	}
	needs := wf.PricingNeeds().Without(m.prices)
	if needs.Empty() {
		return nil
	}
	pricer, workflowID := m.pricer, m.metadata.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), pricingTimeout)
		defer cancel()
		return pricesLoadedMsg{workflowID: workflowID, prices: pricer.PriceVMs(ctx, needs)}
	}
}

// pricedWorkflow is the most complete metadata there is to price: the
// expanded one once it is loaded, the root until then.
func (m Model) pricedWorkflow() *WorkflowMetadata {
	if m.metadata == nil {
		return nil
	}
	if expanded := m.expanded.get(m.metadata.ID); expanded != nil {
		return expanded
	}
	return m.metadata
}

// requestPrices is priceCmd for the places that can also note a lookup is
// under way.
func (m *Model) requestPrices(wf *WorkflowMetadata) tea.Cmd {
	cmd := m.priceCmd(wf)
	if cmd != nil {
		m.pricesInFlight++
	}
	return cmd
}

// handlePricesLoaded adds what came back to what the screen knows and
// redraws what shows it.
func (m Model) handlePricesLoaded(msg pricesLoadedMsg) (tea.Model, tea.Cmd) {
	if m.metadata == nil || msg.workflowID != m.metadata.ID {
		return m, nil
	}
	if m.pricesInFlight > 0 {
		m.pricesInFlight--
	}
	m.prices = m.prices.Merged(msg.prices)
	m.refreshListPrice()
	if m.activeModal == ModalCost {
		m.costViewport.SetContent(m.buildCostContent())
	}
	return m, nil
}

// refreshListPrice recomputes the list-price total the header shows. It is
// kept, not computed per frame: a breakdown walks every call of the run.
//
// The header shows it only when it says something Cromwell's total does not,
// and only when it covers the whole run — a total missing its subworkflows
// would read as the run's.
func (m *Model) refreshListPrice() {
	m.listPriceTotal = 0
	if m.metadata == nil || m.prices == nil {
		return
	}
	breakdown := m.displayCostBreakdown()
	if breakdown.SubworkflowsPending == 0 && breakdown.ListPriceDiffers() {
		m.listPriceTotal = breakdown.ListTotal
	}
}
