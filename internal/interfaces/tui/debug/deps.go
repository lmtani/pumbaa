package debug

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

// Task dependencies come from the run's data flow (workflow.DependencyGraph):
// an execution depends on another when it read a file the other wrote. The
// graph is as fine as what is loaded — a subworkflow nobody fetched yet is one
// opaque execution — and is rebuilt whenever that changes.

const (
	depListLimit = 8
	// depLongWait is a gap between an upstream's end and its consumer's start
	// worth flagging: queueing or VM provisioning rather than work.
	depLongWait = 5 * time.Minute
)

var (
	depMarkStyle = lipgloss.NewStyle().Foreground(common.InfoColor).Bold(true)
	depWaitStyle = lipgloss.NewStyle().Foreground(common.WarningColor)
)

// refreshDependencies rebuilds the graph from every workflow loaded anywhere,
// and the index from execution keys to tree nodes.
func (m *Model) refreshDependencies() {
	if m.metadata == nil {
		return
	}
	loaded := m.loadedWorkflows()
	m.deps = m.metadata.CalculateDependencies(func(c workflow.Call) *WorkflowMetadata {
		return loaded[c.SubWorkflowID]
	})
	m.depNodes = make(map[string]*TreeNode)
	if m.tree != nil {
		for _, n := range flattenTree(m.tree) {
			if k := treeNodeKey(n); k != "" {
				m.depNodes[k] = n
			}
		}
	}
}

// treeNodeKey is the execution key of a tree node, built from the calls on its
// path; "" for the root workflow and for a scatter's grouping node.
func treeNodeKey(node *TreeNode) string {
	if node == nil || node.CallData == nil {
		return ""
	}
	var calls []*workflow.Call
	for n := node; n != nil; n = n.Parent {
		if n.CallData != nil {
			calls = append(calls, n.CallData)
		}
	}
	key := ""
	for i := len(calls) - 1; i >= 0; i-- {
		key = workflow.ExecutionKey(key, calls[i].Name, calls[i].ShardIndex)
	}
	return key
}

// nodeForKey returns the tree node of an execution, or — when it sits inside a
// subworkflow the tree has not loaded — the deepest node containing it.
func (m Model) nodeForKey(key string) (node *TreeNode, exact bool) {
	for k := key; k != ""; {
		if n := m.depNodes[k]; n != nil {
			return n, k == key
		}
		i := strings.LastIndex(k, "/")
		if i < 0 {
			break
		}
		k = k[:i]
	}
	return nil, false
}

