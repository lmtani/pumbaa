package debug

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

// timelineLoadedMsg carries the fully expanded metadata of a workflow, fetched
// so the timeline can draw the subworkflows the tree has not loaded.
type timelineLoadedMsg struct {
	workflowID string
	metadata   *WorkflowMetadata
	err        error
}

const (
	timelineNameMinWidth = 16
	timelineNameMaxWidth = 48
	timelineBarMinWidth  = 20
	timelineDurWidth     = 7

	// timelineModalChrome is every line of the modal outside its content:
	// border and padding (4), title and its margin (2), the blank lines
	// around the content (2) and the footer (1).
	timelineModalChrome = 9
)

// openWorkflowTimeline opens the timeline of a workflow or subworkflow node.
// Subworkflows are drawn as groups of their own calls, however deep; when some
// of them have not been loaded, the expanded metadata is fetched in the
// background (one call) and swapped in, as the cost modal does.
func (m Model) openWorkflowTimeline(node *TreeNode) (tea.Model, tea.Cmd) {
	id, meta := m.timelineSubjectOf(node)
	m.activeModal = ModalGlobalTimeline
	m.timelineWorkflowID = id
	m.timelineSubject = meta
	m.timelineKey = ""
	if node.Type == NodeTypeSubWorkflow {
		m.timelineKey = treeNodeKey(node)
	}
	m.timelineTitle = node.Name
	if meta != nil && meta.Name != "" {
		m.timelineTitle = meta.Name
	}
	m.timelineError = ""
	m.timelineViewport = viewport.New(m.width-10, m.height-8)
	return m.showTimeline()
}

// timelineSubjectOf returns the ID of the workflow a node's timeline shows and
// its metadata when the tree already has it (nil for an unloaded subworkflow).
func (m Model) timelineSubjectOf(node *TreeNode) (string, *WorkflowMetadata) {
	if node.Type == NodeTypeSubWorkflow && node.CallData != nil {
		meta := node.CallData.SubWorkflowMetadata
		id := node.SubWorkflowID
		if id == "" && meta != nil {
			id = meta.ID
		}
		return id, meta
	}
	return m.metadata.ID, m.metadata
}

// showTimeline rebuilds the open timeline and, when subworkflows it needs are
// missing, starts fetching the expanded metadata.
func (m Model) showTimeline() (Model, tea.Cmd) {
	tl := m.timelineData()
	var cmd tea.Cmd
	if m.timelineNeedsFetch(tl) {
		m.timelineLoading = m.timelineWorkflowID
		cmd = m.fetchTimelineMetadata(m.timelineWorkflowID)
	}
	m.renderTimelineContent(tl)
	return m, cmd
}

// timelineData builds the timeline from the most complete metadata at hand,
// or returns nil when the workflow it shows is not loaded at all.
func (m Model) timelineData() *timeline {
	loaded := m.loadedWorkflows()
	subject := m.timelineSubject
	if wf := loaded[m.timelineWorkflowID]; wf != nil {
		subject = wf
	}
	if subject == nil {
		return nil
	}
	resolve := func(c workflow.Call) *WorkflowMetadata { return loaded[c.SubWorkflowID] }
	return buildTimeline(subject, m.timelineKey, resolve, m.timelineSort, time.Now())
}

// loadedWorkflows indexes by ID every workflow loaded anywhere: the root, the
// subworkflows the tree fetched on demand (they live on the tree's own copies
// of the calls, not in the root metadata) and the expanded metadata fetched
// for the timeline, which wins as the most complete.
func (m Model) loadedWorkflows() map[string]*WorkflowMetadata {
	loaded := make(map[string]*WorkflowMetadata)
	indexWorkflows(m.metadata, loaded)
	if m.tree != nil {
		for _, n := range flattenTree(m.tree) {
			if n.CallData != nil {
				indexWorkflows(n.CallData.SubWorkflowMetadata, loaded)
			}
		}
	}
	for _, wf := range m.timelineExpanded {
		indexWorkflows(wf, loaded)
	}
	return loaded
}

