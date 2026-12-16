package debug

import (
	"testing"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// instancesFixture runs the same subworkflow twice (A and B). Each instance
// calls Leaf, itself a subworkflow, whose tasks differ: FromA and FromB.
func instancesFixture() (*WorkflowMetadata, *fakeFetcher) {
	inner := func(id string) *WorkflowMetadata {
		leaf := timedCall("Inner.Leaf", -1, 1, "Done", 1, 2)
		leaf.SubWorkflowID = id + "-leaf"
		return &WorkflowMetadata{ID: id, Name: "Inner", Calls: map[string][]workflow.Call{"Inner.Leaf": {leaf}}}
	}
	deep := func(task string) *WorkflowMetadata {
		return &WorkflowMetadata{ID: task, Name: "Deep", Calls: map[string][]workflow.Call{
			"Deep." + task: {timedCall("Deep."+task, -1, 1, "Done", 1, 2)},
		}}
	}
	a := timedCall("Main.A", -1, 1, "Done", 0, 3)
	a.SubWorkflowID = "a"
	b := timedCall("Main.B", -1, 1, "Done", 0, 3)
	b.SubWorkflowID = "b"
	root := &WorkflowMetadata{ID: "main", Name: "Main", Calls: map[string][]workflow.Call{"Main.A": {a}, "Main.B": {b}}}
	return root, &fakeFetcher{expanded: map[string]*WorkflowMetadata{
		"a": inner("a"), "b": inner("b"), "a-leaf": deep("FromA"), "b-leaf": deep("FromB"),
	}}
}

// leafUnder returns the Leaf node inside the named instance.
func leafUnder(t *testing.T, m Model, instance string) *TreeNode {
	t.Helper()
	for _, n := range flattenTree(m.tree) {
		if n.Name == "Leaf" && n.Parent != nil && n.Parent.Name == instance {
			return n
		}
	}
	t.Fatalf("no Leaf under %s", instance)
	return nil
}

func childNames(n *TreeNode) []string {
	var names []string
	for _, c := range n.Children {
		names = append(names, c.Name)
	}
	return names
}

func TestLoadingASubworkflowFillsItsOwnInstance(t *testing.T) {
	root, fetcher := instancesFixture()
	m := timelineTestModel(t, root, fetcher, 120, 40)
	m = loadSubNamed(t, m, "A")
	m = loadSubNamed(t, m, "B")

	if leafUnder(t, m, "A").ID == leafUnder(t, m, "B").ID {
		t.Fatalf("both instances of Leaf share the ID %q", leafUnder(t, m, "A").ID)
	}

	m = settle(m, m.fetchSubWorkflowMetadata(leafUnder(t, m, "B")))

	if got := childNames(leafUnder(t, m, "B")); len(got) != 1 || got[0] != "FromB" {
		t.Errorf("B › Leaf children = %v, want [FromB]", got)
	}
	if got := childNames(leafUnder(t, m, "A")); len(got) != 0 {
		t.Errorf("A › Leaf was not loaded, yet has children %v", got)
	}
}

// A refresh rebuilds the tree and reloads what was loaded: the same instance,
// not the first node that happens to share its call name.
func TestWatchRefreshReloadsTheSameInstance(t *testing.T) {
	root, fetcher := instancesFixture()
	m := timelineTestModel(t, root, fetcher, 120, 40)
	m = loadSubNamed(t, m, "A")
	m = loadSubNamed(t, m, "B")
	m = settle(m, m.fetchSubWorkflowMetadata(leafUnder(t, m, "B")))

	refreshed, _ := instancesFixture()
	_, cmds := m.applyRefreshedMetadata(refreshed)
	for _, cmd := range cmds {
		m = settle(m, cmd)
	}

	if got := childNames(leafUnder(t, m, "B")); len(got) != 1 || got[0] != "FromB" {
		t.Errorf("after the refresh B › Leaf children = %v, want [FromB]", got)
	}
	if got := childNames(leafUnder(t, m, "A")); len(got) != 0 {
		t.Errorf("after the refresh A › Leaf has children %v, but it was never loaded", got)
	}
}

func loadSubNamed(t *testing.T, m Model, name string) Model {
	t.Helper()
	return settle(m, m.fetchSubWorkflowMetadata(treeNode(t, m, name)))
}
