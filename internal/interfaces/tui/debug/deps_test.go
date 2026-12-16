package debug

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// ioCall is a finished call reading and writing the given paths.
func ioCall(name string, shard, start, end int, reads, writes []string) workflow.Call {
	c := timedCall(name, shard, 1, "Done", start, end)
	c.Inputs, c.Outputs = map[string]any{}, map[string]any{}
	for i, p := range reads {
		c.Inputs[string(rune('a'+i))] = p
	}
	for i, p := range writes {
		c.Outputs[string(rune('a'+i))] = p
	}
	return c
}

// depsFixture: Prep feeds a subworkflow (a two-shard Align, then Merge) whose
// result Report reads; Unrelated touches none of it. The root metadata does
// not carry the subworkflow; the fetcher serves it, and the expanded root.
//
// Critical path: Prep → Sub › Align[1] → Sub › Merge → Report.
func depsFixture() (*WorkflowMetadata, *fakeFetcher) {
	sub := &WorkflowMetadata{ID: "sub", Name: "Sub", Start: at(11), End: at(80), Calls: map[string][]workflow.Call{
		"Sub.Align": {
			ioCall("Sub.Align", 0, 12, 40, []string{"gs://run/prep/x"}, []string{"gs://run/sub/align-0/a"}),
			ioCall("Sub.Align", 1, 12, 60, []string{"gs://run/prep/x"}, []string{"gs://run/sub/align-1/a"}),
		},
		"Sub.Merge": {ioCall("Sub.Merge", -1, 61, 79, []string{"gs://run/sub/align-0/a", "gs://run/sub/align-1/a"}, []string{"gs://run/sub/merge/m"})},
	}}
	root := func(inline *WorkflowMetadata) *WorkflowMetadata {
		subCall := ioCall("Main.Sub", -1, 11, 80, []string{"gs://run/prep/x"}, []string{"gs://run/sub/merge/m"})
		subCall.SubWorkflowID = "sub"
		subCall.SubWorkflowMetadata = inline
		return &WorkflowMetadata{ID: "main", Name: "Main", Status: workflow.StatusSucceeded, Start: at(0), End: at(100),
			Calls: map[string][]workflow.Call{
				"Main.Prep":      {ioCall("Main.Prep", -1, 0, 10, []string{"gs://in/reads"}, []string{"gs://run/prep/x"})},
				"Main.Unrelated": {ioCall("Main.Unrelated", -1, 0, 5, []string{"gs://in/other"}, []string{"gs://run/unrel/u"})},
				"Main.Sub":       {subCall},
				"Main.Report":    {ioCall("Main.Report", -1, 81, 95, []string{"gs://run/sub/merge/m"}, nil)},
			}}
	}
	return root(nil), &fakeFetcher{expanded: map[string]*WorkflowMetadata{"sub": sub, "main": root(sub)}}
}

func depsModel(t *testing.T) (Model, *fakeFetcher) {
	t.Helper()
	wf, fetcher := depsFixture()
	return timelineTestModel(t, wf, fetcher, 160, 50), fetcher
}

// settle runs cmd and feeds what comes back into m, as the program would.
// Timers (status-bar clears) are dropped instead of waited for.
func settle(m Model, cmd tea.Cmd) Model {
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := runQuick(c).(type) {
		case nil, clearStatusMsg:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		default:
			updated, next := m.Update(msg)
			m = updated.(Model)
			queue = append(queue, next)
		}
	}
	return m
}

func pressKey(t *testing.T, m Model, k string) Model {
	t.Helper()
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	return settle(updated.(Model), cmd)
}

func treeNode(t *testing.T, m Model, name string) *TreeNode {
	t.Helper()
	for _, n := range flattenTree(m.tree) {
		if n.Name == name {
			return n
		}
	}
	t.Fatalf("no tree node %q", name)
	return nil
}

func selectNamed(t *testing.T, m *Model, name string) {
	t.Helper()
	if !m.selectTreeNode(treeNode(t, *m, name)) {
		t.Fatalf("could not select %q", name)
	}
}

