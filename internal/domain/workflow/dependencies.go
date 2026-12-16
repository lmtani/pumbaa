// dependencies.go infers which executions fed which from the run's own data
// flow: an execution depends on another when one of its inputs is a file the
// other produced. Cromwell's metadata carries no graph, and the WDL of a run's
// imports is not in it either, but every call records the exact paths it read
// and wrote — which ties shards to shards across subworkflow boundaries.
// Used by the debug TUI (tree markers, the details panel, the critical path).
package workflow

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// maxDependencyDepth bounds the descent into nested subworkflows.
const maxDependencyDepth = 32

// SubworkflowLookup returns the metadata of a subworkflow call loaded outside
// the call itself (e.g. fetched on demand), or nil when it is not loaded.
type SubworkflowLookup func(call Call) *Workflow

// Execution is one node of the dependency graph: the last attempt of one
// shard of one call, in one instance of its (sub)workflow. A subworkflow whose
// metadata is not loaded is a single opaque execution; a loaded one is not an
// execution at all — its own calls are.
type Execution struct {
	// Key addresses the execution from the root workflow, see ExecutionKey.
	Key string
	// Call is the final attempt.
	Call *Call
	// Subworkflow marks an opaque subworkflow execution.
	Subworkflow bool
	// Upstream holds the keys of the executions whose outputs this one read,
	// the last to end first: Upstream[0] is what it was waiting for.
	Upstream []string
	// Downstream holds the keys of the executions that read its outputs, the
	// first to start first.
	Downstream []string
}

// DependencyGraph is a run's executions and the data flow between them.
type DependencyGraph struct {
	Executions map[string]*Execution
	// clock says when an execution that recorded no end is taken to have ended.
	clock RunClock
}

// CriticalStep is one execution on a critical path.
type CriticalStep struct {
	Execution *Execution
	// Wait is the time between the end of the previous step and the start of
	// this one: queueing and provisioning, not work. Zero for the first step.
	Wait time.Duration
}

// ExecutionKey extends parent (the key of the enclosing subworkflow
// execution, "" at the root) with one call and shard:
// "Main.Sub[-1]/Sub.Align[3]".
func ExecutionKey(parent, callName string, shard int) string {
	seg := fmt.Sprintf("%s[%d]", callName, shard)
	if parent == "" {
		return seg
	}
	return parent + "/" + seg
}

// KeyWithin reports whether key is scope itself or lies under it. Every key
// lies within the empty scope.
func KeyWithin(key, scope string) bool {
	return scope == "" || key == scope || strings.HasPrefix(key, scope+"/")
}

// CalculateDependencies infers the dependency graph of the run, descending
// into every subworkflow loaded inline or available through lookup (which may
// be nil). Calls that have not started have no inputs yet and are left out.
func (w *Workflow) CalculateDependencies(lookup SubworkflowLookup) *DependencyGraph {
	return calculateDependencies(w, lookup, time.Now())
}

func calculateDependencies(w *Workflow, lookup SubworkflowLookup, now time.Time) *DependencyGraph {
	b := &dependencyBuilder{
		graph:     &DependencyGraph{Executions: make(map[string]*Execution), clock: w.Clock(now)},
		lookup:    lookup,
		producers: make(map[string][]string),
		reads:     make(map[string]map[string]bool),
	}
	b.collect(w, "", 0)
	b.link()
	return b.graph
}

type dependencyBuilder struct {
	graph  *DependencyGraph
	lookup SubworkflowLookup
	// producers maps an output path to the executions that reported it.
	producers map[string][]string
	// reads holds each execution's input paths.
	reads map[string]map[string]bool
}

// collect registers the executions of wf under prefix, with the paths each one
// read and wrote. A loaded subworkflow is descended into rather than
// registered: its outputs are its calls' outputs, or values passed through,
// which must not be attributed to it.
func (b *dependencyBuilder) collect(wf *Workflow, prefix string, depth int) {
	if wf == nil || depth > maxDependencyDepth {
		return
	}
	for callName, attempts := range wf.Calls {
		finals := make(map[int]int) // shard → index of its last attempt
		for i, c := range attempts {
			if j, ok := finals[c.ShardIndex]; !ok || c.Attempt > attempts[j].Attempt {
				finals[c.ShardIndex] = i
			}
		}
		for shard, i := range finals {
			call := &attempts[i]
			if call.Start.IsZero() {
				continue
			}
			key := ExecutionKey(prefix, callName, shard)
			isSub := call.SubWorkflowID != "" || call.SubWorkflowMetadata != nil
			if isSub {
				if sub := b.subworkflowOf(*call); sub != nil {
					b.collect(sub, key, depth+1)
					continue
				}
			}
			b.graph.Executions[key] = &Execution{Key: key, Call: call, Subworkflow: isSub}
			reads := make(map[string]bool)
			collectPaths(call.Inputs, reads)
			b.reads[key] = reads
			writes := make(map[string]bool)
			collectPaths(call.Outputs, writes)
			for p := range writes {
				b.producers[p] = append(b.producers[p], key)
			}
		}
	}
}

