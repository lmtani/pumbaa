package debug

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

// openCostModal opens the per-task cost breakdown. It shows the breakdown
// from the already-loaded tree immediately, and — so subworkflow costs are
// included by default — fetches the fully expanded metadata in the background
// (one call, shared with the timeline) when some subworkflows haven't been
// loaded, then swaps in the complete breakdown.
func (m Model) openCostModal() (tea.Model, tea.Cmd) {
	m.activeModal = ModalCost
	m.costViewport = viewport.New(m.width-10, m.height-8)

	var cmd tea.Cmd
	if m.metadata != nil && m.displayCostBreakdown().SubworkflowsPending > 0 {
		m.retryExpanded(m.metadata.ID)
		cmd = m.requestExpanded(m.metadata.ID)
	}
	cmd = tea.Batch(cmd, m.retryPrices())

	m.costViewport.SetContent(m.buildCostContent())
	return m, cmd
}

// displayCostBreakdown returns the complete breakdown when the expanded
// metadata has been loaded, otherwise the partial one computed from the root.
func (m Model) displayCostBreakdown() *workflow.CostBreakdown {
	if m.metadata == nil {
		return &workflow.CostBreakdown{}
	}
	if expanded := m.expanded.get(m.metadata.ID); expanded != nil {
		return expanded.CalculateCostBreakdownWith(m.prices)
	}
	return m.metadata.CalculateCostBreakdownWith(m.prices)
}

func (m Model) renderCostModal() string {
	title := modalTitleStyle.Render("Cost by Task (most expensive first)")
	content := renderModalViewportContent(m.costViewport.View(), m.costViewport.Width, false, "")
	footer := m.modalFooterWithHints("↑↓ scroll", "PgUp/PgDn page", "esc close")
	return m.renderStandardModal(title, content, footer)
}

func (m Model) handleCostModalKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	actions := viewportModalActions{
		onClose: func(m *Model) { m.activeModal = ModalNone },
	}
	cmd, handled := m.handleViewportModalKeys(msg, &m.costViewport, actions)
	if handled {
		return m, cmd
	}
	return m, nil
}

