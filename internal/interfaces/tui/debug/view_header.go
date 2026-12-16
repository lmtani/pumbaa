package debug

import (
	"fmt"

	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

func (m Model) renderHeader() string {
	brand := common.HeaderBrandStyle.Render("Pumbaa")
	screens := []common.Screen{
		{Name: "Dashboard", Active: false},
		{Name: "Debug", Active: true},
	}
	if m.origin != "" {
		screens = []common.Screen{
			{Name: "Debug", Active: false},
			{Name: "Cache source", Active: true},
		}
	}
	breadcrumbs := common.RenderBreadcrumbs(screens)

	// Status badge
	statusText := string(m.metadata.Status)
	statusIcon := common.StatusIcon(statusText)
	statusBadge := common.StatusBadgeStyle(statusText).Render(statusIcon + " " + statusText)

	// Workflow name (truncated to keep the bar on one line) and short ID
	workflowName := headerTitleStyle.Render(common.Truncate(m.metadata.Name, 40))
	shortID := m.metadata.ID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	workflowID := mutedStyle.Render(shortID)

	left := brand + " " + breadcrumbs + "  " + statusBadge + " " + workflowName + " " + workflowID

	// Right side: duration, cost and search badges
	right := ""
	if !m.metadata.Start.IsZero() {
		duration := m.metadata.End.Sub(m.metadata.Start)
		if m.metadata.End.IsZero() {
			duration = 0
		}
		right += durationBadgeStyle.Render(formatDuration(duration))
	}
	if m.totalCost > 0 || len(m.costProblems) > 0 {
		// Cromwell answers a total of zero, not an error, when it could
		// not price a VM: that is no total, and must not vanish either.
		total := "$—"
		if m.totalCost > 0 {
			total = fmt.Sprintf("$%.4f", m.totalCost)
		}
		if m.estimatePending() {
			// Cromwell said it could not price everything, and Pumbaa's
			// reading is not here (yet) to stand next to it.
			total += " ⚠"
		}
		right += costBadgeStyle.Render(total)
	}
	if m.listPriceTotal > 0 {
		// Pumbaa's reading at list prices, shown when Cromwell's total is
		// short of it (the cost modal says by what), and flagged when it
		// leaves part of the run out too.
		estimate := fmt.Sprintf("≈$%.4f", m.listPriceTotal)
		if m.listPriceShort {
			estimate += " ⚠"
		}
		right += costBadgeStyle.Render(estimate)
	}
	if m.watchActive {
		right += watchBadgeStyle.Render(fmt.Sprintf("⟳ WATCH %ds", int(watchInterval.Seconds())))
	}
	if m.searchActive || m.searchQuery != "" {
		label := "SEARCH"
		if m.searchActive && m.searchQuery == "" {
			label = "SEARCH..."
		} else if m.searchQuery != "" {
			label = "SEARCH: " + truncate(m.searchQuery, 24)
		}
		right += searchBadgeStyle.Render(label)
	}

	return common.RenderHeaderBar(m.width, left, right)
}