// loadSub loads the subworkflow into the tree, as enter on it does.
func loadSub(t *testing.T, m Model) Model {
	t.Helper()
	return settle(m, m.fetchSubWorkflowMetadata(treeNode(t, m, "Sub")))
}

func TestTreeMarksTheSelectedTasksRelatives(t *testing.T) {
	m, _ := depsModel(t)

	if marks := m.dependencyMarks(); len(marks) != 0 {
		t.Errorf("the root holds everything: no marks expected, got %d", len(marks))
	}

	// Before the subworkflow loads, it is one opaque execution.
	selectNamed(t, &m, "Report")
	if mk := m.dependencyMarks()[treeNode(t, m, "Sub")]; mk.up != 1 || mk.down != 0 {
		t.Errorf("Sub mark = %+v, want the one Report read from", mk)
	}
	if _, marked := m.dependencyMarks()[treeNode(t, m, "Unrelated")]; marked {
		t.Error("Unrelated has nothing to do with Report")
	}

	// Loaded, the marks reach the calls inside it, and a collapsed scatter
	// counts the shards it hides.
	m = loadSub(t, m)
	selectNamed(t, &m, "Prep")
	marks := m.dependencyMarks()
	if mk := marks[treeNode(t, m, "Align")]; mk.down != 2 {
		t.Errorf("Align mark = %+v, want both shards downstream", mk)
	}
	if !strings.Contains(m.renderTree(), "Align ↓2") {
		t.Errorf("the collapsed scatter should read ↓2:\n%s", m.renderTree())
	}
	if _, marked := marks[treeNode(t, m, "Prep")]; marked {
		t.Error("the selection itself carries no mark")
	}
}

func TestDependencySectionListsWhatATaskWaitedOnAndFeeds(t *testing.T) {
	m, _ := depsModel(t)
	m = loadSub(t, m)
	selectNamed(t, &m, "Merge")

	section := m.renderDependencySection(m.selectedNode())

	for _, want := range []string{"Waited on", "Align[1]", "last to end", "Align[0]", "Feeds", "Report", "u: jump"} {
		if !strings.Contains(section, want) {
			t.Errorf("section lacks %q:\n%s", want, section)
		}
	}
	if strings.Index(section, "Align[1]") > strings.Index(section, "Align[0]") {
		t.Errorf("the shard that ended last comes first:\n%s", section)
	}

	selectNamed(t, &m, "Prep")
	if section := m.renderDependencySection(m.selectedNode()); !strings.Contains(section, "workflow inputs only") {
		t.Errorf("Prep read only workflow inputs:\n%s", section)
	}
}

// u from the root goes to where the run ended, then walks the critical path
// back, loading the subworkflow the path runs through on the way.
func TestUpWalksTheCriticalPathLoadingSubworkflows(t *testing.T) {
	m, fetcher := depsModel(t)

	var walk []string
	for range 5 {
		m = pressKey(t, m, "u")
		walk = append(walk, m.selectedNode().Name)
	}

	want := "Report Merge Align [shard 1] Prep Prep"
	if strings.Join(walk, " ") != want {
		t.Errorf("walk = %v, want %s", walk, want)
	}
	if len(fetcher.fetches) != 1 || !strings.HasPrefix(fetcher.fetches[0], "sub ") {
		t.Errorf("fetches = %v, want the subworkflow loaded once on the way", fetcher.fetches)
	}
	if !strings.Contains(m.statusMessage, "only workflow inputs") {
		t.Errorf("at the start of the path u should say so, status = %q", m.statusMessage)
	}
}

func TestCriticalPathSectionOnTheRoot(t *testing.T) {
	m, _ := depsModel(t)

	coarse := m.renderCriticalPathSection(m.tree)
	if !strings.Contains(coarse, "not loaded yet") {
		t.Errorf("before loading, the path runs through the opaque subworkflow:\n%s", coarse)
	}

	m = loadSub(t, m)
	section := m.renderCriticalPathSection(m.tree)
	order := []string{"Prep", "Sub › Align[1]", "Sub › Merge", "Report"}
	last := -1
	for _, step := range order {
		i := strings.Index(section, step)
		if i <= last {
			t.Fatalf("steps out of order or missing (%q):\n%s", step, section)
		}
		last = i
	}
	if strings.Contains(section, "Unrelated") || strings.Contains(section, "Align[0]") {
		t.Errorf("only the chain that set the end belongs on the path:\n%s", section)
	}
	if !strings.Contains(section, "4 steps") {
		t.Errorf("summary should count the steps:\n%s", section)
	}
}