func (b *dependencyBuilder) subworkflowOf(call Call) *Workflow {
	if call.SubWorkflowMetadata != nil {
		return call.SubWorkflowMetadata
	}
	if b.lookup == nil {
		return nil
	}
	return b.lookup(call)
}

// link turns shared paths into edges. When several executions report the same
// output, the ones that also read it only passed it through: the edge goes to
// the execution that made it. A path nobody made is a workflow input handed
// along; then the ones that passed it on stand in, but only those that could
// have: see handedOn.
func (b *dependencyBuilder) link() {
	up := make(map[string]map[string]bool)
	for consumer, reads := range b.reads {
		for p := range reads {
			candidates := b.producers[p]
			var makers []string
			for _, c := range candidates {
				if c != consumer && !b.reads[c][p] {
					makers = append(makers, c)
				}
			}
			if len(makers) == 0 {
				for _, c := range candidates {
					if c != consumer && b.handedOn(c, consumer) {
						makers = append(makers, c)
					}
				}
			}
			for _, producer := range makers {
				if up[consumer] == nil {
					up[consumer] = make(map[string]bool)
				}
				up[consumer][producer] = true
			}
		}
	}

	g := b.graph
	for consumer, producers := range up {
		for producer := range producers {
			g.Executions[consumer].Upstream = append(g.Executions[consumer].Upstream, producer)
			g.Executions[producer].Downstream = append(g.Executions[producer].Downstream, consumer)
		}
	}
	for _, e := range g.Executions {
		sort.Slice(e.Upstream, func(i, j int) bool {
			a, b := g.Executions[e.Upstream[i]], g.Executions[e.Upstream[j]]
			if ea, eb := g.EndOf(a), g.EndOf(b); !ea.Equal(eb) {
				return ea.After(eb)
			}
			return a.Key < b.Key
		})
		sort.Slice(e.Downstream, func(i, j int) bool {
			a, b := g.Executions[e.Downstream[i]], g.Executions[e.Downstream[j]]
			if !a.Call.Start.Equal(b.Call.Start) {
				return a.Call.Start.Before(b.Call.Start)
			}
			return a.Key < b.Key
		})
	}
}

// handedOn reports whether an execution that only passed a path through can
// have handed it to consumer: it must have ended by the time consumer started.
// Without the clock, two executions passing the same input through would each
// be the other's producer, a dependency neither can have and a cycle in the
// graph.
func (b *dependencyBuilder) handedOn(passer, consumer string) bool {
	p, c := b.graph.Executions[passer].Call, b.graph.Executions[consumer].Call
	return !p.End.IsZero() && !p.End.After(c.Start) && p.Start.Before(c.Start)
}

// collectPaths records every file path among the leaves of a call's inputs or
// outputs. Other values (numbers, sample names) are left out: equal values do
// not mean one was made from the other.
func collectPaths(v any, into map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for _, e := range x {
			collectPaths(e, into)
		}
	case []any:
		for _, e := range x {
			collectPaths(e, into)
		}
	case string:
		if strings.Contains(x, "://") || strings.HasPrefix(x, "/") {
			into[x] = true
		}
	}
}

// EndOf is when an execution ended; see RunClock.EndOf for one that recorded
// no end.
func (g *DependencyGraph) EndOf(e *Execution) time.Time {
	return g.clock.EndOf(e.Call)
}

// Gating returns the upstream execution key ended last — the one key was
// waiting for — and how long after it ended key started. ok is false when
// key read nothing but workflow inputs.
func (g *DependencyGraph) Gating(key string) (upstream *Execution, wait time.Duration, ok bool) {
	e := g.Executions[key]
	if e == nil || len(e.Upstream) == 0 {
		return nil, 0, false
	}
	upstream = g.Executions[e.Upstream[0]]
	return upstream, max(0, e.Call.Start.Sub(g.EndOf(upstream))), true
}

// LatestWithin returns the execution within scope that ended last (one still
// running ends now), nil when scope holds none.
func (g *DependencyGraph) LatestWithin(scope string) *Execution {
	var latest *Execution
	for key, e := range g.Executions {
		if !KeyWithin(key, scope) {
			continue
		}
		if latest == nil || g.EndOf(e).After(g.EndOf(latest)) ||
			(g.EndOf(e).Equal(g.EndOf(latest)) && key < latest.Key) {
			latest = e
		}
	}
	return latest
}

// CriticalPath returns the chain of executions within scope that set its end:
// from the execution that ended last, each step back is the upstream it was
// waiting for. Shortening anything off this path does not end the run sooner.
// Steps are in execution order.
func (g *DependencyGraph) CriticalPath(scope string) []CriticalStep {
	var path []CriticalStep
	seen := make(map[string]bool)
	for e := g.LatestWithin(scope); e != nil && !seen[e.Key]; {
		seen[e.Key] = true
		up, wait, ok := g.Gating(e.Key)
		if !ok || !KeyWithin(up.Key, scope) {
			path = append(path, CriticalStep{Execution: e})
			break
		}
		path = append(path, CriticalStep{Execution: e, Wait: wait})
		e = up
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path
}