// selectionScopes returns the execution keys a node stands for: its own, or
// its shards' for a scatter. nil for the root workflow, which holds them all.
func selectionScopes(node *TreeNode) []string {
	if k := treeNodeKey(node); k != "" {
		return []string{k}
	}
	if node.Type == NodeTypeWorkflow {
		return nil
	}
	var out []string
	for _, c := range node.Children {
		if k := treeNodeKey(c); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// scopeSet answers whether a key lies within any of a selection's scopes in
// time that grows with the key's depth, not with the number of scopes: a
// scatter of thousands of shards is that many scopes, and every execution of
// the run is asked about.
type scopeSet map[string]bool

func newScopeSet(scopes []string) scopeSet {
	set := make(scopeSet, len(scopes))
	for _, s := range scopes {
		set[s] = true
	}
	return set
}

// holds reports whether key is one of the scopes or lies under one.
func (s scopeSet) holds(key string) bool {
	for k := key; k != ""; k = parentScope(k) {
		if s[k] {
			return true
		}
	}
	return false
}

// relationsOf returns the executions outside node that its executions read
// from (up) and that read from them (down).
func (m Model) relationsOf(node *TreeNode) (up, down map[string]bool) {
	scopes := selectionScopes(node)
	if m.deps == nil || len(scopes) == 0 {
		return nil, nil
	}
	within := newScopeSet(scopes)
	up, down = make(map[string]bool), make(map[string]bool)
	for key, e := range m.deps.Executions {
		if !within.holds(key) {
			continue
		}
		for _, u := range e.Upstream {
			if !within.holds(u) {
				up[u] = true
			}
		}
		for _, d := range e.Downstream {
			if !within.holds(d) {
				down[d] = true
			}
		}
	}
	return up, down
}

// depMark counts the selected node's relatives under a tree node.
type depMark struct{ up, down int }

// depMarkMemo keeps the marks last computed and what they were computed for.
// The tree is drawn on every frame, spinner ticks included, and the marks only
// change with the selection or the graph; walking the whole graph per frame
// froze the screen on a large scatter.
type depMarkMemo struct {
	selected *TreeNode
	graph    *workflow.DependencyGraph
	marks    map[*TreeNode]depMark
}

// dependencyMarks places the selected node's relatives in the tree: each one
// counts for its node and every ancestor, so a collapsed group still says it
// hides some. The selection and its ancestors carry none. The result is kept
// until the selection or the graph changes (a rebuilt tree comes with a
// rebuilt graph, see refreshDependencies).
func (m Model) dependencyMarks() map[*TreeNode]depMark {
	if m.cursor >= len(m.nodes) {
		return nil
	}
	selected := m.nodes[m.cursor]
	memo := m.depMarks
	if memo == nil {
		return m.computeDependencyMarks(selected)
	}
	if memo.selected != selected || memo.graph != m.deps {
		*memo = depMarkMemo{selected: selected, graph: m.deps, marks: m.computeDependencyMarks(selected)}
	}
	return memo.marks
}

func (m Model) computeDependencyMarks(selected *TreeNode) map[*TreeNode]depMark {
	up, down := m.relationsOf(selected)
	if len(up)+len(down) == 0 {
		return nil
	}
	marks := make(map[*TreeNode]depMark)
	place := func(keys map[string]bool, upstream bool) {
		for k := range keys {
			n, _ := m.nodeForKey(k)
			for ; n != nil; n = n.Parent {
				mk := marks[n]
				if upstream {
					mk.up++
				} else {
					mk.down++
				}
				marks[n] = mk
			}
		}
	}
	place(up, true)
	place(down, false)
	for n := selected; n != nil; n = n.Parent {
		delete(marks, n)
	}
	return marks
}

// dependencyBadge renders a node's mark: ↑ for what the selection read from,
// ↓ for what read from it, with a count when it stands for several.
func dependencyBadge(mk depMark) string {
	if mk.up+mk.down == 0 {
		return ""
	}
	badge := " "
	for _, part := range []struct {
		arrow string
		n     int
	}{{"↑", mk.up}, {"↓", mk.down}} {
		switch {
		case part.n == 1:
			badge += part.arrow
		case part.n > 1:
			badge += fmt.Sprintf("%s%d", part.arrow, part.n)
		}
	}
	return depMarkStyle.Render(badge)
}

// relativeLabel names an execution as seen from scope: the call path below
// what they share, task names only, "[n]" for shards.
func relativeLabel(key, scope string) string {
	ks := strings.Split(key, "/")
	var ss []string
	if scope != "" {
		ss = strings.Split(scope, "/")
	}
	i := 0
	for i < len(ks)-1 && i < len(ss) && ks[i] == ss[i] {
		i++
	}
	parts := make([]string, 0, len(ks)-i)
	for _, seg := range ks[i:] {
		parts = append(parts, shortSegment(seg))
	}
	return strings.Join(parts, " › ")
}

// shortSegment turns "Wf.Task[3]" into "Task[3]" and "Wf.Task[-1]" into "Task".
func shortSegment(seg string) string {
	name, shard := seg, ""
	if i := strings.LastIndex(seg, "["); i >= 0 {
		name, shard = seg[:i], seg[i:]
	}
	if shard == "[-1]" {
		shard = ""
	}
	return callTaskName(name) + shard
}

// parentScope is the key of the subworkflow execution enclosing key.
func parentScope(key string) string {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i]
	}
	return ""
}

func formatWait(d time.Duration) string {
	s := "+" + formatDurationCompact(d)
	if d >= depLongWait {
		return depWaitStyle.Render(s)
	}
	return mutedStyle.Render(s)
}

