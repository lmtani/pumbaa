package debug

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

var t0 = time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)

// at is t0 plus the given minutes.
func at(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }

func timedCall(name string, shard, attempt int, status workflow.Status, start, end int) workflow.Call {
	return workflow.Call{Name: name, ShardIndex: shard, Attempt: attempt, Status: status,
		Start: at(start), End: at(end)}
}

func subCall(name string, shard int, id string, meta *WorkflowMetadata, start, end int) workflow.Call {
	c := timedCall(name, shard, 1, workflow.Status("Done"), start, end)
	c.SubWorkflowID = id
	c.SubWorkflowMetadata = meta
	return c
}

// rowNames flattens a timeline as "depth:name" for easy comparison.
func rowNames(rows []*timelineRow) []string {
	var out []string
	walkTimeline(rows, 0, func(r *timelineRow, depth int) {
		out = append(out, fmt.Sprintf("%d:%s", depth, r.name))
	})
	return out
}

func findRow(rows []*timelineRow, name string) *timelineRow {
	var found *timelineRow
	walkTimeline(rows, 0, func(r *timelineRow, _ int) {
		if r.name == name && found == nil {
			found = r
		}
	})
	return found
}

// The regression: the timeline skipped subworkflow calls without descending
// into them, so a pipeline made of subworkflows showed nothing.
func TestBuildTimelineDescendsIntoSubworkflows(t *testing.T) {
	nested := &WorkflowMetadata{ID: "nested", Name: "Nested", Calls: map[string][]workflow.Call{
		"Nested.C": {timedCall("Nested.C", -1, 1, "Done", 40, 50)},
	}}
	sub := &WorkflowMetadata{ID: "sub", Name: "Sub", Calls: map[string][]workflow.Call{
		"Sub.B":      {timedCall("Sub.B", -1, 1, "Done", 10, 30)},
		"Sub.Nested": {subCall("Sub.Nested", -1, "nested", nil, 35, 55)}, // only resolvable by ID
	}}
	root := &WorkflowMetadata{ID: "root", Name: "Root", Start: at(0), End: at(60), Calls: map[string][]workflow.Call{
		"Root.A":   {timedCall("Root.A", -1, 1, "Done", 1, 8)},
		"Root.Sub": {subCall("Root.Sub", -1, "sub", sub, 9, 56)},
	}}
	resolve := func(c workflow.Call) *WorkflowMetadata {
		if c.SubWorkflowID == "nested" {
			return nested
		}
		return nil
	}

	tl := buildTimeline(root, "", resolve, timelineByStart, at(60))

	want := []string{"0:A", "0:Sub", "1:B", "1:Nested", "2:C"}
	if got := rowNames(tl.rows); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	if tl.tasks != 3 || tl.subworkflows != 2 || tl.pending != 0 {
		t.Errorf("tasks=%d subworkflows=%d pending=%d, want 3 2 0", tl.tasks, tl.subworkflows, tl.pending)
	}
	if !tl.start.Equal(at(0)) || !tl.end.Equal(at(60)) {
		t.Errorf("axis = %v..%v, want the workflow's own span", tl.start, tl.end)
	}
	if r := findRow(tl.rows, "Sub"); !r.subworkflow || !r.start.Equal(at(9)) || !r.end.Equal(at(56)) {
		t.Errorf("Sub row = %+v, want a subworkflow spanning its call", r)
	}
}

// A scatter is one line, its retried attempts drawn as lost time.
func TestBuildTimelineCollapsesScatterAndRetries(t *testing.T) {
	root := &WorkflowMetadata{ID: "root", Calls: map[string][]workflow.Call{
		"Root.Scatter": {
			timedCall("Root.Scatter", 0, 1, "Done", 0, 20),
			timedCall("Root.Scatter", 1, 1, "RetryableFailure", 0, 5),
			timedCall("Root.Scatter", 1, 2, "Done", 6, 25),
		},
	}}

	tl := buildTimeline(root, "", nil, timelineByStart, at(30))

	if len(tl.rows) != 1 {
		t.Fatalf("got %d rows, want the scatter collapsed into 1", len(tl.rows))
	}
	r := tl.rows[0]
	if r.instances != 2 || r.retried != 1 || r.status != "Done" {
		t.Errorf("instances=%d retried=%d status=%s, want 2 1 Done", r.instances, r.retried, r.status)
	}
	lost := 0
	for _, s := range r.spans {
		if s.lost {
			lost++
			if !s.start.Equal(at(0)) || !s.end.Equal(at(5)) {
				t.Errorf("lost span = %v..%v, want the first attempt of shard 1", s.start, s.end)
			}
		}
	}
	if lost != 1 || len(r.spans) != 3 {
		t.Errorf("spans = %+v, want 3 with 1 lost", r.spans)
	}
	if tl.tasks != 2 || tl.retried != 1 {
		t.Errorf("tasks=%d retried=%d, want 2 1", tl.tasks, tl.retried)
	}
	if !strings.Contains(rowLabel(r, 0), "×2") || !strings.Contains(rowLabel(r, 0), "⟳1") {
		t.Errorf("label %q should mark the scatter and the retry", rowLabel(r, 0))
	}
}