func (m Model) timelineNeedsFetch(tl *timeline) bool {
	if m.fetcher == nil || m.timelineWorkflowID == "" || m.timelineLoading != "" || m.timelineError != "" {
		return false
	}
	if _, fetched := m.timelineExpanded[m.timelineWorkflowID]; fetched {
		return false
	}
	return tl == nil || tl.pending > 0
}

func (m Model) fetchTimelineMetadata(workflowID string) tea.Cmd {
	fetcher := m.fetcher
	return func() tea.Msg {
		data, err := fetcher.GetRawMetadataWithOptions(context.Background(), workflowID, true)
		if err != nil {
			return timelineLoadedMsg{workflowID: workflowID, err: err}
		}
		wf, err := fetcher.ParseMetadata(data)
		if err != nil {
			return timelineLoadedMsg{workflowID: workflowID, err: err}
		}
		return timelineLoadedMsg{workflowID: workflowID, metadata: wf}
	}
}

func (m Model) handleTimelineLoaded(msg timelineLoadedMsg) (tea.Model, tea.Cmd) {
	// Async messages go to whichever debug screen is on top, so an answer this
	// screen is not waiting for was asked by another one (or by a fetch that
	// Reactivate gave up on): it describes a run this screen does not show.
	if msg.workflowID == "" || msg.workflowID != m.timelineLoading {
		return m, nil
	}
	m.timelineLoading = ""
	if msg.err != nil {
		m.lastError = msg.err.Error()
		if msg.workflowID == m.timelineWorkflowID {
			m.timelineError = msg.err.Error()
		}
	} else {
		if m.timelineExpanded == nil {
			m.timelineExpanded = make(map[string]*WorkflowMetadata)
		}
		m.timelineExpanded[msg.workflowID] = msg.metadata
		m.refreshDependencies() // the expanded metadata refines the graph too
		m.updateDetailsContent()
	}
	if m.activeModal != ModalGlobalTimeline {
		return m, nil
	}
	return m.showTimeline()
}

// refreshTimeline redraws the open timeline in place, fetching again whatever
// it lacks. It does nothing while the timeline is closed.
func (m *Model) refreshTimeline() tea.Cmd {
	if m.activeModal != ModalGlobalTimeline {
		return nil
	}
	next, cmd := m.showTimeline()
	*m = next
	return cmd
}

// forgetTimelineFetch gives up on the fetch in flight: its answer went to the
// screen that covered this one, and waiting for it would leave the timeline
// loading forever.
func (m *Model) forgetTimelineFetch() tea.Cmd {
	m.timelineLoading = ""
	return m.refreshTimeline()
}

// resetTimelineCache drops the expanded metadata fetched for the timeline: it
// described the previous snapshot of a workflow being watched.
func (m *Model) resetTimelineCache() {
	m.timelineExpanded = nil
	m.timelineError = ""
}

// renderTimelineContent lays the timeline out for the current modal size: a
// fixed header with the time axis, and the rows in the scrolling viewport.
func (m *Model) renderTimelineContent(tl *timeline) {
	width := m.width - 10
	header, body := renderTimeline(tl, width, m.timelineNote(tl), m.timelineCriticalPath())
	m.timelineHeader = header
	m.timelineViewport.Width = width
	m.timelineViewport.Height = max(1, m.height-timelineModalChrome-lipgloss.Height(header))
	m.timelineViewport.SetContent(body)
}

func (m Model) timelineNote(tl *timeline) string {
	switch {
	case m.timelineLoading != "" && m.timelineLoading == m.timelineWorkflowID:
		return infoNoteStyle.Render("⏳ Loading subworkflows...")
	case m.timelineError != "":
		// One line of it: an error can be a whole HTML page (a proxy's 504),
		// and the note sits in the fixed header, above the rows. The error
		// modal has the full text.
		reason, _, _ := strings.Cut(strings.TrimSpace(m.timelineError), "\n")
		return errorStyle.Render(common.TruncateWidth("Could not load subworkflows: "+strings.TrimSpace(reason), m.width-10))
	case tl != nil && tl.pending > 0:
		note := fmt.Sprintf("%d subworkflow run(s) not loaded", tl.pending)
		if m.fetcher == nil {
			note += " (offline: open the run with --id, or save its metadata with expandSubWorkflows=true)"
		}
		return infoNoteStyle.Render(note)
	}
	return ""
}