func TestTimelineHighlightsTheCriticalPath(t *testing.T) {
	m, _ := depsModel(t)
	m, cmd := openTimeline(t, m, m.tree)
	m = settle(m, cmd) // the expanded fetch refines the graph too

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	m = updated.(Model)

	h := m.timelineCriticalPath()
	if h == nil || h.steps != 4 {
		t.Fatalf("highlight = %+v, want the 4-step path", h)
	}
	held := map[string]bool{}
	walkTimeline(m.timelineData().rows, 0, func(r *timelineRow, _ int) { held[r.name] = h.holds(r) })
	for name, want := range map[string]bool{"Prep": true, "Sub": true, "Align": true, "Merge": true, "Report": true, "Unrelated": false} {
		if held[name] != want {
			t.Errorf("%s on the path = %v, want %v", name, held[name], want)
		}
	}
	if !strings.Contains(m.View(), "critical path") {
		t.Error("the title should say the path is highlighted")
	}
}

func TestWatchRefreshRebuildsTheDependencies(t *testing.T) {
	m, _ := depsModel(t)
	refreshed, _ := depsFixture()
	refreshed.Calls["Main.Unrelated"][0].Inputs["z"] = "gs://run/prep/x"

	m.applyRefreshedMetadata(refreshed)

	e := m.deps.Executions["Main.Unrelated[-1]"]
	if e == nil || len(e.Upstream) != 1 || e.Upstream[0] != "Main.Prep[-1]" {
		t.Errorf("after the refresh Unrelated reads Prep's output, got %+v", e)
	}
	if m.depNodes["Main.Unrelated[-1]"] == nil || m.depNodes["Main.Unrelated[-1]"] != treeNode(t, m, "Unrelated") {
		t.Error("the key index should point at the rebuilt tree")
	}
}

func TestRelativeLabel(t *testing.T) {
	cases := []struct{ key, scope, want string }{
		{"Main.Sub[-1]/Sub.Align[3]", "Main.Sub[-1]", "Align[3]"},
		{"Main.Sub[-1]/Sub.Align[3]", "", "Sub › Align[3]"},
		{"Main.Report[-1]", "Main.Sub[-1]", "Report"},
		{"Main.Other[2]/O.Task[-1]", "Main.Sub[-1]", "Other[2] › Task"},
	}
	for _, c := range cases {
		if got := relativeLabel(c.key, c.scope); got != c.want {
			t.Errorf("relativeLabel(%q, %q) = %q, want %q", c.key, c.scope, got, c.want)
		}
	}
}

// nestedFixture: a two-shard scatter of Sub, each run of which calls the
// subworkflow Inner, whose one task Work feeds Final. Nothing below the root
// is inline: the fetcher serves each run by its own ID. Shard 1 ends last.
func nestedFixture() (*WorkflowMetadata, *fakeFetcher) {
	served := map[string]*WorkflowMetadata{}
	var subCalls []workflow.Call
	var results []string
	for i := range 2 {
		result := fmt.Sprintf("gs://run/inner-%d/w", i)
		end := 40 + 20*i
		inner := &WorkflowMetadata{ID: fmt.Sprintf("inner%d", i), Name: "Inner", Start: at(12), End: at(end),
			Calls: map[string][]workflow.Call{
				"Inner.Work": {ioCall("Inner.Work", -1, 12, end, []string{"gs://run/prep/x"}, []string{result})},
			}}
		innerCall := ioCall("Sub.Inner", -1, 12, end, []string{"gs://run/prep/x"}, []string{result})
		innerCall.SubWorkflowID = inner.ID
		sub := &WorkflowMetadata{ID: fmt.Sprintf("sub%d", i), Name: "Sub", Start: at(11), End: at(end),
			Calls: map[string][]workflow.Call{"Sub.Inner": {innerCall}}}
		subCall := ioCall("Main.Sub", i, 11, end, []string{"gs://run/prep/x"}, []string{result})
		subCall.SubWorkflowID = sub.ID
		subCalls = append(subCalls, subCall)
		results = append(results, result)
		served[inner.ID], served[sub.ID] = inner, sub
	}
	root := &WorkflowMetadata{ID: "main", Name: "Main", Status: workflow.StatusSucceeded, Start: at(0), End: at(100),
		Calls: map[string][]workflow.Call{
			"Main.Prep":  {ioCall("Main.Prep", -1, 0, 10, []string{"gs://in/reads"}, []string{"gs://run/prep/x"})},
			"Main.Sub":   subCalls,
			"Main.Final": {ioCall("Main.Final", -1, 61, 95, results, nil)},
		}}
	return root, &fakeFetcher{expanded: served}
}

