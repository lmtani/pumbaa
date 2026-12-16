package debug

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/lmtani/pumbaa/internal/application/ports"
	workflowDomain "github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
	"github.com/lmtani/pumbaa/internal/interfaces/tui/debug/tree"
)

// Message types for async operations
type logLoadedMsg struct {
	content string
	title   string
	path    string
}

type logErrorMsg struct {
	err error
}

// subWorkflowLoadedMsg carries a subworkflow's metadata for its tree node.
// workflowID is the subworkflow run's own ID, which is what finds the node
// (see subWorkflowNode); nodeID alone is enough only where it is unique.
type subWorkflowLoadedMsg struct {
	nodeID     string
	workflowID string
	metadata   *WorkflowMetadata
}

type subWorkflowErrorMsg struct {
	nodeID     string
	workflowID string
	err        error
}

type clearStatusMsg struct{}

// costLoadedMsg carries Cromwell's own total for a workflow and what it could
// not price. It names the workflow: async messages go to whichever debug screen is on
// top, and another run's total and problems would set this one's header and
// start fetching its subworkflows. A failed fetch keeps what was known.
type costLoadedMsg struct {
	workflowID string
	cost       workflowDomain.ServerCost
	err        error
}

// runNoteLoadedMsg carries the local description of this run, empty when
// nothing was written about it.
type runNoteLoadedMsg struct {
	description string
}

type resourceAnalysisLoadedMsg struct {
	report *workflowDomain.EfficiencyReport
}

type resourceAnalysisErrorMsg struct {
	err error
}

type batchLogsLoadedMsg struct {
	entries []ports.BatchLogEntry
	jobID   string
}

type batchLogsErrorMsg struct {
	err error
}