func (m Model) renderGlobalTimelineModal() string {
	order := "by start"
	if m.timelineSort == timelineByDuration {
		order = "longest first"
	}
	if m.timelineCritical {
		order += " · critical path"
	}
	// The viewport's height counts one line for the title and one for the
	// footer: neither may wrap, or the modal outgrows the terminal. The
	// workflow's name gives way first, then whatever still does not fit.
	width := m.timelineViewport.Width
	order = " · " + order
	name := common.TruncateWidth("Timeline: "+m.timelineTitle, max(width-lipgloss.Width(order), len("Timeline: ")+4))
	title := lipgloss.JoinVertical(lipgloss.Left,
		truncateLinesToWidth(lipgloss.JoinHorizontal(lipgloss.Top,
			titleStyle.UnsetMarginBottom().Render(name),
			mutedStyle.Render(order)), width),
		"")
	content := lipgloss.JoinVertical(lipgloss.Left,
		truncateLinesToWidth(m.timelineHeader, m.timelineViewport.Width),
		renderModalViewportContent(m.timelineViewport.View(), m.timelineViewport.Width, false, ""),
	)
	footer := m.modalFooterWithHints("↑↓ scroll", "PgUp/PgDn page", "s sort", "c critical path", "esc close")
	if m.statusMessage != "" && lipgloss.Width(footer) > width {
		// No room for both: the message is the news, the keys are not.
		footer = temporaryStatusStyle.Render(m.statusMessage)
	}
	footer = truncateLinesToWidth(footer, width)
	return m.renderStandardModal(title, content, footer)
}

func (m Model) handleGlobalTimelineModalKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "s" {
		if m.timelineSort == timelineByStart {
			m.timelineSort = timelineByDuration
		} else {
			m.timelineSort = timelineByStart
		}
		// Through showTimeline, not a bare redraw: a watch refresh drops the
		// fetched subworkflows, and this is where they are asked for again.
		next, cmd := m.showTimeline()
		next.timelineViewport.GotoTop()
		return next, cmd
	}
	if msg.String() == "c" {
		m.timelineCritical = !m.timelineCritical
		return m.showTimeline()
	}
	actions := viewportModalActions{
		onClose: func(m *Model) { m.activeModal = ModalNone },
		// The rows do not pan: the axis above them stays put, so a row moved
		// sideways would no longer sit under its own times.
		onLeft:  func(*Model) {},
		onRight: func(*Model) {},
	}
	cmd, handled := m.handleViewportModalKeys(msg, &m.timelineViewport, actions)
	if handled {
		return m, cmd
	}
	return m, nil
}

// timelineLayout holds the column widths shared by every line, so the bars of
// all levels line up under one time axis.
type timelineLayout struct {
	nameW, barW int
	clock       string // layout for the start→end column
	axisStart   time.Time
	span        time.Duration
}

func (l timelineLayout) clockWidth() int { return 2*len(l.clock) + 1 }

// barOffset is the display column where the bar's left border sits.
func (l timelineLayout) barOffset() int {
	return 2 + l.nameW + 2 + timelineDurWidth + 2 + l.clockWidth() + 1
}