// nodeOfRun is the tree node of a subworkflow run.
func nodeOfRun(t *testing.T, m Model, workflowID string) *TreeNode {
	t.Helper()
	for _, n := range flattenTree(m.tree) {
		if n.SubWorkflowID == workflowID {
			return n
		}
	}
	t.Fatalf("no tree node for subworkflow run %q", workflowID)
	return nil
}

// settleWithin is settle with a bound, for flows that used to never end.
func settleWithin(t *testing.T, m Model, cmd tea.Cmd, limit int) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for handled := 0; len(queue) > 0; {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := runQuick(c).(type) {
		case nil, clearStatusMsg:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		default:
			if handled++; handled > limit {
				t.Fatalf("still producing messages after %d: a loop", limit)
			}
			updated, next := m.Update(msg)
			m = updated.(Model)
			queue = append(queue, next)
		}
	}
	return m
}

func countFetches(f *fakeFetcher, workflowID string) int {
	n := 0
	for _, fetch := range f.fetches {
		if strings.HasPrefix(fetch, workflowID+" ") {
			n++
		}
	}
	return n
}

func taskList(node *TreeNode) string {
	var names []string
	for _, c := range node.Children {
		names = append(names, c.Name)
	}
	return strings.Join(names, " ")
}

// A call's name repeats in every shard of an enclosing scatter. Filed by name,
// the answer for the Inner of shard 1 went to shard 0's node once that one was
// in the tree; shard 1's stayed unloaded and u fetched it again, forever.
func TestUpLoadsASubworkflowNestedInALaterShard(t *testing.T) {
	root, fetcher := nestedFixture()
	m := timelineTestModel(t, root, fetcher, 160, 50)
	m = settle(m, m.fetchSubWorkflowMetadata(nodeOfRun(t, m, "sub0"))) // shard 0 is open, down to its Inner
	selectNamed(t, &m, "Final")

	m = settleWithin(t, m, m.jumpUpstream(), 10)

	if got := m.nodes[m.cursor]; got.Name != "Work" || got.Parent != nodeOfRun(t, m, "inner1") {
		t.Errorf("u should land on Work inside shard 1's Inner, got %q under %q", got.Name, got.Parent.Name)
	}
	if n := countFetches(fetcher, "inner1"); n != 1 {
		t.Errorf("inner1 fetched %d times, want once: %v", n, fetcher.fetches)
	}
	if other := nodeOfRun(t, m, "inner0"); len(other.Children) != 0 {
		t.Errorf("shard 0's Inner was not asked for and should not have been filled: %s", taskList(other))
	}
	if m.depJump != nil {
		t.Error("the jump is over")
	}
}

func TestUpGivesUpOnASubworkflowThatDidNotLoad(t *testing.T) {
	m, fetcher := depsModel(t)
	selectNamed(t, &m, "Report")

	// Its own answer came and Sub is still not in the tree.
	cmd := m.followJump(depJump{from: "Main.Report[-1]", tried: []string{"sub"}})

	if len(fetcher.fetches) != 0 || m.depJump != nil {
		t.Errorf("asking again will not help: fetches = %v, pending = %v", fetcher.fetches, m.depJump != nil)
	}
	if cmd == nil || !strings.Contains(m.statusMessage, "Could not load") {
		t.Errorf("the status should say the jump gave up, got %q", m.statusMessage)
	}
}