// The shards of a scattered subworkflow merge into one subtree: a task that
// ran once per shard is one ×N line, not N copies.
func TestBuildTimelineMergesScatteredSubworkflowShards(t *testing.T) {
	shard := func(id string, start int) *WorkflowMetadata {
		return &WorkflowMetadata{ID: id, Calls: map[string][]workflow.Call{
			"Inner.T": {timedCall("Inner.T", -1, 1, "Done", start, start+10)},
		}}
	}
	root := &WorkflowMetadata{ID: "root", Calls: map[string][]workflow.Call{
		"Root.Per": {
			subCall("Root.Per", 0, "s0", shard("s0", 0), 0, 11),
			subCall("Root.Per", 1, "s1", shard("s1", 5), 5, 16),
		},
	}}

	tl := buildTimeline(root, "", nil, timelineByStart, at(20))

	if got := rowNames(tl.rows); strings.Join(got, " ") != "0:Per 1:T" {
		t.Fatalf("rows = %v, want the shards merged", got)
	}
	if per := tl.rows[0]; per.instances != 2 || per.children[0].instances != 2 {
		t.Errorf("instances = %d / %d, want 2 / 2", per.instances, per.children[0].instances)
	}
	if tl.subworkflows != 2 || tl.tasks != 2 {
		t.Errorf("subworkflows=%d tasks=%d, want 2 2", tl.subworkflows, tl.tasks)
	}
}

func TestBuildTimelineCountsUnloadedSubworkflows(t *testing.T) {
	root := &WorkflowMetadata{ID: "root", Calls: map[string][]workflow.Call{
		"Root.Sub": {subCall("Root.Sub", -1, "sub", nil, 0, 10)},
	}}

	tl := buildTimeline(root, "", func(workflow.Call) *WorkflowMetadata { return nil }, timelineByStart, at(20))

	if tl.pending != 1 || tl.rows[0].pending != 1 || len(tl.rows[0].children) != 0 {
		t.Errorf("pending = %d (row %d), want the subworkflow counted as not loaded", tl.pending, tl.rows[0].pending)
	}
	if !strings.Contains(rowLabel(tl.rows[0], 0), "(not loaded)") {
		t.Errorf("label %q should say the subworkflow is not loaded", rowLabel(tl.rows[0], 0))
	}
}

// Running calls are drawn up to now, as the domain calculations anchor them;
// calls that have not started are left out.
func TestBuildTimelineAnchorsRunningCallsAtNow(t *testing.T) {
	root := &WorkflowMetadata{ID: "root", Start: at(0), Calls: map[string][]workflow.Call{
		"Root.Running": {{Name: "Root.Running", ShardIndex: -1, Attempt: 1, Status: workflow.StatusRunning, Start: at(5)}},
		"Root.Queued":  {{Name: "Root.Queued", ShardIndex: -1, Attempt: 1, Status: "QueuedInCromwell"}},
	}}

	tl := buildTimeline(root, "", nil, timelineByStart, at(30))

	if got := rowNames(tl.rows); strings.Join(got, " ") != "0:Running" {
		t.Fatalf("rows = %v, want only the started call", got)
	}
	if !tl.rows[0].end.Equal(at(30)) || !tl.end.Equal(at(30)) {
		t.Errorf("running row ends %v, axis %v; want both at now", tl.rows[0].end, tl.end)
	}
}

func TestSortTimelineByDurationWithinEachLevel(t *testing.T) {
	sub := &WorkflowMetadata{ID: "sub", Calls: map[string][]workflow.Call{
		"Sub.Short": {timedCall("Sub.Short", -1, 1, "Done", 0, 2)},
		"Sub.Long":  {timedCall("Sub.Long", -1, 1, "Done", 3, 30)},
	}}
	root := &WorkflowMetadata{ID: "root", Calls: map[string][]workflow.Call{
		"Root.First": {timedCall("Root.First", -1, 1, "Done", 0, 5)},
		"Root.Sub":   {subCall("Root.Sub", -1, "sub", sub, 0, 31)},
	}}

	byStart := rowNames(buildTimeline(root, "", nil, timelineByStart, at(40)).rows)
	byDuration := rowNames(buildTimeline(root, "", nil, timelineByDuration, at(40)).rows)

	if want := "0:First 0:Sub 1:Short 1:Long"; strings.Join(byStart, " ") != want {
		t.Errorf("by start = %v, want %s", byStart, want)
	}
	if want := "0:Sub 1:Long 1:Short 0:First"; strings.Join(byDuration, " ") != want {
		t.Errorf("by duration = %v, want %s", byDuration, want)
	}
}