// Update handles messages and updates the model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case clearStatusMsg:
		m.statusMessage = ""
		m.statusMessageExpires = time.Time{} // Reset expiration
		return m, nil

	case costLoadedMsg:
		if m.metadata == nil || msg.workflowID != m.metadata.ID || msg.err != nil {
			return m, nil
		}
		m.totalCost = msg.cost.Total
		m.costProblems = msg.cost.Problems
		if m.activeModal == ModalCost {
			m.costViewport.SetContent(m.buildCostContent())
		}
		return m, m.priceWhatCromwellCouldNot()

	case pricesLoadedMsg:
		return m.handlePricesLoaded(msg)

	case runNoteLoadedMsg:
		m.runNote = msg.description
		m.updateDetailsContent()
		return m, nil

	case watchTickMsg:
		if !m.watchActive || msg.workflowID != m.metadata.ID {
			return m, nil
		}
		if m.watchRefreshing {
			// Previous fetch still in flight; keep the ticker alive
			return m, watchTick(m.metadata.ID)
		}
		m.watchRefreshing = true
		return m, m.refreshWorkflowMetadata()

	case watchMetadataLoadedMsg:
		if msg.metadata.ID != m.metadata.ID {
			return m, nil
		}
		m.watchRefreshing = false
		if !m.watchActive {
			return m, nil
		}
		changes, cmds := m.applyRefreshedMetadata(msg.metadata)
		if msg.metadata.IsTerminal() {
			m.watchActive = false
			m.setStatusMessage(fmt.Sprintf("Workflow %s — watch stopped", msg.metadata.Status))
		} else {
			m.setStatusMessage(watchStatusMessage(changes))
			cmds = append(cmds, watchTick(m.metadata.ID))
		}
		cmds = append(cmds, getClearStatusCmd(), m.fetchTotalCost(), m.requestPrices(m.metadata))
		m.refreshListPrice()
		return m, tea.Batch(cmds...)

	case watchErrorMsg:
		if msg.workflowID != m.metadata.ID {
			return m, nil
		}
		m.watchRefreshing = false
		if !m.watchActive {
			return m, nil
		}
		m.lastError = msg.err.Error()
		m.setStatusMessage("Watch refresh failed: " + common.Truncate(msg.err.Error(), 60))
		return m, tea.Batch(watchTick(m.metadata.ID), getClearStatusCmd())

	case clipboardCopiedMsg:
		if msg.Success {
			m.setStatusMessage(fmt.Sprintf("✓ Copied %s!", msg.Context))
		} else {
			m.setStatusMessage(fmt.Sprintf("✗ Copy failed: %v", msg.Err))
		}
		return m, getClearStatusCmd()

	case resourceAnalysisLoadedMsg:
		m.isLoading = false
		m.loadingMessage = ""
		m.resourceReport = msg.report
		m.resourceError = ""
		m.viewMode = ViewModeMonitor

		// Cache the report in the current node
		if m.cursor < len(m.nodes) {
			node := m.nodes[m.cursor]
			if node.CallData != nil {
				node.CallData.EfficiencyReport = msg.report
			}
		}

		m.updateDetailsContent()
		return m, nil

	case resourceAnalysisErrorMsg:
		m.isLoading = false
		m.loadingMessage = ""
		m.lastError = msg.err.Error()
		m.resourceError = msg.err.Error()
		m.viewMode = ViewModeMonitor
		m.updateDetailsContent()
		return m, nil

	case spinner.TickMsg:
		m.loadingSpinner, cmd = m.loadingSpinner.Update(msg)
		return m, cmd

	case subWorkflowLoadedMsg:
		m.isLoading = false
		m.loadingMessage = ""
		delete(m.subLoading, msg.workflowID)
		var cmds []tea.Cmd
		// Find the node and add children. A node that already has them got
		// this answer before (two fetches crossed): adding them again would
		// list every task twice.
		node := m.subWorkflowNode(msg.nodeID, msg.workflowID)
		if node != nil && node.CallData != nil && node.CallData.SubWorkflowMetadata == nil && len(node.Children) == 0 {
			selected := m.selectedNode()
			node.CallData.SubWorkflowMetadata = msg.metadata
			// Rebuild children for this node
			tree.AddSubWorkflowChildren(node, msg.metadata, node.Depth+1)
			node.Expanded = true
			cmds = append(cmds, m.restoreWatchStateInSubtree(node)...)
			m.refreshDependencies() // before the details re-render below
			m.updateSearchFilter()
			m.keepSelection(selected)
			// Its tasks may have run on machines nothing loaded so far did;
			// nothing is asked when their prices are already here.
			cmds = append(cmds, m.requestPrices(msg.metadata))
		}
		cmds = append(cmds, m.resumeJump(msg.workflowID))
		if m.failureExpandActive {
			cmds = append(cmds, m.continueFailureExpansion())
		}
		return m, tea.Batch(cmds...)

	case subWorkflowErrorMsg:
		m.isLoading = false
		m.loadingMessage = ""
		delete(m.subLoading, msg.workflowID)
		m.cancelJump(msg.workflowID)
		m.lastError = msg.err.Error()
		m.setStatusMessage(fmt.Sprintf("Error loading subworkflow: %s", common.Truncate(msg.err.Error(), 60)))
		if m.failureExpandActive {
			return m, tea.Batch(getClearStatusCmd(), m.continueFailureExpansion())
		}
		return m, getClearStatusCmd()

	case logLoadedMsg:
		m.isLoading = false
		m.loadingMessage = ""
		m.logModalRawContent = msg.content                                         // Keep raw content for clipboard
		m.logModalContent = common.HighlightWithFilename(msg.content, msg.path, 0) // No width limit for highlighting
		m.logModalTitle = msg.title
		m.logModalError = ""
		m.logModalLoading = false
		m.activeModal = ModalLog
		m.logModalHScrollOffset = 0
		// Initialize the modal viewport with truncated content
		// Modal uses: width-6, minus border (2), minus padding (4) = width-12
		// Use width-14 for extra safety margin
		viewportWidth := m.width - 14
		m.logModalViewport = viewport.New(viewportWidth, m.height-10)
		truncatedContent := truncateLinesToWidth(m.logModalContent, viewportWidth)
		m.logModalViewport.SetContent(truncatedContent)
		return m, nil

	case logErrorMsg:
		m.isLoading = false
		m.loadingMessage = ""
		m.lastError = msg.err.Error()
		// Show error as temporary status message instead of opening modal
		errorMsg := msg.err.Error()
		// Simplify common error messages
		if strings.Contains(errorMsg, "404") || strings.Contains(errorMsg, "No such object") {
			errorMsg = "Log file not found in storage"
		} else if strings.Contains(errorMsg, "403") || strings.Contains(errorMsg, "Access Denied") {
			errorMsg = "Access denied to log file"
		} else if len(errorMsg) > 80 {
			// Truncate very long error messages
			errorMsg = common.Truncate(errorMsg, 80)
		}
		m.setStatusMessage("Error loading log: " + errorMsg)
		return m, getClearStatusCmd()

	case batchLogsLoadedMsg:
		m.isLoading = false
		m.loadingMessage = ""
		m.batchLogsError = ""
		m.batchLogsLoading = false
		m.batchLogsHScrollOffset = 0

		// Format entries for raw content (without ANSI colors)
		var rawSB strings.Builder
		for _, entry := range msg.entries {
			fmt.Fprintf(&rawSB, "[%s] [%s] %s\n",
				entry.Timestamp.Local().Format("2006-01-02 15:04:05"),
				entry.Severity,
				entry.Message)
		}

		// Keep raw content for clipboard (no colors)
		m.batchLogsRawContent = rawSB.String()

		// Apply syntax highlighting to content for display
		// The bioLogLexer will automatically color log levels (ERROR, WARNING, DEBUG, etc.)
		m.batchLogsContent = common.Highlight(m.batchLogsRawContent, common.ProfileLog, 0)

		m.activeModal = ModalBatchLogs

		// Initialize the modal viewport
		viewportWidth := m.width - 14
		m.batchLogsViewport = viewport.New(viewportWidth, m.height-10)
		scrolledContent := applyHorizontalScroll(m.batchLogsContent, m.batchLogsHScrollOffset, viewportWidth)
		truncatedContent := truncateLinesToWidth(scrolledContent, viewportWidth)
		m.batchLogsViewport.SetContent(truncatedContent)
		return m, nil

	case batchLogsErrorMsg:
		m.isLoading = false
		m.loadingMessage = ""
		m.lastError = msg.err.Error()
		errorMsg := msg.err.Error()

		// Simplify common error messages
		if strings.Contains(errorMsg, "invalid job name") {
			errorMsg = "Invalid Google Batch job ID (must be full resource name)"
		} else if strings.Contains(errorMsg, "no logs found") {
			errorMsg = "No logs found for this job"
		} else if strings.Contains(errorMsg, "unauthorized") {
			errorMsg = "Access denied: check GCP permissions"
		} else if len(errorMsg) > 80 {
			errorMsg = common.Truncate(errorMsg, 80)
		}

		m.setStatusMessage("Error loading batch logs: " + errorMsg)
		return m, getClearStatusCmd()

	case expandedLoadedMsg:
		return m.handleExpandedLoaded(msg)

	case lineageResolvedMsg:
		return m.handleLineageResolved(msg)

	case chatContextLoadedMsg:
		return m.handleChatContextLoaded(msg)

	case chatContextErrorMsg:
		m.isLoading = false
		m.loadingMessage = ""
		m.lastError = msg.err.Error()
		m.setStatusMessage(fmt.Sprintf("Failed to collect context: %v", msg.err))
		return m, getClearStatusCmd()

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.help.Width = m.width
		m.recalcPanelWidths()
		// Panel height minus the details title and its blank line
		m.detailViewport.Height = common.ContentPanelHeight(m.height) - 2
		cmd = m.resizeActiveModal()
		m.updateDetailsContent()

	case tea.KeyMsg:
		model, cmd := m.handleKeyMsg(msg)
		// Any key may have moved the cursor onto a cache hit: start
		// following its chain so the details panel can show it.
		next, ok := model.(Model)
		if !ok {
			return model, cmd
		}
		next.dropAbandonedJump()
		resolve := next.ensureSelectedLineage()
		return next, tea.Batch(cmd, resolve)
	}

	return m, cmd
}