// Once the timeline has fetched the expanded metadata the graph knows a
// subworkflow the tree has not loaded: u lands on its node and loads it, and a
// second u, from that node, wanted it loaded too.
func TestUpTwiceFetchesTheSubworkflowOnce(t *testing.T) {
	m, fetcher := depsModel(t)
	m, cmd := openTimeline(t, m, m.tree)
	m = settle(m, cmd)
	m.activeModal = ModalNone
	selectNamed(t, &m, "Report")

	first := m.jumpUpstream()
	second := m.jumpUpstream()
	m = settleWithin(t, m, tea.Batch(first, second), 10)

	if n := countFetches(fetcher, "sub"); n != 1 {
		t.Errorf("sub fetched %d times, want once: %v", n, fetcher.fetches)
	}
	if got := taskList(treeNode(t, m, "Sub")); got != "Align Merge" {
		t.Errorf("Sub's tasks = %q, want each one once", got)
	}
	if got := m.nodes[m.cursor].Name; got != "Merge" {
		t.Errorf("the pending u should have gone on to Merge, the last to end in Sub, got %q", got)
	}
}

// Two fetches of one subworkflow can still cross (enter, then u, or a watch
// refresh restoring it): the second answer must not list its tasks again.
func TestASecondAnswerDoesNotDuplicateTheSubworkflowsTasks(t *testing.T) {
	m, _ := depsModel(t)
	sub := treeNode(t, m, "Sub")
	first, second := m.fetchSubWorkflowMetadata(sub), m.fetchSubWorkflowMetadata(sub)

	m = settle(m, tea.Batch(first, second))

	if got := taskList(treeNode(t, m, "Sub")); got != "Align Merge" {
		t.Errorf("Sub's tasks = %q, want each one once", got)
	}
}

// The pending jump used to be resumed by any subworkflow that loaded and
// cancelled by any that failed.
func TestPendingJumpAnswersOnlyToItsOwnSubworkflow(t *testing.T) {
	root, fetcher := nestedFixture()
	m := timelineTestModel(t, root, fetcher, 160, 50)
	selectNamed(t, &m, "Final")
	own := m.jumpUpstream() // waits for sub1, the shard that ended last
	if m.depJump == nil || m.depJump.waiting != "sub1" {
		t.Fatalf("the jump should be waiting for sub1, got %+v", m.depJump)
	}

	// Another subworkflow loads, another fails: none of the jump's business.
	other := nodeOfRun(t, m, "sub0")
	updated, _ := m.Update(subWorkflowLoadedMsg{nodeID: other.ID, workflowID: "sub0", metadata: fetcher.expanded["sub0"]})
	m = updated.(Model)
	updated, _ = m.Update(subWorkflowErrorMsg{nodeID: "x", workflowID: "inner0", err: fmt.Errorf("boom")})
	m = updated.(Model)
	if got := m.nodes[m.cursor]; got != nodeOfRun(t, m, "sub1") {
		t.Errorf("an unrelated load moved the cursor to %q", got.Name)
	}
	if m.depJump == nil {
		t.Fatal("an unrelated load or failure should leave the jump pending")
	}

	// Its own answer resumes it.
	m = settleWithin(t, m, own, 10)
	if got := m.nodes[m.cursor]; got.Name != "Work" || m.depJump != nil {
		t.Errorf("its own answer should take the jump to Work, got %q (pending %v)", got.Name, m.depJump != nil)
	}
}