// buildCostContent renders the cost breakdown table. It shows the API total
// (authoritative) alongside the reconstructed per-task sum, and reports
// whether subworkflow costs are still loading or missing.
func (m Model) buildCostContent() string {
	if m.metadata == nil {
		return mutedStyle.Render("No metadata available")
	}

	breakdown := m.displayCostBreakdown()
	loading := m.expanded.isLoading(m.metadata.ID)
	failure := m.expanded.failure(m.metadata.ID)
	if len(breakdown.Tasks) == 0 {
		if loading {
			return mutedStyle.Render("⏳ Loading subworkflow costs...")
		}
		return mutedStyle.Render("No per-task cost data available (tasks have no VM cost/timing yet)")
	}

	var sb strings.Builder

	// Header: authoritative API total + reconstructed coverage
	if m.totalCost > 0 {
		sb.WriteString(labelStyle.Render("Workflow total (API): "))
		sb.WriteString(costBadgeStyle.Render(fmt.Sprintf("$%.2f", m.totalCost)))
		sb.WriteString("\n")
	}
	if len(m.costProblems) > 0 {
		sb.WriteString(infoNoteStyle.Render(costProblemsLine(m.costProblems, m.costViewport.Width)))
		sb.WriteString("\n")
	}
	if breakdown.ActualTotal > 0 {
		sb.WriteString(mutedStyle.Render(fmt.Sprintf("Accounted here: $%.2f across %d task(s)",
			breakdown.ActualTotal, len(breakdown.Tasks))))
		sb.WriteString("\n")
	}
	showList := breakdown.ListPriceDiffers()
	if showList {
		sb.WriteString(labelStyle.Render("Pumbaa estimate: "))
		sb.WriteString(costBadgeStyle.Render(fmt.Sprintf("≈$%.2f", breakdown.ListTotal)))
		sb.WriteString(mutedStyle.Render(" " + listPriceNote(breakdown)))
		sb.WriteString("\n")
	}
	for _, gap := range breakdown.PricingGaps {
		sb.WriteString(infoNoteStyle.Render(common.Truncate(
			fmt.Sprintf("⚠ No list price for %s: %s", gap.What, gap.Why), max(m.costViewport.Width, 40))))
		sb.WriteString("\n")
	}
	if m.pricesInFlight > 0 {
		sb.WriteString(infoNoteStyle.Render("⏳ Reading list prices for what Cromwell left unpriced..."))
		sb.WriteString("\n")
	}
	if breakdown.HasEstimates() {
		estimated := fmt.Sprintf("~%.1f", breakdown.EstimatedTotal)
		if breakdown.EstimatedTotal < 0.1 {
			estimated = "<0.1"
		}
		sb.WriteString(mutedStyle.Render(fmt.Sprintf(
			"No cost data for some attempts: %s resource-hours estimated (marked ~, not added to $)",
			estimated)))
		sb.WriteString("\n")
	}
	switch {
	case loading:
		sb.WriteString(infoNoteStyle.Render("⏳ Loading subworkflow costs — totals will update shortly..."))
		sb.WriteString("\n")
	case failure != "":
		sb.WriteString(infoNoteStyle.Render("⚠ Could not load subworkflow costs: " + common.Truncate(failure, 60)))
		sb.WriteString("\n")
	case breakdown.SubworkflowsPending > 0:
		sb.WriteString(infoNoteStyle.Render(fmt.Sprintf(
			"⚠ %d subworkflow(s) not included (no server connection to expand).",
			breakdown.SubworkflowsPending)))
		sb.WriteString("\n")
	}
	sb.WriteString("\n")

	// Column widths
	maxNameLen := 20
	for _, t := range breakdown.Tasks {
		if len(t.Name) > maxNameLen {
			maxNameLen = len(t.Name)
		}
	}
	if maxNameLen > 44 {
		maxNameLen = 44
	}

	// Bars are scaled within each unit: dollar rows against the biggest
	// dollar value, estimate-only rows against the biggest estimate. When the
	// list price is shown, it is the dollar value the bars follow.
	scale := costScale{showList: showList}
	for _, t := range breakdown.Tasks {
		scale.maxDollars = max(scale.maxDollars, scale.dollars(t))
		scale.maxEstimated = max(scale.maxEstimated, t.EstimatedCost)
	}

	if showList {
		// Two dollar columns need telling apart.
		sb.WriteString(mutedStyle.Render(fmt.Sprintf("  %s  %s  %s",
			common.PadRight("", maxNameLen), "Cromwell", "  Pumbaa")))
		sb.WriteString("\n")
	}
	for _, t := range breakdown.Tasks {
		sb.WriteString(m.formatCostRow(t, maxNameLen, scale))
		sb.WriteString("\n")
	}

	// Optimization hint: the biggest non-preemptible task is the prime target
	if tip := costOptimizationHint(breakdown); tip != "" {
		sb.WriteString("\n")
		sb.WriteString(infoNoteStyle.Render(tip))
		sb.WriteString("\n")
	}

	return sb.String()
}

// costScale is how the rows of one breakdown are drawn: with or without the
// list-price column, and against which maxima their bars are scaled.
type costScale struct {
	showList     bool
	maxDollars   float64
	maxEstimated float64
}

// dollars is the dollar figure a task's bar follows.
func (s costScale) dollars(t workflow.TaskCost) float64 {
	if s.showList {
		return t.ListCost
	}
	return t.ActualCost
}