// handleKeyMsg handles keyboard input.
func (m Model) handleKeyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if model, cmd, handled := m.handleActiveModalKeys(msg); handled {
		return model, cmd
	}

	if m.searchActive {
		return m.handleSearchKeys(msg)
	}

	return m.handleMainKeys(msg)
}

func (m Model) handleMainKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Help):
		if m.activeModal == ModalHelp {
			m.activeModal = ModalNone
		} else {
			m.openHelp()
		}

	case msg.String() == "/":
		m.searchActive = true

	case msg.Type == tea.KeyCtrlX:
		if m.searchQuery != "" {
			m.searchQuery = ""
			m.updateSearchFilter()
		}

	case key.Matches(msg, m.keys.Up):
		if m.focus == FocusTree {
			if m.cursor > 0 {
				m.changeSelectedNode(m.cursor - 1)
			}
		} else if m.viewMode == ViewModeLogs && m.focus == FocusDetails {
			if m.logCursor > 0 {
				m.logCursor--
				m.updateDetailsContent()
			}
		} else {
			m.detailViewport.ScrollUp(1)
		}

	case key.Matches(msg, m.keys.Down):
		if m.focus == FocusTree {
			if m.cursor < len(m.nodes)-1 {
				m.changeSelectedNode(m.cursor + 1)
			}
		} else if m.viewMode == ViewModeLogs && m.focus == FocusDetails {
			if m.logCursor < 3 { // 0 = stdout, 1 = stderr, 2 = monitoring, 3 = batch logs
				m.logCursor++
				m.updateDetailsContent()
			}
		} else {
			m.detailViewport.ScrollDown(1)
		}

	case key.Matches(msg, m.keys.Left):
		if m.focus == FocusTree && m.cursor < len(m.nodes) {
			node := m.nodes[m.cursor]
			if node.Expanded && len(node.Children) > 0 {
				node.Expanded = false
				m.updateSearchFilter()
			} else if node.Parent != nil {
				// Move to parent
				for i, n := range m.nodes {
					if n == node.Parent {
						m.changeSelectedNode(i)
						break
					}
				}
			} else {
				// Just collapsed, update view
				m.changeSelectedNode(m.cursor)
			}
		}

	case key.Matches(msg, m.keys.Right), key.Matches(msg, m.keys.Enter), key.Matches(msg, m.keys.Space):
		return m.handleExpandOrOpenLog()

	case key.Matches(msg, m.keys.Tab):
		if m.focus == FocusTree {
			m.focus = FocusDetails
		} else {
			m.focus = FocusTree
		}

	case key.Matches(msg, m.keys.Details):
		m.viewMode = ViewModeTree
		m.updateDetailsContent()

	case key.Matches(msg, m.keys.Escape):
		// If already in tree view there is nothing left to close here;
		// hand the decision (back vs quit) to the app model.
		if m.viewMode == ViewModeTree {
			return m, common.NavigateCmd(common.NavigateBackMsg{})
		}
		// Otherwise, return to tree view
		m.viewMode = ViewModeTree
		m.updateDetailsContent()

	case key.Matches(msg, m.keys.ExpandAll):
		m.expandAll(m.tree)
		m.updateSearchFilter()

	case key.Matches(msg, m.keys.CollapseAll):
		m.collapseAll(m.tree)
		m.updateSearchFilter()

	case key.Matches(msg, m.keys.ExpandFailures):
		return m, m.expandToFailures()

	case key.Matches(msg, m.keys.NextFailure):
		return m, m.jumpToFailure(true)

	case key.Matches(msg, m.keys.PrevFailure):
		return m, m.jumpToFailure(false)

	case key.Matches(msg, m.keys.Upstream):
		return m, m.jumpUpstream()

	case key.Matches(msg, m.keys.Watch):
		return m.toggleWatch()

	case key.Matches(msg, m.keys.FailureSummary):
		return m.openFailureSummary()

	case key.Matches(msg, m.keys.ErrorDetail):
		return m.openErrorModal()

	case key.Matches(msg, m.keys.Cost):
		return m.openCostModal()

	case key.Matches(msg, m.keys.NextMatch):
		if m.searchQuery != "" {
			m.jumpToSearchMatch(true)
		}

	case key.Matches(msg, m.keys.PrevMatch):
		if m.searchQuery != "" {
			m.jumpToSearchMatch(false)
		}

	case key.Matches(msg, m.keys.Home):
		m.changeSelectedNode(0)

	case key.Matches(msg, m.keys.End):
		m.changeSelectedNode(len(m.nodes) - 1)

	case key.Matches(msg, m.keys.PageUp):
		if m.focus == FocusTree {
			newCursor := m.cursor - 10
			if newCursor < 0 {
				newCursor = 0
			}
			m.changeSelectedNode(newCursor)
		} else {
			m.detailViewport.PageUp()
		}

	case key.Matches(msg, m.keys.PageDown):
		if m.focus == FocusTree {
			newCursor := m.cursor + 10
			if newCursor >= len(m.nodes) {
				newCursor = len(m.nodes) - 1
			}
			m.changeSelectedNode(newCursor)
		} else {
			m.detailViewport.PageDown()
		}

	case key.Matches(msg, m.keys.Copy):
		// Open the copy menu for the selected node (IDs, log paths, command, ...)
		return m.openCopyMenu()

	case key.Matches(msg, m.keys.SplitNarrow):
		m.adjustSplit(-5)

	case key.Matches(msg, m.keys.SplitWiden):
		m.adjustSplit(5)

	// Call-level quick actions (1-6)
	default:
		return m.handleQuickActions(msg)
	}

	return m, nil
}