// A pending jump used to land whatever the user had done since: the answer
// moved the cursor away from the task they had gone to, and under a modal
// opened on it — which then named one task and listed another's values.
func TestPendingJumpIsDroppedOnceTheUserMovesOn(t *testing.T) {
	pending := func(t *testing.T) (Model, tea.Cmd) {
		t.Helper()
		m, _ := depsModel(t)
		selectNamed(t, &m, "Report")
		answer := m.jumpUpstream()
		if m.depJump == nil || m.statusMessage != "Loading Sub..." {
			t.Fatalf("u on Report should be waiting for Sub, got %+v, status %q", m.depJump, m.statusMessage)
		}
		return m, answer
	}

	t.Run("a key that moves the cursor", func(t *testing.T) {
		m, answer := pending(t)
		m = pressKey(t, m, "k") // up, off the subworkflow being loaded
		moved := m.nodes[m.cursor]
		if m.depJump != nil || m.statusMessage != "" {
			t.Errorf("the jump should be over as soon as the cursor leaves: pending %v, status %q", m.depJump != nil, m.statusMessage)
		}

		m = settleWithin(t, m, answer, 10)
		if got := m.nodes[m.cursor]; got != moved {
			t.Errorf("the answer moved the cursor from %q to %q", moved.Name, got.Name)
		}
		if got := taskList(treeNode(t, m, "Sub")); got != "Align Merge" {
			t.Errorf("the subworkflow still loads into the tree, got %q", got)
		}
	})

	t.Run("a modal opened on another task", func(t *testing.T) {
		m, answer := pending(t)
		selectNamed(t, &m, "Prep")
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
		m = updated.(Model)
		if m.activeModal != ModalCallInputs || m.depJump != nil {
			t.Fatalf("1 on Prep should open its inputs and end the jump: modal %v, pending %v", m.activeModal, m.depJump != nil)
		}

		m = settleWithin(t, m, answer, 10)
		view := m.View()
		if got := m.nodes[m.cursor].Name; got != "Prep" || !strings.Contains(view, "Inputs: Prep") || !strings.Contains(view, "gs://in/reads") {
			t.Errorf("the modal should still be Prep's, cursor on %q:\n%s", got, view)
		}
	})

	t.Run("a modal opened on the subworkflow itself", func(t *testing.T) {
		m, answer := pending(t)
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
		m = updated.(Model)
		if m.activeModal != ModalInputs || m.depJump != nil {
			t.Fatalf("1 on Sub should open its inputs and end the jump: modal %v, pending %v", m.activeModal, m.depJump != nil)
		}

		m = settleWithin(t, m, answer, 10)
		if got := m.nodes[m.cursor].Name; got != "Sub" {
			t.Errorf("the answer moved the cursor under the open modal, to %q", got)
		}
	})

	// The cursor can leave without a key: nothing told the jump, so it finds
	// out when its answer comes.
	t.Run("found out when the answer comes", func(t *testing.T) {
		m, answer := pending(t)
		selectNamed(t, &m, "Prep")

		m = settleWithin(t, m, answer, 10)
		if got := m.nodes[m.cursor].Name; got != "Prep" || m.depJump != nil || m.statusMessage != "" {
			t.Errorf("the answer should leave the cursor on Prep, got %q (pending %v, status %q)", got, m.depJump != nil, m.statusMessage)
		}
	})

	t.Run("a key that leaves the cursor where it is", func(t *testing.T) {
		m, answer := pending(t)
		m = pressKey(t, m, ">") // widens the tree panel
		if m.depJump == nil {
			t.Fatal("the user is still on the subworkflow: the jump should stay pending")
		}

		m = settleWithin(t, m, answer, 10)
		if got := m.nodes[m.cursor].Name; got != "Merge" {
			t.Errorf("the pending u should have gone on to Merge, got %q", got)
		}
	})
}

// The cursor is a row number: a subworkflow that loaded above it pushed the
// selection onto whatever row slid into its place.
func TestLoadingASubworkflowKeepsTheSelection(t *testing.T) {
	for _, name := range []string{"Prep", "Sub", "Report"} {
		m, _ := depsModel(t)
		selectNamed(t, &m, name)

		m = loadSub(t, m)

		if got := m.nodes[m.cursor].Name; got != name {
			t.Errorf("with %s selected, loading Sub moved the selection to %q", name, got)
		}
		if name == "Report" && !strings.Contains(m.detailViewport.View(), "Report") {
			t.Errorf("the details should still be Report's:\n%s", m.detailViewport.View())
		}
	}
}