// renderDependencySection lists what an execution read from and what read
// from it. Empty when the node is not an execution of the graph (not started).
func (m Model) renderDependencySection(node *TreeNode) string {
	key := treeNodeKey(node)
	if m.deps == nil || key == "" {
		return ""
	}
	e := m.deps.Executions[key]
	if e == nil {
		return ""
	}
	scope := parentScope(key)
	labelW := 0
	for _, k := range append(append([]string{}, e.Upstream...), e.Downstream...) {
		labelW = max(labelW, lipgloss.Width(relativeLabel(k, scope)))
	}
	labelW = min(labelW, max(12, m.detailsWidth-34))

	var sb strings.Builder
	sb.WriteString("\n")
	sb.WriteString(titleStyle.Render("Dependencies") + "\n")

	if len(e.Upstream) == 0 {
		sb.WriteString(labelStyle.Render("Waited on: ") + mutedStyle.Render("workflow inputs only") + "\n")
	} else {
		sb.WriteString(labelStyle.Render("Waited on") + "\n")
		for i, k := range e.Upstream[:min(len(e.Upstream), depListLimit)] {
			up := m.deps.Executions[k]
			line := " " + depMarkStyle.Render("↑") + " " + valueStyle.Render(common.PadRight(relativeLabel(k, scope), labelW)) +
				"  " + mutedStyle.Render("ended "+m.deps.EndOf(up).Local().Format("15:04:05"))
			if i == 0 {
				// The wait is what this line is there to say and it comes
				// last, where a panel too narrow for the line cuts it: there
				// it goes on a line of its own, under the task.
				_, wait, _ := m.deps.Gating(key)
				note := labelStyle.Render("last to end · ") + mutedStyle.Render("started ") + formatWait(wait) + mutedStyle.Render(" after")
				if lipgloss.Width(line)+lipgloss.Width("  ← "+note) <= m.detailViewport.Width {
					line += "  " + labelStyle.Render("← ") + note
				} else {
					line += "\n   " + labelStyle.Render("└ ") + note
				}
			}
			sb.WriteString(line + "\n")
		}
		if n := len(e.Upstream) - depListLimit; n > 0 {
			sb.WriteString(mutedStyle.Render(fmt.Sprintf("   +%d more", n)) + "\n")
		}
	}

	if len(e.Downstream) == 0 {
		sb.WriteString(labelStyle.Render("Feeds: ") + mutedStyle.Render("no task read its outputs") + "\n")
	} else {
		sb.WriteString(labelStyle.Render("Feeds") + "\n")
		for _, k := range e.Downstream[:min(len(e.Downstream), depListLimit)] {
			down := m.deps.Executions[k]
			sb.WriteString(" " + depMarkStyle.Render("↓") + " " + valueStyle.Render(common.PadRight(relativeLabel(k, scope), labelW)) +
				"  " + mutedStyle.Render("started "+down.Call.Start.Local().Format("15:04:05")) + "\n")
		}
		if n := len(e.Downstream) - depListLimit; n > 0 {
			sb.WriteString(mutedStyle.Render(fmt.Sprintf("   +%d more", n)) + "\n")
		}
	}

	if e.Subworkflow {
		sb.WriteString(infoNoteStyle.Render("Its tasks are not loaded: enter loads them, for their own dependencies") + "\n")
	}
	if len(e.Upstream) > 0 {
		sb.WriteString(mutedStyle.Render("u: jump to what it waited for") + "\n")
	}
	return sb.String()
}

// criticalPathScope returns the scope a group node's critical path covers:
// "" for the root workflow, its key for a loaded subworkflow. ok is false for
// any other node.
func (m Model) criticalPathScope(node *TreeNode) (scope string, ok bool) {
	if m.deps == nil {
		return "", false
	}
	switch node.Type {
	case NodeTypeWorkflow:
		return "", true
	case NodeTypeSubWorkflow:
		key := treeNodeKey(node)
		if key == "" || m.deps.Executions[key] != nil {
			return "", false // unloaded: an execution, not a group
		}
		return key, true
	}
	return "", false
}

// renderCriticalPathSection shows the chain of executions that set when a
// workflow (or a loaded subworkflow) ended.
func (m Model) renderCriticalPathSection(node *TreeNode) string {
	scope, ok := m.criticalPathScope(node)
	if !ok {
		return ""
	}
	path := m.deps.CriticalPath(scope)
	if len(path) == 0 {
		return ""
	}

	var running, waiting time.Duration
	opaque := 0
	labelW := 0
	for _, s := range path {
		running += m.deps.EndOf(s.Execution).Sub(s.Execution.Call.Start)
		waiting += s.Wait
		if s.Execution.Subworkflow {
			opaque++
		}
		labelW = max(labelW, lipgloss.Width(relativeLabel(s.Execution.Key, scope)))
	}
	labelW = min(labelW, max(12, m.detailsWidth-24))

	var sb strings.Builder
	sb.WriteString("\n")
	sb.WriteString(titleStyle.Render("Critical path") + "\n")
	sb.WriteString(mutedStyle.Render(fmt.Sprintf("%s running · %s waiting between steps · %s",
		formatDurationCompact(running), formatDurationCompact(waiting), countLabel(len(path), "step", "steps"))) + "\n")
	for i, s := range path {
		e := s.Execution
		wait := strings.Repeat(" ", 7)
		if i > 0 {
			wait = common.PadLeft(formatWait(s.Wait), 7)
		}
		status := string(e.Call.Status)
		sb.WriteString(common.StatusStyle(status).Render(common.StatusIcon(status)) + " " +
			valueStyle.Render(common.PadRight(relativeLabel(e.Key, scope), labelW)) + " " + wait + "  " +
			common.PadLeft(formatDurationCompact(m.deps.EndOf(e).Sub(e.Call.Start)), 7) + "\n")
	}
	if opaque > 0 {
		sb.WriteString(infoNoteStyle.Render("The path runs through subworkflows not loaded yet: u follows it inside them") + "\n")
	}
	sb.WriteString(mutedStyle.Render("u: walk it back from the end · 4 then c: see it on the timeline") + "\n")
	return sb.String()
}