// adjustSplit moves the tree/details split by delta percentage points,
// clamped so neither panel becomes unusable.
func (m *Model) adjustSplit(delta int) {
	if m.treeWidthPercent == 0 {
		m.treeWidthPercent = defaultTreeWidthPercent
	}
	m.treeWidthPercent = common.MaxInt(20, common.MinInt(70, m.treeWidthPercent+delta))
	m.recalcPanelWidths()
	m.updateDetailsContent()
}

// defaultTreeWidthPercent is the initial share of the width given to the tree panel.
const defaultTreeWidthPercent = 40

// recalcPanelWidths derives the tree/details panel widths from the current
// terminal width and split percentage.
func (m *Model) recalcPanelWidths() {
	if m.treeWidthPercent == 0 {
		m.treeWidthPercent = defaultTreeWidthPercent
	}
	m.treeWidth = m.width * m.treeWidthPercent / 100
	m.detailsWidth = m.width - m.treeWidth - 4
	m.detailViewport.Width = m.detailsWidth - 4
}

func (m Model) handleExpandOrOpenLog() (tea.Model, tea.Cmd) {
	// Handle opening log in logs view
	if m.viewMode == ViewModeLogs && m.focus == FocusDetails && m.cursor < len(m.nodes) {
		node := m.nodes[m.cursor]
		if node.CallData != nil {
			var logPath string
			switch m.logCursor {
			case 0:
				logPath = node.CallData.Stdout
			case 1:
				logPath = node.CallData.Stderr
			case 2:
				logPath = node.CallData.MonitoringLog
			case 3:
				if m.canShowBatchLogs(node) {
					m.isLoading = true
					m.loadingMessage = "Loading Google Batch logs..."
					m.loadingStartTime = time.Now()
					m.batchLogsLoading = true
					return m, m.loadBatchLogs(
						node.CallData.JobID,
						node.CallData.VMStartTime,
						node.CallData.VMEndTime,
					)
				}
				m.setStatusMessage("Google Batch logs not available")
				return m, getClearStatusCmd()
			}
			if logPath != "" {
				m.isLoading = true
				m.loadingMessage = "Loading log file..."
				m.loadingStartTime = time.Now()
				return m, tea.Batch(m.loadingSpinner.Tick, m.openLogFile(logPath))
			}
		}
	} else if m.focus == FocusTree && m.cursor < len(m.nodes) {
		node := m.nodes[m.cursor]
		// Check if this is a subworkflow that needs to fetch metadata
		if node.Type == NodeTypeSubWorkflow && len(node.Children) == 0 && node.SubWorkflowID != "" {
			if node.CallData != nil && node.CallData.SubWorkflowMetadata == nil {
				// Need to fetch subworkflow metadata
				if m.fetcher != nil {
					fetch := m.loadSubWorkflow(node)
					if fetch == nil {
						return m, nil // already on its way
					}
					m.isLoading = true
					m.loadingMessage = "Loading subworkflow metadata..."
					m.loadingStartTime = time.Now()
					return m, tea.Batch(m.loadingSpinner.Tick, fetch)
				} else {
					m.setStatusMessage("Cannot fetch subworkflow: no server connection (use --id flag)")
					return m, getClearStatusCmd()
				}
			}
		} else if len(node.Children) > 0 {
			node.Expanded = !node.Expanded
			m.updateSearchFilter()
			return m, nil
		}
		m.updateDetailsContent()
	}
	return m, nil
}

// handleQuickActions dispatches numeric quick actions through the shared
// quickAction table (see quick_actions.go), which also drives the footer.
func (m Model) handleQuickActions(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.cursor >= len(m.nodes) {
		return m, nil
	}

	node := m.nodes[m.cursor]
	pressed := msg.String()
	for _, action := range m.quickActionsFor(node) {
		if action.key == pressed || (action.alias != "" && action.alias == pressed) {
			return action.run(m, node)
		}
	}

	return m, nil
}

// setStatusMessage sets a temporary status message that clears after a delay
func (m *Model) setStatusMessage(message string) {
	m.statusMessage = message
	m.statusMessageExpires = time.Now().Add(3 * time.Second)
}

// getClearStatusCmd returns a command to clear the status after a delay
func getClearStatusCmd() tea.Cmd {
	return tea.Tick(3*time.Second, func(t time.Time) tea.Msg {
		return clearStatusMsg{}
	})
}
