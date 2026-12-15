package debug

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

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