// The wait is what the first line is there to say, and it comes last: at 100
// columns the panel cut it off, at 110 half of it.
func TestWaitedOnShowsTheWaitOnANarrowPanel(t *testing.T) {
	for _, width := range []int{80, 100, 110, 120, 160} {
		wf, fetcher := depsFixture()
		m := timelineTestModel(t, wf, fetcher, width, 50)
		m = loadSub(t, m)
		selectNamed(t, &m, "Merge")

		view := m.View()
		if !strings.Contains(view, "last to end · started +1m0s after") {
			t.Errorf("at %d columns the wait is cut:\n%s", width, view)
		}
		if h, w := lipgloss.Height(view), lipgloss.Width(view); h != 50 || w > width {
			t.Errorf("at %d columns the view is %dx%d", width, w, h)
		}
	}

	// With room for it, the wait stays on the line of the task it is about.
	m, _ := depsModel(t)
	m = loadSub(t, m)
	selectNamed(t, &m, "Merge")
	for _, line := range strings.Split(m.renderDependencySection(m.selectedNode()), "\n") {
		if strings.Contains(line, "Align[1]") && !strings.Contains(line, "+1m0s") {
			t.Errorf("at 160 columns the wait should follow the time: %q", line)
		}
	}
}

func TestPendingJumpIsCancelledByItsOwnFailure(t *testing.T) {
	root, fetcher := nestedFixture()
	delete(fetcher.expanded, "sub1") // its fetch fails
	m := timelineTestModel(t, root, fetcher, 160, 50)
	selectNamed(t, &m, "Final")

	m = settleWithin(t, m, m.jumpUpstream(), 10)

	if m.depJump != nil {
		t.Error("the jump's own fetch failed: nothing left to wait for")
	}
	if m.subLoading["sub1"] {
		t.Error("the failed fetch is over and should be free to be tried again")
	}
}

// The answer to a fetch goes to the debug screen on top. A jump left pending
// by a screen parked meanwhile would fire on some later, unrelated load.
func TestParkingTheScreenDropsThePendingJump(t *testing.T) {
	root, fetcher := nestedFixture()
	m := timelineTestModel(t, root, fetcher, 160, 50)
	selectNamed(t, &m, "Final")
	_ = m.jumpUpstream() // its answer is lost with the screen parked

	m.Suspend()
	_ = m.Reactivate()

	if m.depJump != nil {
		t.Error("the jump's answer went to the screen on top: it should not stay pending")
	}
	if m.loadSubWorkflow(nodeOfRun(t, m, "sub1")) == nil {
		t.Error("the subworkflow should be free to be fetched again")
	}
}

func TestScopeSetHoldsAKeyUnderAnyScope(t *testing.T) {
	set := newScopeSet([]string{"Main.Sub[0]", "Main.Sub[1]/Sub.Inner[-1]"})
	for key, want := range map[string]bool{
		"Main.Sub[0]": true,
		"Main.Sub[0]/Sub.Inner[-1]/Inner.Work[-1]": true,
		"Main.Sub[1]/Sub.Inner[-1]":                true,
		"Main.Sub[1]/Sub.Inner[-1]/Inner.Work[-1]": true,
		"Main.Sub[1]":                               false, // an ancestor of a scope is not under it
		"Main.Sub[0]0/Sub.Inner[-1]":                false, // a sibling sharing a prefix
		"Main.Sub[10]/Sub.Inner[-1]/Inner.Work[-1]": false,
		"Main.Prep[-1]":                             false,
	} {
		if got := set.holds(key); got != want {
			t.Errorf("holds(%q) = %v, want %v", key, got, want)
		}
	}
}

// The tree is drawn on every frame; the marks only change with the selection
// or the graph, and walking the whole graph per frame froze a large scatter.
func TestDependencyMarksAreComputedOncePerSelectionAndGraph(t *testing.T) {
	m, _ := depsModel(t)
	selectNamed(t, &m, "Report")
	same := func(a, b map[*TreeNode]depMark) bool {
		return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
	}

	first := m.dependencyMarks()
	if _ = m.renderTree(); !same(first, m.dependencyMarks()) {
		t.Error("another frame of the same selection should reuse the marks")
	}

	selectNamed(t, &m, "Prep")
	moved := m.dependencyMarks()
	if same(first, moved) || moved[treeNode(t, m, "Sub")].down != 1 {
		t.Errorf("a new selection needs its own marks, got %+v for Sub", moved[treeNode(t, m, "Sub")])
	}

	m = loadSub(t, m) // the graph is refined: Sub is no longer one execution
	selectNamed(t, &m, "Prep")
	if refined := m.dependencyMarks(); same(moved, refined) || refined[treeNode(t, m, "Align")].down != 2 {
		t.Errorf("a new graph needs its own marks, got %+v for Align", refined[treeNode(t, m, "Align")])
	}
}