func TestTimelineAxisTicksOnRoundTimesAndDatesMidnight(t *testing.T) {
	inZone(t, time.UTC)
	start := time.Date(2026, 12, 10, 18, 23, 0, 0, time.UTC)
	labels, ruler := timelineAxis(start, 10*time.Hour, 100)

	if lipgloss.Width(ruler) != 102 || !strings.HasPrefix(ruler, "┌") || !strings.HasSuffix(ruler, "┐") {
		t.Errorf("ruler %q should span the bar plus its borders", ruler)
	}
	if strings.Contains(labels, "18:23") {
		t.Errorf("labels %q should tick on round times, not the raw start", labels)
	}
	for _, want := range []string{"20:00", "11 Dec", "02:00"} {
		if !strings.Contains(labels, want) {
			t.Errorf("labels %q missing %q", labels, want)
		}
	}
	if strings.Contains(labels, "00:00") {
		t.Errorf("labels %q should name midnight by its date", labels)
	}
}

// fakeFetcher serves expanded metadata by workflow ID and counts the fetches.
type fakeFetcher struct {
	expanded map[string]*WorkflowMetadata
	fetches  []string
}

func (f *fakeFetcher) GetRawMetadataWithOptions(_ context.Context, id string, expand bool) ([]byte, error) {
	f.fetches = append(f.fetches, fmt.Sprintf("%s expand=%v", id, expand))
	if _, ok := f.expanded[id]; !ok {
		return nil, workflow.ErrWorkflowNotFound
	}
	return []byte(id), nil
}

func (f *fakeFetcher) ParseMetadata(data []byte) (*workflow.Workflow, error) {
	return f.expanded[string(data)], nil
}

func (f *fakeFetcher) GetSubmittedInputs(context.Context, string) (string, error) { return "", nil }

func (f *fakeFetcher) GetWorkflowCost(context.Context, string) (workflow.ServerCost, error) {
	return workflow.ServerCost{}, nil
}

// timelineFixture is a root whose only call is a subworkflow the tree has not
// loaded, and the fetcher that holds its expanded metadata.
func timelineFixture() (*WorkflowMetadata, *fakeFetcher) {
	root := &WorkflowMetadata{ID: "root", Name: "Root", Status: workflow.StatusSucceeded, Start: at(0), End: at(60),
		Calls: map[string][]workflow.Call{"Root.Sub": {subCall("Root.Sub", -1, "sub", nil, 1, 59)}}}
	expandedSub := &WorkflowMetadata{ID: "sub", Name: "Sub", Calls: map[string][]workflow.Call{
		"Sub.Align": {timedCall("Sub.Align", -1, 1, "Done", 2, 58)},
	}}
	expandedRoot := &WorkflowMetadata{ID: "root", Name: "Root", Status: workflow.StatusSucceeded, Start: at(0), End: at(60),
		Calls: map[string][]workflow.Call{"Root.Sub": {subCall("Root.Sub", -1, "sub", expandedSub, 1, 59)}}}
	return root, &fakeFetcher{expanded: map[string]*WorkflowMetadata{"root": expandedRoot}}
}

func timelineTestModel(t *testing.T, wf *WorkflowMetadata, fetcher *fakeFetcher, width, height int) Model {
	t.Helper()
	var m Model
	if fetcher != nil {
		m = NewModel(wf, fetcher, nil, nil, nil)
	} else {
		m = NewModel(wf, nil, nil, nil, nil)
	}
	updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return updated.(Model)
}

func openTimeline(t *testing.T, m Model, node *TreeNode) (Model, tea.Cmd) {
	t.Helper()
	updated, cmd := m.openWorkflowTimeline(node)
	return updated.(Model), cmd
}

func timelineText(m Model) string {
	return m.timelineHeader + "\n" + m.timelineViewport.View()
}

