package workflow

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var depT0 = time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)

func depAt(minutes int) time.Time { return depT0.Add(time.Duration(minutes) * time.Minute) }

// depCall is a finished call reading and writing the given paths.
func depCall(name string, shard int, start, end int, reads, writes []string) Call {
	in := map[string]any{}
	for i, p := range reads {
		in[string(rune('a'+i))] = p
	}
	out := map[string]any{}
	for i, p := range writes {
		out[string(rune('a'+i))] = p
	}
	return Call{Name: name, ShardIndex: shard, Attempt: 1, Status: "Done",
		Start: depAt(start), End: depAt(end), Inputs: in, Outputs: out}
}

func upstreamOf(t *testing.T, g *DependencyGraph, key string) string {
	t.Helper()
	e := g.Executions[key]
	if e == nil {
		t.Fatalf("no execution %q; have %v", key, keysOf(g))
	}
	return strings.Join(e.Upstream, ",")
}

func keysOf(g *DependencyGraph) []string {
	var out []string
	for k := range g.Executions {
		out = append(out, k)
	}
	return out
}

func TestExecutionKeyAndKeyWithin(t *testing.T) {
	sub := ExecutionKey("", "Main.Sub", -1)
	task := ExecutionKey(sub, "Sub.Align", 3)
	if task != "Main.Sub[-1]/Sub.Align[3]" {
		t.Fatalf("key = %q", task)
	}
	if !KeyWithin(task, sub) || !KeyWithin(task, "") || !KeyWithin(sub, sub) {
		t.Error("a key lies within itself, its ancestors and the empty scope")
	}
	if KeyWithin("Main.Sub[-1]0/X.Y[-1]", sub) {
		t.Error("a sibling sharing a prefix is not within")
	}
}

// Edges come from file paths only: equal numbers or names are not data flow,
// and workflow inputs have no producer.
func TestCalculateDependenciesFollowsFilePaths(t *testing.T) {
	wf := &Workflow{Calls: map[string][]Call{
		"W.Split": {depCall("W.Split", -1, 0, 5, []string{"gs://in/reads.bam"}, []string{"gs://run/split/0.bam", "gs://run/split/1.bam"})},
		"W.Align": {
			depCall("W.Align", 0, 5, 20, []string{"gs://run/split/0.bam", "gs://ref/hg38.fa"}, []string{"gs://run/align-0/out.bam"}),
			depCall("W.Align", 1, 5, 25, []string{"gs://run/split/1.bam", "gs://ref/hg38.fa"}, []string{"gs://run/align-1/out.bam"}),
		},
		"W.Merge": {depCall("W.Merge", -1, 26, 30, []string{"gs://run/align-0/out.bam", "gs://run/align-1/out.bam"}, nil)},
	}}
	wf.Calls["W.Align"][0].Inputs["threads"] = 8
	wf.Calls["W.Merge"][0].Inputs["sample"] = "NA12878"

	g := calculateDependencies(wf, nil, depAt(60))

	if got := upstreamOf(t, g, "W.Split[-1]"); got != "" {
		t.Errorf("Split read only workflow inputs, got upstream %q", got)
	}
	if got := upstreamOf(t, g, "W.Align[1]"); got != "W.Split[-1]" {
		t.Errorf("Align[1] upstream = %q", got)
	}
	// The shard that ended last comes first: it is what Merge waited for.
	if got := upstreamOf(t, g, "W.Merge[-1]"); got != "W.Align[1],W.Align[0]" {
		t.Errorf("Merge upstream = %q, want the latest-ended shard first", got)
	}
	if got := strings.Join(g.Executions["W.Split[-1]"].Downstream, ","); got != "W.Align[0],W.Align[1]" {
		t.Errorf("Split downstream = %q", got)
	}
}

func TestCalculateDependenciesUsesTheLastAttemptAndSkipsUnstarted(t *testing.T) {
	retried := depCall("W.B", -1, 10, 20, []string{"gs://run/a/new.txt"}, nil)
	retried.Attempt = 2
	wf := &Workflow{Calls: map[string][]Call{
		"W.A": {depCall("W.A", -1, 0, 5, nil, []string{"gs://run/a/new.txt"})},
		"W.B": {depCall("W.B", -1, 5, 8, []string{"gs://run/old.txt"}, nil), retried},
		"W.C": {{Name: "W.C", ShardIndex: -1, Attempt: 1, Status: "QueuedInCromwell"}},
	}}

	g := calculateDependencies(wf, nil, depAt(60))

	if got := upstreamOf(t, g, "W.B[-1]"); got != "W.A[-1]" {
		t.Errorf("B upstream = %q, want the one its final attempt read", got)
	}
	if _, ok := g.Executions["W.C[-1]"]; ok {
		t.Error("a call that has not started has no inputs and is left out")
	}
}