// renderTimeline returns the fixed header (summary, legend, note, axis) and
// the scrolling body with one line per row.
func renderTimeline(tl *timeline, width int, note string, critical *criticalHighlight) (header, body string) {
	if tl == nil {
		if note == "" {
			note = mutedStyle.Render("Subworkflow not loaded")
		}
		return note, ""
	}

	var hb strings.Builder
	hb.WriteString(mutedStyle.Render(timelineSummary(tl, width)))
	hb.WriteString("\n")
	hb.WriteString(timelineLegend())
	if critical != nil {
		hb.WriteString("\n")
		hb.WriteString(timelineCriticalSummary(critical))
	}
	if note != "" {
		hb.WriteString("\n")
		hb.WriteString(note)
	}

	if len(tl.rows) == 0 {
		return hb.String(), mutedStyle.Render("No task timing information available")
	}

	l := newTimelineLayout(tl, width)
	labels, ruler := timelineAxis(l.axisStart, l.span, l.barW)
	pad := strings.Repeat(" ", l.barOffset())
	hb.WriteString("\n\n")
	hb.WriteString(pad)
	hb.WriteString(mutedStyle.Render(labels))
	hb.WriteString("\n")
	hb.WriteString(pad)
	hb.WriteString(mutedStyle.Render(ruler))

	var bb strings.Builder
	walkTimeline(tl.rows, 0, func(r *timelineRow, depth int) {
		bb.WriteString(l.line(r, depth, critical != nil && !critical.holds(r)))
		bb.WriteString("\n")
	})
	return hb.String(), strings.TrimSuffix(bb.String(), "\n")
}

func walkTimeline(rows []*timelineRow, depth int, visit func(*timelineRow, int)) {
	for _, r := range rows {
		visit(r, depth)
		walkTimeline(r.children, depth+1, visit)
	}
}

func newTimelineLayout(tl *timeline, width int) timelineLayout {
	l := timelineLayout{axisStart: tl.start, span: tl.end.Sub(tl.start), clock: "15:04"}
	if l.span < 2*time.Hour {
		l.clock = "15:04:05"
	}

	natural := 0
	walkTimeline(tl.rows, 0, func(r *timelineRow, depth int) {
		natural = max(natural, lipgloss.Width(rowLabel(r, depth)))
	})
	l.nameW = min(max(natural, timelineNameMinWidth), timelineNameMaxWidth)

	// The bar takes what is left; on a narrow screen the names give way first.
	l.barW = width - l.barOffset() - 2
	if l.barW < timelineBarMinWidth {
		l.nameW = max(timelineNameMinWidth, l.nameW-(timelineBarMinWidth-l.barW))
		l.barW = max(timelineBarMinWidth, width-l.barOffset()-2)
	}
	return l
}

// rowLabel is the indented name of a row with its markers: ×N for a scatter,
// ⟳N for retried attempts, ⇠ for call-cache hits.
func rowLabel(r *timelineRow, depth int) string {
	icon := common.IconTask
	if r.subworkflow {
		icon = common.IconSubworkflow
	}
	label := strings.Repeat("  ", depth) + icon + " " + r.name
	if r.instances > 1 {
		label += fmt.Sprintf(" ×%d", r.instances)
	}
	if r.retried > 0 {
		label += fmt.Sprintf(" ⟳%d", r.retried)
	}
	if r.cached {
		label += " " + common.IconCached
	}
	if r.pending > 0 {
		label += " (not loaded)"
	}
	return label
}

var (
	timelineGroupNameStyle = lipgloss.NewStyle().Bold(true).Foreground(textColor)
	timelineBgStyle        = lipgloss.NewStyle().Foreground(borderColor)
	timelineLostStyle      = lipgloss.NewStyle().Foreground(common.WarningColor)
	timelineGroupStyle     = lipgloss.NewStyle().Foreground(primaryColor)
	timelineDimStyle       = lipgloss.NewStyle().Foreground(borderColor)
)