// depJump is a pending u: what to jump to, re-evaluated as subworkflows load
// — loading one refines the graph, so the target moves inside it.
type depJump struct {
	// from is the execution whose upstream to reach; when empty, the jump
	// goes to the execution that ended last within scopes (everything, for
	// the root workflow).
	from       string
	scopes     []string
	everything bool
	// waiting is the ID of the subworkflow run whose metadata the jump waits
	// for. Only that answer resumes it, and only that failure cancels it.
	waiting string
	// tried holds the subworkflow runs already loaded for this jump. One that
	// is still not in the tree after its own answer will not get there by
	// asking again.
	tried []string
	// status is the "Loading..." the jump left in the status bar, taken back
	// when the jump is dropped.
	status string
}

// jumpUpstream moves the cursor along the dependency graph: from an execution
// to the upstream it waited for; from a group (the workflow, a loaded
// subworkflow, a scatter) to the execution inside it that ended last. Pressed
// again and again, it walks the critical path back from the end.
func (m *Model) jumpUpstream() tea.Cmd {
	if m.deps == nil || m.cursor >= len(m.nodes) {
		return nil
	}
	node := m.nodes[m.cursor]
	key := treeNodeKey(node)
	if key != "" && m.deps.Executions[key] != nil {
		return m.followJump(depJump{from: key})
	}
	return m.followJump(depJump{scopes: selectionScopes(node), everything: node.Type == NodeTypeWorkflow})
}

// resolveJump returns where a jump lands with the graph as it is now, or a
// message saying why there is nowhere to go.
func (m Model) resolveJump(j depJump) (*workflow.Execution, string) {
	if j.from != "" {
		up, _, ok := m.deps.Gating(j.from)
		if !ok {
			return nil, relativeLabel(j.from, parentScope(j.from)) + " read only workflow inputs"
		}
		return up, ""
	}
	var latest *workflow.Execution
	if j.everything {
		latest = m.deps.LatestWithin("")
	}
	for _, s := range j.scopes {
		e := m.deps.LatestWithin(s)
		if e != nil && (latest == nil || m.deps.EndOf(e).After(m.deps.EndOf(latest))) {
			latest = e
		}
	}
	if latest == nil {
		return nil, "No dependency data here (not started yet?)"
	}
	return latest, ""
}

// followJump selects where j lands. When that is a subworkflow the tree has
// not loaded — or a task inside one — it is selected and loaded, and the jump
// is resolved again when it arrives (see resumeJump).
func (m *Model) followJump(j depJump) tea.Cmd {
	m.depJump = nil
	target, why := m.resolveJump(j)
	if target == nil {
		m.setStatusMessage(why)
		return getClearStatusCmd()
	}
	node, exact := m.nodeForKey(target.Key)
	if node == nil {
		m.setStatusMessage("That task is not in the tree")
		return getClearStatusCmd()
	}
	if !m.selectTreeNode(node) {
		m.setStatusMessage(node.Name + " is hidden by the active filter")
		return getClearStatusCmd()
	}
	if exact && !target.Subworkflow {
		return nil
	}
	if m.fetcher == nil || !isUnloadedSubWorkflow(node) {
		if !exact {
			m.setStatusMessage("The task is inside " + node.Name + ", which cannot be loaded here")
			return getClearStatusCmd()
		}
		return nil
	}
	if slices.Contains(j.tried, node.SubWorkflowID) {
		m.setStatusMessage("Could not load the tasks of " + node.Name)
		return getClearStatusCmd()
	}
	j.waiting = node.SubWorkflowID
	j.tried = append(slices.Clone(j.tried), node.SubWorkflowID)
	j.status = "Loading " + node.Name + "..."
	m.depJump = &j
	m.setStatusMessage(j.status)
	// nil when that fetch is already on its way: the jump waits for its answer.
	return m.loadSubWorkflow(node)
}