// A scatter stands for every one of its shards.
func TestTreeMarksTheRelativesOfAScatter(t *testing.T) {
	m, _ := depsModel(t)
	m = loadSub(t, m)
	selectNamed(t, &m, "Align")

	marks := m.dependencyMarks()

	if mk := marks[treeNode(t, m, "Prep")]; mk.up != 1 || mk.down != 0 {
		t.Errorf("Prep mark = %+v, want the one execution both shards read from", mk)
	}
	if mk := marks[treeNode(t, m, "Merge")]; mk.up != 0 || mk.down != 1 {
		t.Errorf("Merge mark = %+v, want the one execution that read the shards", mk)
	}
	if _, marked := marks[treeNode(t, m, "Unrelated")]; marked {
		t.Error("Unrelated has nothing to do with Align")
	}
}

// With a narrow panel the badge left the name three columns or fewer, which
// truncate does not cut at all: the whole name was printed and the line
// wrapped.
func TestTreeLinesFitANarrowPanel(t *testing.T) {
	m, _ := depsModel(t)
	m = loadSub(t, m)
	for _, n := range flattenTree(m.tree) {
		if n.Name == "Align" || n.Name == "Merge" {
			n.Name += "ReadsAgainstTheReferenceGenome"
		}
	}
	selectNamed(t, &m, "Prep") // Align and Merge carry its ↓ marks
	marks := m.dependencyMarks()

	for _, treeWidth := range []int{60, 40, 30, 24, 22, 20, 18} {
		m.treeWidth = treeWidth
		for i, n := range m.nodes {
			line := m.renderTreeNode(n, i, marks)
			if got, room := lipgloss.Width(line), treeWidth-2; got > room {
				t.Errorf("tree width %d: %q is %d wide, the panel holds %d", treeWidth, n.Name, got, room)
			}
		}
	}

	m.treeWidth = 60
	if !strings.Contains(m.renderTree(), "↓2") {
		t.Errorf("with room to spare the badge should be there:\n%s", m.renderTree())
	}
}

// The viewport's height counts one line for the title and one for the footer.
// A long workflow name, or a status message next to the key hints, wrapped
// them at 80 columns and pushed the modal past the terminal.
func TestTimelineModalFitsWithALongTitleAndAStatusMessage(t *testing.T) {
	const name = "GermlineVariantCallingAndJointGenotypingPipeline"
	for _, size := range []struct{ w, h int }{{80, 24}, {60, 24}, {120, 40}} {
		wf, fetcher := depsFixture()
		wf.Name, fetcher.expanded["main"].Name = name, name
		m := timelineTestModel(t, wf, fetcher, size.w, size.h)
		m, cmd := openTimeline(t, m, m.tree)
		m = settle(m, cmd)
		m = pressKey(t, m, "s")
		m = pressKey(t, m, "c") // the longest title: "· longest first · critical path"

		for _, status := range []string{"", "Copied to clipboard"} {
			m.statusMessage = status
			view := m.View()
			if got := lipgloss.Height(view); got != size.h {
				t.Errorf("%dx%d, status %q: view height %d, want %d", size.w, size.h, status, got, size.h)
			}
			if got := lipgloss.Width(view); got > size.w {
				t.Errorf("%dx%d, status %q: view width %d, want <= %d", size.w, size.h, status, got, size.w)
			}
			if !strings.Contains(view, "Timeline: Germ") || !strings.Contains(view, status) {
				t.Errorf("%dx%d: the title should still name the workflow and the status %q be shown:\n%s", size.w, size.h, status, view)
			}
		}
	}
}