// line renders one row; a dimmed row (off a highlighted critical path) is
// drawn entirely in the muted color so the path stands out.
func (l timelineLayout) line(r *timelineRow, depth int, dimmed bool) string {
	nameStyle := modalValueStyle
	if r.subworkflow {
		nameStyle = timelineGroupNameStyle
	}
	iconStyle := common.StatusStyle(r.status)
	durStyle := lipgloss.NewStyle()
	if dimmed {
		nameStyle, iconStyle, durStyle = timelineDimStyle, timelineDimStyle, timelineDimStyle
	}
	end := r.end.Format(l.clock)
	clock := r.start.Format(l.clock) + "→" + end

	var sb strings.Builder
	sb.WriteString(iconStyle.Render(common.StatusIcon(r.status)))
	sb.WriteString(" ")
	sb.WriteString(nameStyle.Render(common.PadRight(rowLabel(r, depth), l.nameW)))
	sb.WriteString("  ")
	sb.WriteString(durStyle.Render(common.PadLeft(formatDurationCompact(r.duration()), timelineDurWidth)))
	sb.WriteString("  ")
	sb.WriteString(mutedStyle.Render(clock))
	sb.WriteString(" ")
	sb.WriteString(mutedStyle.Render("│"))
	sb.WriteString(l.bar(r, dimmed))
	sb.WriteString(mutedStyle.Render("│"))
	return sb.String()
}

// Cell kinds of a bar, in painting precedence (higher wins).
const (
	cellIdle = iota
	cellLost
	cellRan
	cellGroup
)

// bar draws a row against the shared axis: █ where an attempt that counted
// ran, ▒ where only retried attempts did, ━ for a subworkflow's span.
func (l timelineLayout) bar(r *timelineRow, dimmed bool) string {
	cells := make([]int, l.barW)
	paint := func(start, end time.Time, kind int) {
		from, to := l.col(start), l.col(end)
		if to <= from {
			to = from + 1
		}
		from = min(from, l.barW-1)
		to = min(to, l.barW)
		for i := from; i < to; i++ {
			cells[i] = max(cells[i], kind)
		}
	}
	if r.subworkflow {
		paint(r.start, r.end, cellGroup)
	} else {
		for _, s := range r.spans {
			kind := cellRan
			if s.lost {
				kind = cellLost
			}
			paint(s.start, s.end, kind)
		}
	}

	var sb strings.Builder
	for i := 0; i < len(cells); {
		j := i
		for j < len(cells) && cells[j] == cells[i] {
			j++
		}
		if dimmed && cells[i] != cellIdle {
			sb.WriteString(timelineDimStyle.Render(strings.Repeat(cellGlyph(cells[i]), j-i)))
		} else {
			sb.WriteString(renderCells(cells[i], j-i, r.status))
		}
		i = j
	}
	return sb.String()
}

func renderCells(kind, n int, status string) string {
	glyphs := strings.Repeat(cellGlyph(kind), n)
	switch kind {
	case cellRan:
		return common.StatusStyle(status).Render(glyphs)
	case cellLost:
		return timelineLostStyle.Render(glyphs)
	case cellGroup:
		return timelineGroupStyle.Render(glyphs)
	default:
		return timelineBgStyle.Render(glyphs)
	}
}

func cellGlyph(kind int) string {
	switch kind {
	case cellRan:
		return "█"
	case cellLost:
		return "▒"
	case cellGroup:
		return "━"
	default:
		return "·"
	}
}

// timelineCriticalSummary is the header line of a highlighted critical path.
func timelineCriticalSummary(h *criticalHighlight) string {
	if h.steps == 0 {
		return mutedStyle.Render("Critical path: no dependency data")
	}
	return timelineGroupNameStyle.Render("Critical path: ") + mutedStyle.Render(fmt.Sprintf("%s running · %s waiting between steps · %s",
		formatDurationCompact(h.running), formatDurationCompact(h.waiting), countLabel(h.steps, "step", "steps")))
}

// col maps a time to a bar column; the end of the axis maps to barW.
func (l timelineLayout) col(t time.Time) int {
	if l.span <= 0 {
		return 0
	}
	c := int(float64(t.Sub(l.axisStart)) / float64(l.span) * float64(l.barW))
	return min(max(c, 0), l.barW)
}

