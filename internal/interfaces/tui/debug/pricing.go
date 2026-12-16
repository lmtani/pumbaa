package debug

import (
	"context"
	"fmt"
	"strings"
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
	m.updateDetailsContent() // the selected task's cost may have a list price now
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
	m.listPriceTotal, m.listPriceShort = 0, false
	if m.metadata == nil || m.prices == nil {
		return
	}
	breakdown := m.displayCostBreakdown()
	if breakdown.SubworkflowsPending == 0 && breakdown.ListPriceDiffers() {
		m.listPriceTotal = breakdown.ListTotal
		m.listPriceShort = breakdown.ListPriceIncomplete()
	}
}

// priceWhatCromwellCouldNot fetches the subworkflows once Cromwell has said it
// could not price some calls and the root does not hold them all: the calls it
// gave up on are the ones the estimate is for, and they are usually inside a
// subworkflow the screen has not loaded. Without this the header would show
// Cromwell's short total alone until the cost breakdown was opened.
//
// One request, shared with the breakdown and the timeline. Not while watching:
// each refresh drops what was fetched, and this would download the whole run
// again every time.
func (m *Model) priceWhatCromwellCouldNot() tea.Cmd {
	if m.pricer == nil || m.metadata == nil || len(m.costProblems) == 0 || m.watchActive {
		return nil
	}
	if m.displayCostBreakdown().SubworkflowsPending == 0 {
		return nil
	}
	return m.requestExpanded(m.metadata.ID)
}

// retryPrices drops what the screen's price list could not price and asks
// again, so a failure (no credentials yet, a network error, a timeout) does
// not stick for the life of the screen. Opening the cost breakdown calls it,
// as it calls retryExpanded. Nothing is asked while a lookup is on its way.
func (m *Model) retryPrices() tea.Cmd {
	if m.pricer == nil || m.pricesInFlight > 0 || len(m.prices.Gaps()) == 0 {
		return nil
	}
	m.prices = m.prices.WithoutGaps()
	return m.requestPrices(m.pricedWorkflow())
}

// estimatePending reports whether Cromwell's total is known to be short and
// Pumbaa's is not there to say by how much: still being looked up, or not to
// be had (no credentials, a type the price list does not carry).
func (m Model) estimatePending() bool {
	return len(m.costProblems) > 0 && m.listPriceTotal == 0
}

// renderCostSection is the cost of the selected attempt in the details panel:
// Cromwell's rate and, where it says something else, the list price next to
// it. A VM with a GPU, or of a family Cromwell does not price, used to show no
// cost here at all.
func (m Model) renderCostSection(call *workflow.Call) string {
	price := m.prices.Attempt(*call)
	differs := price.Quoted && price.Quote.Basis != workflow.QuoteCromwell
	if call.VMCostPerHour <= 0 && !price.NoCromwellRate && !differs {
		return "" // nothing ran on a VM anyone priced: a cache hit, a local backend
	}

	var sb strings.Builder
	sb.WriteString("\n")
	sb.WriteString(titleStyle.Render("Cost") + "\n")

	switch {
	case call.VMCostPerHour > 0 && differs:
		sb.WriteString(labelStyle.Render("VM Cost/Hour: ") + valueStyle.Render(fmt.Sprintf("$%.4f", call.VMCostPerHour)) +
			mutedStyle.Render(" (Cromwell, no GPU)") + "\n")
	case call.VMCostPerHour > 0:
		sb.WriteString(labelStyle.Render("VM Cost/Hour: ") + valueStyle.Render(fmt.Sprintf("$%.4f", call.VMCostPerHour)) + "\n")
	default:
		sb.WriteString(labelStyle.Render("Cromwell: ") + mutedStyle.Render("no rate for this VM") + "\n")
	}

	switch {
	case differs:
		sb.WriteString(labelStyle.Render("Pumbaa: ") + valueStyle.Render(fmt.Sprintf("≈$%.4f/h", price.Quote.PerHour)) +
			mutedStyle.Render(" at list prices") + "\n")
		if price.Quote.GPUPerHour > 0 {
			sb.WriteString(mutedStyle.Render(fmt.Sprintf("  of which GPU: $%.4f/h", price.Quote.GPUPerHour)) + "\n")
		}
	case price.Quoted:
		// Cromwell's rate is the whole of it: nothing to add.
	case m.pricesInFlight > 0 || m.expanded.isLoading(m.metadata.ID):
		sb.WriteString(labelStyle.Render("Pumbaa: ") + mutedStyle.Render("looking up list prices...") + "\n")
	case price.NoCromwellRate || call.GPUType != "":
		sb.WriteString(labelStyle.Render("Pumbaa: ") + mutedStyle.Render("no list price ($ says why)") + "\n")
	}

	if price.Hours > 0 {
		over := mutedStyle.Render(" over " + formatDurationCompact(time.Duration(price.Hours*float64(time.Hour))))
		switch {
		case price.Cromwell > 0 && differs:
			sb.WriteString(labelStyle.Render("This attempt: ") + valueStyle.Render(attemptDollars(price.Cromwell)) +
				mutedStyle.Render(" by Cromwell · ") + valueStyle.Render("≈"+attemptDollars(price.List)) + mutedStyle.Render(" with the GPU") + over + "\n")
		case differs:
			sb.WriteString(labelStyle.Render("This attempt: ") + valueStyle.Render("≈"+attemptDollars(price.List)) + over + "\n")
		case price.Cromwell > 0:
			sb.WriteString(labelStyle.Render("This attempt: ") + valueStyle.Render(attemptDollars(price.Cromwell)) + over + "\n")
		}
	}
	return sb.String()
}

// attemptDollars formats what one attempt cost. Most attempts cost a fraction
// of a cent, which two decimals would print as $0.00.
func attemptDollars(usd float64) string {
	if usd < 0.01 {
		return fmt.Sprintf("$%.4f", usd)
	}
	return fmt.Sprintf("$%.2f", usd)
}