// Loaded subworkflows are descended into, so edges cross their boundaries;
// one that is not loaded is a single opaque execution.
func TestCalculateDependenciesAcrossSubworkflows(t *testing.T) {
	inner := &Workflow{Calls: map[string][]Call{
		"Sub.Make": {depCall("Sub.Make", -1, 1, 10, []string{"gs://in/x"}, []string{"gs://run/sub/make/out.vcf"})},
	}}
	subCall := depCall("Main.Sub", -1, 0, 11, []string{"gs://in/x"}, []string{"gs://run/sub/make/out.vcf"})
	subCall.SubWorkflowID = "sub-id"
	subCall.SubWorkflowMetadata = inner
	opaque := depCall("Main.Other", -1, 0, 12, nil, []string{"gs://run/other/res.txt"})
	opaque.SubWorkflowID = "other-id"
	wf := &Workflow{Calls: map[string][]Call{
		"Main.Sub":   {subCall},
		"Main.Other": {opaque},
		"Main.Use":   {depCall("Main.Use", -1, 13, 20, []string{"gs://run/sub/make/out.vcf", "gs://run/other/res.txt"}, nil)},
	}}

	g := calculateDependencies(wf, nil, depAt(60))

	if _, ok := g.Executions["Main.Sub[-1]"]; ok {
		t.Error("a loaded subworkflow is not an execution: its calls are")
	}
	if got := upstreamOf(t, g, "Main.Use[-1]"); got != "Main.Other[-1],Main.Sub[-1]/Sub.Make[-1]" {
		t.Errorf("Use upstream = %q, want the inner producer and the opaque subworkflow", got)
	}
	if !g.Executions["Main.Other[-1]"].Subworkflow {
		t.Error("the unloaded subworkflow should be marked opaque")
	}

	// The same subworkflow made available through the lookup instead.
	other := &Workflow{Calls: map[string][]Call{
		"O.Res": {depCall("O.Res", -1, 1, 12, nil, []string{"gs://run/other/res.txt"})},
	}}
	lookup := func(c Call) *Workflow {
		if c.SubWorkflowID == "other-id" {
			return other
		}
		return nil
	}
	g = calculateDependencies(wf, lookup, depAt(60))
	if got := upstreamOf(t, g, "Main.Use[-1]"); got != "Main.Other[-1]/O.Res[-1],Main.Sub[-1]/Sub.Make[-1]" {
		t.Errorf("Use upstream with lookup = %q", got)
	}
}

// A value passed through (read and written by the same execution) is credited
// to the execution that made it.
func TestCalculateDependenciesIgnoresPassThrough(t *testing.T) {
	wf := &Workflow{Calls: map[string][]Call{
		"W.Make": {depCall("W.Make", -1, 0, 5, nil, []string{"gs://run/make/ref.fa"})},
		"W.Pass": {depCall("W.Pass", -1, 6, 7, []string{"gs://run/make/ref.fa"}, []string{"gs://run/make/ref.fa"})},
		"W.Use":  {depCall("W.Use", -1, 8, 9, []string{"gs://run/make/ref.fa"}, nil)},
	}}

	g := calculateDependencies(wf, nil, depAt(60))

	if got := upstreamOf(t, g, "W.Use[-1]"); got != "W.Make[-1]" {
		t.Errorf("Use upstream = %q, want the maker, not the pass-through", got)
	}
}

func TestGatingAndCriticalPath(t *testing.T) {
	sub := &Workflow{Calls: map[string][]Call{
		"S.Slow": {depCall("S.Slow", -1, 12, 50, []string{"gs://run/a/out"}, []string{"gs://run/s/slow"})},
		"S.Fast": {depCall("S.Fast", -1, 12, 20, []string{"gs://run/a/out"}, []string{"gs://run/s/fast"})},
	}}
	subCall := depCall("W.S", -1, 11, 51, nil, nil)
	subCall.SubWorkflowMetadata = sub
	running := Call{Name: "W.Last", ShardIndex: -1, Attempt: 1, Status: StatusRunning, Start: depAt(55),
		Inputs: map[string]any{"x": "gs://run/s/slow", "y": "gs://run/s/fast"}}
	wf := &Workflow{Calls: map[string][]Call{
		"W.A":    {depCall("W.A", -1, 0, 10, nil, []string{"gs://run/a/out"})},
		"W.S":    {subCall},
		"W.Last": {running},
	}}
	now := depAt(90)

	g := calculateDependencies(wf, nil, now)

	up, wait, ok := g.Gating("W.Last[-1]")
	if !ok || up.Key != "W.S[-1]/S.Slow[-1]" || wait != 5*time.Minute {
		t.Fatalf("gating = %v %v %v, want S.Slow 5m earlier", up, wait, ok)
	}
	if _, _, ok := g.Gating("W.A[-1]"); ok {
		t.Error("A read only workflow inputs: nothing gates it")
	}

	path := g.CriticalPath("")
	var got []string
	for _, s := range path {
		got = append(got, s.Execution.Key+"+"+s.Wait.String())
	}
	want := "W.A[-1]+0s W.S[-1]/S.Slow[-1]+2m0s W.Last[-1]+5m0s"
	if strings.Join(got, " ") != want {
		t.Errorf("critical path = %v, want %s", got, want)
	}
	if !g.EndOf(path[len(path)-1].Execution).Equal(now) {
		t.Error("the running execution should end at now")
	}

	// Within the subworkflow, the path stops at its boundary.
	inner := g.CriticalPath("W.S[-1]")
	if len(inner) != 1 || inner[0].Execution.Key != "W.S[-1]/S.Slow[-1]" || inner[0].Wait != 0 {
		t.Errorf("critical path within S = %+v, want S.Slow alone", inner)
	}
}