// timelineSummary is the header's first line: the span of the run and what
// it is made of, dropping whole parts rather than cutting one on a narrow
// screen.
func timelineSummary(tl *timeline, width int) string {
	parts := []string{
		formatDurationCompact(tl.end.Sub(tl.start)),
		tl.start.Format("02 Jan 15:04") + " → " + tl.end.Format("02 Jan 15:04"),
	}
	if tl.subworkflows > 0 {
		parts = append(parts, countLabel(tl.subworkflows, "subworkflow run", "subworkflow runs"))
	}
	if tl.tasks > 0 || tl.pending == 0 {
		parts = append(parts, countLabel(tl.tasks, "task", "tasks"))
	}
	if tl.retried > 0 {
		parts = append(parts, countLabel(tl.retried, "retried attempt", "retried attempts"))
	}
	return common.FitParts(width, " · ", parts)
}

func timelineLegend() string {
	return common.SuccessStyle.Render("█") + mutedStyle.Render(" ran  ") +
		timelineLostStyle.Render("▒") + mutedStyle.Render(" retried attempt  ") +
		timelineGroupStyle.Render("━") + mutedStyle.Render(" subworkflow")
}

func countLabel(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// timelineTickSteps are the axis intervals tried, smallest first.
var timelineTickSteps = []time.Duration{
	time.Second, 5 * time.Second, 10 * time.Second, 15 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute,
	time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour,
	24 * time.Hour, 7 * 24 * time.Hour,
}

// firstTick is the first multiple of step at or after start, counted from
// midnight on the clock the labels are printed in (start's own zone), so ticks
// fall on round times whatever that zone's offset. time.Truncate counts from
// UTC instead: at -03:00 a day step would tick at 21:00 and midnight would
// never be labeled with its date, and at +05:30 every hourly tick would land
// on the half hour.
func firstTick(start time.Time, step time.Duration) time.Time {
	year, month, day := start.Date()
	midnight := time.Date(year, month, day, 0, 0, 0, 0, start.Location())
	t := midnight.Add(start.Sub(midnight).Truncate(step))
	if t.Before(start) {
		t = t.Add(step)
	}
	return t
}

// timelineAxis returns the clock labels and the ruler drawn over the bars:
// ticks on round times, at the smallest interval whose labels do not collide.
// A tick at midnight is labeled with the date, so a run crossing days reads
// unambiguously.
func timelineAxis(start time.Time, span time.Duration, width int) (labels, ruler string) {
	const labelGap = 3
	step := timelineTickSteps[len(timelineTickSteps)-1]
	for _, s := range timelineTickSteps {
		if span > 0 && float64(width)*float64(s)/float64(span) >= float64(len("02 Jan")+labelGap) {
			step = s
			break
		}
	}
	format := "15:04"
	switch {
	case step < time.Minute:
		format = "15:04:05"
	case step >= 24*time.Hour:
		format = "02 Jan"
	}

	rulerCells := []rune("┌" + strings.Repeat("─", width) + "┐")
	labelCells := []rune(strings.Repeat(" ", width+2))
	l := timelineLayout{axisStart: start, span: span, barW: width}
	nextFree := 0
	if span > 0 {
		for t := firstTick(start, step); !t.After(start.Add(span)); t = t.Add(step) {
			c := l.col(t)
			if c >= width {
				break
			}
			rulerCells[c+1] = '┬'
			label := t.Format(format)
			if format != "02 Jan" && t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
				label = t.Format("02 Jan")
			}
			pos := c + 1
			if pos >= nextFree && pos+len(label) <= len(labelCells) {
				copy(labelCells[pos:], []rune(label))
				nextFree = pos + len(label) + 1
			}
		}
	}
	return strings.TrimRight(string(labelCells), " "), string(rulerCells)
}

// formatDurationCompact formats duration in a compact human-readable form
func formatDurationCompact(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Hour {
		mins := int(d.Minutes())
		secs := int(d.Seconds()) % 60
		return fmt.Sprintf("%dm%ds", mins, secs)
	}
	hours := int(d.Hours())
	mins := int(d.Minutes()) % 60
	return fmt.Sprintf("%dh%dm", hours, mins)
}