func TestTimelineFetchesUnloadedSubworkflowsOnce(t *testing.T) {
	root, fetcher := timelineFixture()
	m := timelineTestModel(t, root, fetcher, 140, 40)

	m, cmd := openTimeline(t, m, m.tree)
	if cmd == nil {
		t.Fatal("opening the timeline with an unloaded subworkflow should fetch the expanded metadata")
	}
	if text := timelineText(m); !strings.Contains(text, "Loading subworkflows") || !strings.Contains(text, "Sub (not loaded)") {
		t.Errorf("before the fetch the timeline should show the subworkflow pending:\n%s", text)
	}

	updated, next := m.Update(cmd())
	m = updated.(Model)
	if next != nil {
		t.Error("no further fetch expected once the expanded metadata is in")
	}
	if text := timelineText(m); !strings.Contains(text, "Align") || strings.Contains(text, "not loaded") {
		t.Errorf("after the fetch the subworkflow's tasks should be drawn:\n%s", text)
	}
	if strings.Join(fetcher.fetches, ",") != "root expand=true" {
		t.Errorf("fetches = %v, want one expanded fetch of the root", fetcher.fetches)
	}

	// The subworkflow's own timeline comes from the same fetch.
	m.activeModal = ModalNone
	m, cmd = openTimeline(t, m, m.tree.Children[0])
	if cmd != nil || len(fetcher.fetches) != 1 {
		t.Errorf("the subworkflow's timeline should reuse the fetched metadata, fetches = %v", fetcher.fetches)
	}
	if !strings.Contains(m.timelineTitle, "Sub") || !strings.Contains(timelineText(m), "Align") {
		t.Errorf("subworkflow timeline = %q:\n%s", m.timelineTitle, timelineText(m))
	}
}

// Subworkflows the tree loaded on demand live on the tree's copies of the
// calls, not in the root metadata; the timeline must find them there.
func TestTimelineUsesSubworkflowsLoadedInTheTree(t *testing.T) {
	root, fetcher := timelineFixture()
	m := timelineTestModel(t, root, fetcher, 140, 40)
	subNode := m.tree.Children[0]
	updated, _ := m.Update(subWorkflowLoadedMsg{nodeID: subNode.ID, metadata: fetcher.expanded["root"].Calls["Root.Sub"][0].SubWorkflowMetadata})
	m = updated.(Model)

	m, cmd := openTimeline(t, m, m.tree)

	if cmd != nil {
		t.Errorf("nothing to fetch when the tree has every subworkflow, fetches = %v", fetcher.fetches)
	}
	if !strings.Contains(timelineText(m), "Align") {
		t.Errorf("the timeline should draw the subworkflow loaded in the tree:\n%s", timelineText(m))
	}
}

func TestTimelineWithoutServerSaysSubworkflowsAreNotLoaded(t *testing.T) {
	root, _ := timelineFixture()
	m := timelineTestModel(t, root, nil, 140, 40)

	m, cmd := openTimeline(t, m, m.tree)

	if cmd != nil {
		t.Error("nothing can be fetched without a server")
	}
	if text := timelineText(m); !strings.Contains(text, "not loaded") || !strings.Contains(text, "offline") {
		t.Errorf("the timeline should say why subworkflows are missing:\n%s", text)
	}
}

func TestTimelineFetchErrorIsShownNotRetried(t *testing.T) {
	root, _ := timelineFixture()
	fetcher := &fakeFetcher{} // knows no workflow: every fetch fails
	m := timelineTestModel(t, root, fetcher, 140, 40)

	m, cmd := openTimeline(t, m, m.tree)
	updated, next := m.Update(cmd())
	m = updated.(Model)

	if next != nil {
		t.Error("a failed fetch must not be retried in a loop")
	}
	if !strings.Contains(timelineText(m), "Could not load subworkflows") {
		t.Errorf("the error should be shown:\n%s", timelineText(m))
	}
}

func TestWatchRefreshDropsTheFetchedTimelineMetadata(t *testing.T) {
	root, fetcher := timelineFixture()
	m := timelineTestModel(t, root, fetcher, 140, 40)
	m, cmd := openTimeline(t, m, m.tree)
	updated, _ := m.Update(cmd())
	m = updated.(Model)

	m.applyRefreshedMetadata(root)

	if m.expanded.byID != nil {
		t.Error("the expanded metadata described the previous snapshot and should be dropped")
	}
}

func TestTimelineModalFitsTheTerminal(t *testing.T) {
	root, fetcher := timelineFixture()
	for _, size := range []struct{ w, h int }{{80, 24}, {120, 40}, {200, 60}} {
		m := timelineTestModel(t, root, fetcher, size.w, size.h)
		m, cmd := openTimeline(t, m, m.tree)
		updated, _ := m.Update(cmd())
		m = updated.(Model)

		view := m.View()
		if got := lipgloss.Height(view); got != size.h {
			t.Errorf("%dx%d: view height %d, want %d", size.w, size.h, got, size.h)
		}
		if got := lipgloss.Width(view); got > size.w {
			t.Errorf("%dx%d: view width %d, want <= %d", size.w, size.h, got, size.w)
		}
	}
}

func TestTimelineSortKeyTogglesTheOrder(t *testing.T) {
	root, fetcher := timelineFixture()
	m := timelineTestModel(t, root, fetcher, 140, 40)
	m, _ = openTimeline(t, m, m.tree)

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	m = updated.(Model)

	if m.timelineSort != timelineByDuration || !strings.Contains(m.View(), "longest first") {
		t.Error("s should switch the timeline to longest first")
	}
}