func (m Model) formatCostRow(t workflow.TaskCost, maxNameLen int, scale costScale) string {
	name := common.PadRight(t.Name, maxNameLen)

	// A task is shown in the unit it has data for: real dollars, or the
	// resource-hours estimate (marked with ~) when no attempt reported cost.
	// Tasks with dollars AND an estimated remainder keep the ~ as a hint.
	var cost string
	value, maxValue := scale.dollars(t), scale.maxDollars
	switch {
	case scale.showList:
		// Cromwell's figure and pumbaa's side by side; the estimate takes
		// pumbaa's column when neither has dollars for the task.
		cromwell := "       —"
		if t.ActualCost > 0 {
			cromwell = fmt.Sprintf("$%7.2f", t.ActualCost)
		}
		list := fmt.Sprintf("≈$%6.2f", t.ListCost)
		if t.ListCost == 0 {
			list = fmt.Sprintf("~%5.1frh", t.EstimatedCost)
			value, maxValue = t.EstimatedCost, scale.maxEstimated
		}
		cost = cromwell + "  " + list
	case t.ActualCost > 0 && t.EstimatedCost > 0:
		cost = fmt.Sprintf("$%6.2f~", t.ActualCost)
	case t.ActualCost > 0:
		cost = fmt.Sprintf("$%6.2f ", t.ActualCost)
	default:
		cost = fmt.Sprintf("~%5.1frh", t.EstimatedCost)
		value, maxValue = t.EstimatedCost, scale.maxEstimated
	}
	pct := fmt.Sprintf("%5.1f%%", t.Percent)

	// Cost bar proportional to the most expensive task in the same unit
	barWidth := 20
	filled := 0
	if maxValue > 0 {
		filled = int(value / maxValue * float64(barWidth))
	}
	if filled > barWidth {
		filled = barWidth
	}
	bar := mutedStyle.Render("[") +
		valueStyle.Render(strings.Repeat("█", filled)) +
		mutedStyle.Render(strings.Repeat("░", barWidth-filled)+"]")

	// Preemptible marker: flag expensive non-preemptible tasks (optimization target)
	marker := "  "
	if !t.Preemptible {
		if t.Percent >= 15 {
			marker = warnMarkerStyle.Render("◆ ") // costly & on-demand: worth making preemptible
		} else {
			marker = mutedStyle.Render("· ")
		}
	}

	meta := mutedStyle.Render(fmt.Sprintf("%.1fh", t.VMHours))
	if t.ShardCount > 1 {
		meta += mutedStyle.Render(fmt.Sprintf(" ×%d", t.ShardCount))
	}
	if !t.Preemptible {
		meta += mutedStyle.Render(" on-demand")
	} else {
		meta += mutedStyle.Render(" preempt")
	}

	return fmt.Sprintf("%s%s  %s %s  %s  %s",
		marker, name,
		valueStyle.Render(cost), mutedStyle.Render(pct),
		bar, meta)
}

// costProblemsLine tells what the server could not price: the first problem
// in its own words, and how many more there are.
func costProblemsLine(problems []string, width int) string {
	line := "⚠ Cromwell could not price everything: " + problems[0]
	if len(problems) > 1 {
		line = fmt.Sprintf("⚠ Cromwell could not price %d calls: %s (+%d more)", len(problems), problems[0], len(problems)-1)
	}
	return common.Truncate(line, max(width, 40))
}

// listPriceNote says what the list-price total is made of and how old its
// prices are.
func listPriceNote(b *workflow.CostBreakdown) string {
	note := "at list prices"
	if !b.PricesAsOf.IsZero() {
		note += " of " + b.PricesAsOf.Local().Format("2006-01-02")
	}
	if b.GPUTotal > 0 {
		note += fmt.Sprintf(", GPUs included ($%.2f) — Cromwell prices cores and memory only", b.GPUTotal)
	}
	return note
}

// costOptimizationHint points at the biggest on-demand task, the usual
// candidate for switching to preemptible VMs.
func costOptimizationHint(b *workflow.CostBreakdown) string {
	for _, t := range b.Tasks {
		if !t.Preemptible && t.Percent >= 15 {
			return fmt.Sprintf("◆ %s is %.0f%% of cost on on-demand VMs (%.1fh) — making it preemptible could cut cost substantially.",
				t.Name, t.Percent, t.VMHours)
		}
	}
	return ""
}

// warnMarkerStyle highlights expensive on-demand tasks.
var warnMarkerStyle = lipgloss.NewStyle().Foreground(common.StatusRunning).Bold(true)