// A call with no end used to end "now" whatever its status: aborted in a run
// that finished a week ago, it closed the critical path with a week of work.
func TestEndOfFollowsTheRunsClock(t *testing.T) {
	open := func(name string, status Status, start int) Call {
		return Call{Name: name, ShardIndex: -1, Attempt: 1, Status: status, Start: depAt(start),
			Inputs: map[string]any{"i": "gs://in/x"}}
	}
	aWeekLater := depAt(7 * 24 * 60)

	finished := &Workflow{Status: StatusAborted, Start: depAt(0), End: depAt(60), Calls: map[string][]Call{
		"W.Done":    {depCall("W.Done", -1, 0, 50, nil, []string{"gs://run/done/o"})},
		"W.Aborted": {open("W.Aborted", StatusAborted, 10)},
		"W.Running": {open("W.Running", StatusRunning, 20)},
	}}
	g := calculateDependencies(finished, nil, aWeekLater)
	for _, key := range []string{"W.Aborted[-1]", "W.Running[-1]"} {
		if got := g.EndOf(g.Executions[key]); !got.Equal(depAt(60)) {
			t.Errorf("%s in a finished run ends %v, want the run's end %v", key, got, depAt(60))
		}
	}
	path := g.CriticalPath("")
	last := path[len(path)-1].Execution
	if ran := g.EndOf(last).Sub(last.Call.Start); ran > time.Hour {
		t.Errorf("the critical path of a one-hour run ends with %s having run %v", last.Key, ran)
	}

	live := &Workflow{Status: StatusRunning, Start: depAt(0), Calls: map[string][]Call{
		"W.Running": {open("W.Running", StatusRunning, 20)},
		"W.Failed":  {open("W.Failed", StatusFailed, 30)},
	}}
	g = calculateDependencies(live, nil, depAt(90))
	if got := g.EndOf(g.Executions["W.Running[-1]"]); !got.Equal(depAt(90)) {
		t.Errorf("a call running in a live run ends %v, want now", got)
	}
	if got := g.EndOf(g.Executions["W.Failed[-1]"]); !got.Equal(depAt(30)) {
		t.Errorf("a failed call with no end has no known length, got an end at %v", got)
	}
}

// When nobody made a path, the executions that passed it through stand in for
// its producer. Without looking at the clock each of two such executions was
// the other's producer: an impossible dependency, and a cycle.
func TestPassThroughOnlyFeedsWhatStartedAfterItEnded(t *testing.T) {
	ref := []string{"gs://in/ref.fa"}
	wf := &Workflow{Status: StatusSucceeded, Start: depAt(0), End: depAt(60), Calls: map[string][]Call{
		"W.First":   {depCall("W.First", -1, 0, 10, ref, ref)},
		"W.Second":  {depCall("W.Second", -1, 20, 30, ref, ref)},
		"W.Overlap": {depCall("W.Overlap", -1, 5, 25, ref, ref)},
		"W.Use":     {depCall("W.Use", -1, 40, 50, ref, nil)},
	}}

	g := calculateDependencies(wf, nil, depAt(60))

	if got := upstreamOf(t, g, "W.First[-1]"); got != "" {
		t.Errorf("First upstream = %q, want none: nothing had ended when it started", got)
	}
	if got := upstreamOf(t, g, "W.Second[-1]"); got != "W.First[-1]" {
		t.Errorf("Second upstream = %q, want First alone (Overlap was still running)", got)
	}
	if got := upstreamOf(t, g, "W.Overlap[-1]"); got != "" {
		t.Errorf("Overlap upstream = %q, want none: First had not ended when it started", got)
	}
	if got := upstreamOf(t, g, "W.Use[-1]"); got != "W.Second[-1],W.Overlap[-1],W.First[-1]" {
		t.Errorf("Use upstream = %q, want the three that had ended, last to end first", got)
	}
	for key, e := range g.Executions {
		for _, up := range e.Upstream {
			if slices.Contains(g.Executions[up].Upstream, key) {
				t.Errorf("%s and %s depend on each other", key, up)
			}
		}
	}
}