// resumeJump takes the pending jump up again once the subworkflow it was
// waiting for has answered. The answer of any other fetch leaves it alone.
func (m *Model) resumeJump(workflowID string) tea.Cmd {
	j := m.depJump
	if j == nil || workflowID == "" || j.waiting != workflowID {
		return nil
	}
	if m.dropAbandonedJump() {
		return nil
	}
	m.statusMessage = "" // the "Loading..." of the jump being resumed
	next := *j
	next.waiting = ""
	return m.followJump(next)
}

// dropAbandonedJump ends the pending jump once the user has moved on. The jump
// left the cursor on the subworkflow it is loading and lands when that
// arrives: with the cursor somewhere else by then, or a modal open over the
// tree, landing would take the selection from under the user — and from under
// the modal, which reads the selected task. The subworkflow still loads. It
// reports whether there was a jump to drop.
func (m *Model) dropAbandonedJump() bool {
	j := m.depJump
	if j == nil {
		return false
	}
	if node := m.selectedNode(); m.activeModal == ModalNone && node != nil && node.SubWorkflowID == j.waiting {
		return false
	}
	if m.statusMessage == j.status {
		m.statusMessage = ""
	}
	m.depJump = nil
	return true
}

// cancelJump drops the pending jump when the fetch it was waiting for failed.
func (m *Model) cancelJump(workflowID string) {
	if m.depJump != nil && m.depJump.waiting == workflowID {
		m.depJump = nil
	}
}

// loadSubWorkflow starts fetching a subworkflow's metadata into its tree node,
// unless that fetch is already on its way.
func (m *Model) loadSubWorkflow(node *TreeNode) tea.Cmd {
	if m.subLoading[node.SubWorkflowID] {
		return nil
	}
	cmd := m.fetchSubWorkflowMetadata(node)
	if cmd != nil {
		if m.subLoading == nil {
			m.subLoading = make(map[string]bool)
		}
		m.subLoading[node.SubWorkflowID] = true
	}
	return cmd
}

// subWorkflowNode finds the tree node a fetched subworkflow belongs to. The
// run's own ID decides when the answer carries it: it names one run whatever
// the tree looks like by the time the answer comes (a watch refresh rebuilds
// it), where a node ID only names a place in it.
func (m Model) subWorkflowNode(nodeID, workflowID string) *TreeNode {
	if m.tree == nil {
		return nil
	}
	if workflowID == "" {
		return m.findNodeByID(m.tree, nodeID)
	}
	for _, n := range flattenTree(m.tree) {
		if n.SubWorkflowID == workflowID {
			return n
		}
	}
	return nil
}

// forgetSubWorkflowFetches gives up on the subworkflow fetches in flight and
// on the jump waiting for one: their answers went to the screen that covered
// this one. Kept, the jump would move the cursor on some later, unrelated
// load, and the subworkflow could never be asked for again.
func (m *Model) forgetSubWorkflowFetches() {
	m.subLoading = nil
	m.depJump = nil
}

// selectTreeNode expands node's ancestors and moves the cursor to it. It
// returns false when the active search filter hides it.
func (m *Model) selectTreeNode(node *TreeNode) bool {
	for p := node.Parent; p != nil; p = p.Parent {
		p.Expanded = true
	}
	m.updateSearchFilter()
	for i, n := range m.nodes {
		if n == node {
			m.changeSelectedNode(i)
			return true
		}
	}
	return false
}

// criticalHighlight marks the timeline rows on a critical path: every
// execution on it and every subworkflow containing one.
type criticalHighlight struct {
	keys    map[string]bool
	running time.Duration
	waiting time.Duration
	steps   int
}

func (m Model) timelineCriticalPath() *criticalHighlight {
	if !m.timelineCritical || m.deps == nil {
		return nil
	}
	path := m.deps.CriticalPath(m.timelineKey)
	h := &criticalHighlight{keys: make(map[string]bool), steps: len(path)}
	for _, s := range path {
		h.running += m.deps.EndOf(s.Execution).Sub(s.Execution.Call.Start)
		h.waiting += s.Wait
		for k := s.Execution.Key; k != ""; k = parentScope(k) {
			h.keys[k] = true
		}
	}
	return h
}

func (h *criticalHighlight) holds(r *timelineRow) bool {
	for _, k := range r.keys {
		if h.keys[k] {
			return true
		}
	}
	return false
}
