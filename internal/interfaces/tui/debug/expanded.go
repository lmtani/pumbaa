package debug

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"
)

// expandedCache holds the fully expanded metadata of workflows
// (expandSubWorkflows=true): every subworkflow, however deep, in one call.
// It is fetched at most once per workflow and snapshot and shared by
// everything that needs the subworkflows the tree has not loaded — the cost
// breakdown, the timeline and the task dependencies — so opening one after
// the other does not download the run again. A watch refresh drops it.
type expandedCache struct {
	byID map[string]*WorkflowMetadata // fetched, by workflow ID
	// loading holds the request in flight for each workflow, by its number.
	// Only that request's answer is taken: one given up on (the screen was
	// parked) can still answer after the workflow was asked for again, and
	// would otherwise pass for the new request's answer.
	loading  map[string]int
	requests int               // requests made so far; the last one's number
	failed   map[string]string // error of the last attempt
}

// expandedLoadedMsg carries the expanded metadata of a workflow, or why it
// could not be fetched, for the request numbered request.
type expandedLoadedMsg struct {
	workflowID string
	request    int
	metadata   *WorkflowMetadata
	err        error
}

func (c expandedCache) get(id string) *WorkflowMetadata { return c.byID[id] }
func (c expandedCache) isLoading(id string) bool        { return c.loading[id] != 0 }
func (c expandedCache) failure(id string) string        { return c.failed[id] }

// requestExpanded starts fetching a workflow's expanded metadata unless it is
// already here, on its way, or failed since it was last asked for: a modal
// asks again each time it is opened, not each time it redraws.
func (m *Model) requestExpanded(workflowID string) tea.Cmd {
	c := &m.expanded
	if m.fetcher == nil || workflowID == "" || c.byID[workflowID] != nil || c.isLoading(workflowID) || c.failed[workflowID] != "" {
		return nil
	}
	if c.loading == nil {
		c.loading = make(map[string]int)
	}
	c.requests++
	request := c.requests
	c.loading[workflowID] = request

	fetcher := m.fetcher
	return func() tea.Msg {
		data, err := fetcher.GetRawMetadataWithOptions(context.Background(), workflowID, true)
		if err != nil {
			return expandedLoadedMsg{workflowID: workflowID, request: request, err: err}
		}
		wf, err := fetcher.ParseMetadata(data)
		if err != nil {
			return expandedLoadedMsg{workflowID: workflowID, request: request, err: err}
		}
		return expandedLoadedMsg{workflowID: workflowID, request: request, metadata: wf}
	}
}

// retryExpanded forgets a failed fetch, so the next request tries again.
// Opening a modal calls it: a failure should not stick for the whole session.
func (m *Model) retryExpanded(workflowID string) {
	delete(m.expanded.failed, workflowID)
}

// handleExpandedLoaded stores what came back, refines what is built from the
// loaded metadata and redraws the modal waiting for it, if still open.
func (m Model) handleExpandedLoaded(msg expandedLoadedMsg) (tea.Model, tea.Cmd) {
	c := &m.expanded
	// Async messages go to whichever debug screen is on top, so an answer this
	// screen is not waiting for was asked by another one and describes a run
	// this screen does not show. One from a fetch forgetExpandedFetches gave
	// up on is not waited for either, even when the same workflow has been
	// asked for again since: taken for the new request's answer, its failure
	// would stick while the real answer was dropped as unexpected.
	if msg.request == 0 || c.loading[msg.workflowID] != msg.request {
		return m, nil
	}
	delete(c.loading, msg.workflowID)
	var priceCmd tea.Cmd
	if msg.err != nil {
		if c.failed == nil {
			c.failed = make(map[string]string)
		}
		c.failed[msg.workflowID] = msg.err.Error()
		m.lastError = msg.err.Error()
	} else {
		if c.byID == nil {
			c.byID = make(map[string]*WorkflowMetadata)
		}
		c.byID[msg.workflowID] = msg.metadata
		m.refreshDependencies()
		m.updateDetailsContent()
		if m.metadata != nil && msg.workflowID == m.metadata.ID {
			// The subworkflows may have run on machines the root did not.
			priceCmd = m.requestPrices(msg.metadata)
			m.refreshListPrice()
		}
	}

	switch m.activeModal {
	case ModalCost:
		m.costViewport.SetContent(m.buildCostContent())
	case ModalGlobalTimeline:
		model, cmd := m.showTimeline()
		return model, tea.Batch(cmd, priceCmd)
	}
	return m, priceCmd
}

// resetExpanded drops the expanded metadata: it described the previous
// snapshot of a workflow being watched. A fetch in flight stays expected: its
// answer is about to come, and is no older than what was dropped.
func (m *Model) resetExpanded() {
	m.expanded = expandedCache{loading: m.expanded.loading, requests: m.expanded.requests}
}

// forgetExpandedFetches gives up on the fetches in flight: their answers went
// to the screen that covered this one, and waiting for them would leave the
// timeline and the cost breakdown loading forever. An open timeline asks again
// right away; anything else asks when it is next opened.
func (m *Model) forgetExpandedFetches() tea.Cmd {
	m.expanded.loading = nil
	return m.refreshTimeline()
}
