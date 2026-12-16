package debug

import (
	"fmt"
	"math"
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
		for _, line := range listPartLines(breakdown.ListParts) {
			sb.WriteString(mutedStyle.Render(common.Truncate(line, max(m.costViewport.Width, 40))))
			sb.WriteString("\n")
		}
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
		list := valueStyle.Render(fmt.Sprintf("≈$%6.2f", t.ListCost))
		switch {
		case t.ListCost == 0:
			list = valueStyle.Render(fmt.Sprintf("~%5.1frh", t.EstimatedCost))
			value, maxValue = t.EstimatedCost, scale.maxEstimated
		case listCopiesCromwell(t):
			// Pumbaa took Cromwell's own rate: the same dollars, not a
			// second calculation that happens to agree.
			list = mutedStyle.Render("    same")
		}
		cost = valueStyle.Render(cromwell) + "  " + list
	case t.ActualCost > 0 && t.EstimatedCost > 0:
		cost = valueStyle.Render(fmt.Sprintf("$%6.2f~", t.ActualCost))
	case t.ActualCost > 0:
		cost = valueStyle.Render(fmt.Sprintf("$%6.2f ", t.ActualCost))
	default:
		cost = valueStyle.Render(fmt.Sprintf("~%5.1frh", t.EstimatedCost))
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
		cost, mutedStyle.Render(pct),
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

// listPriceNote says how old the list prices are, and that pumbaa prices
// only what Cromwell leaves out: the rest is Cromwell's figure, unchecked.
func listPriceNote(b *workflow.CostBreakdown) string {
	note := "at list prices"
	if !b.PricesAsOf.IsZero() {
		note += " of " + b.PricesAsOf.Local().Format("2006-01-02")
	}
	return note + " — pumbaa prices only GPUs and the machines Cromwell could not price"
}

// listPartLines says what the estimate is made of, one line per source:
// Cromwell's own figure where it priced the VM, which pumbaa takes as it is,
// and what pumbaa priced itself. Without it the estimate reads as a second
// calculation of every task, which it is not.
func listPartLines(p workflow.ListParts) []string {
	var lines []string
	sign := "  "
	if p.Cromwell >= 0.005 {
		lines = append(lines, fmt.Sprintf("    $%7.2f  Cromwell's own rates where it priced the VM, not checked by pumbaa (\"same\" below)", p.Cromwell))
		sign = "+ "
	}
	if p.Catalog >= 0.005 {
		line := fmt.Sprintf("  %s$%7.2f  %s Cromwell could not price, the whole machine at list price", sign, p.Catalog, plural(p.CatalogAttempts, "attempt"))
		if p.CatalogGPU >= 0.005 {
			line += fmt.Sprintf(" (GPUs $%.2f of it)", p.CatalogGPU)
		}
		lines = append(lines, line)
		sign = "+ "
	}
	if p.AddedGPU >= 0.005 {
		lines = append(lines, fmt.Sprintf("  %s$%7.2f  GPUs Cromwell leaves out of the VMs it priced (it prices cores and memory only)", sign, p.AddedGPU))
	}
	return lines
}

// listCopiesCromwell reports whether a task's list price is Cromwell's own
// figure: every attempt priced at Cromwell's rate, nothing added.
func listCopiesCromwell(t workflow.TaskCost) bool {
	return t.ActualCost > 0 && math.Abs(t.ListCost-t.ActualCost) < 0.005
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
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
