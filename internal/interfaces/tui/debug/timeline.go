package debug

import (
	"sort"
	"strings"
	"time"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/interfaces/tui/debug/tree"
)

// timelineSort orders the rows of each level of the timeline.
type timelineSort int

const (
	timelineByStart    timelineSort = iota // execution order: a waterfall
	timelineByDuration                     // longest first, within each level
)

// timelineSpan is one stretch of time a row was busy. Lost marks an attempt
// that was run again (preempted, or failed and retried): time the final
// result did not come from.
type timelineSpan struct {
	start, end time.Time
	lost       bool
}

// timelineRow is one line of the timeline: a task, a scatter collapsed into a
// single "×N" line, or a subworkflow heading the rows of its own calls. The
// children of a scattered subworkflow merge each call across the shards, so a
// task run once per shard is one "×N" line, not N copies of the subtree.
type timelineRow struct {
	name        string
	status      string
	subworkflow bool
	start, end  time.Time
	instances   int  // final attempts behind the row: >1 for a scatter
	retried     int  // attempts that were run again
	cached      bool // every instance was a call-cache hit
	pending     int  // subworkflow instances whose metadata is not loaded
	spans       []timelineSpan
	children    []*timelineRow
	// keys are the execution keys of the row's final attempts (see
	// workflow.ExecutionKey), which tie it to the dependency graph.
	keys []string
}

func (r *timelineRow) duration() time.Duration { return r.end.Sub(r.start) }

func (r *timelineRow) extend(start, end time.Time) {
	if r.start.IsZero() || start.Before(r.start) {
		r.start = start
	}
	if end.After(r.end) {
		r.end = end
	}
}

// timeline is everything drawn for one workflow: its rows and the totals the
// header reports. start/end bound the time axis every level is drawn against,
// however deep, so a nested task sits where it really ran in the whole run.
type timeline struct {
	rows         []*timelineRow
	start, end   time.Time
	tasks        int
	subworkflows int
	retried      int
	pending      int
}

// subworkflowResolver returns a subworkflow call's metadata, or nil when it
// has not been loaded.
type subworkflowResolver func(call workflow.Call) *WorkflowMetadata

// buildTimeline lays out wf's calls, descending into every subworkflow resolve
// can produce. key is wf's own execution key ("" for the root workflow), from
// which the rows' keys are built. While wf is still going, what has not ended
// is drawn up to now.
func buildTimeline(wf *WorkflowMetadata, key string, resolve subworkflowResolver, by timelineSort, now time.Time) *timeline {
	tl := &timeline{start: wf.Start, end: wf.End}
	live := wf.End.IsZero() && !wf.IsTerminal()
	if live && !tl.start.IsZero() {
		tl.end = now
	}
	b := timelineBuilder{resolve: resolve, now: now, live: live, finished: wf.End, tl: tl}
	tl.rows = b.rows([]timelineInstance{{wf: wf, key: key}})
	for _, r := range tl.rows {
		if tl.start.IsZero() || r.start.Before(tl.start) {
			tl.start = r.start
		}
		if r.end.After(tl.end) {
			tl.end = r.end
		}
	}
	if tl.end.Before(tl.start) {
		tl.end = tl.start
	}
	sortTimelineRows(tl.rows, by)
	return tl
}

type timelineBuilder struct {
	resolve subworkflowResolver
	now     time.Time
	// live says the workflow the timeline shows is still going; finished is
	// when it ended (zero while live, or when the server recorded no end).
	live     bool
	finished time.Time
	tl       *timeline
}

// spanEnd is where the bar of an attempt ends. An attempt with no end is
// drawn up to now only while it is running in a workflow that is still going,
// the rule the domain follows for cost (windowHours). Any other one (aborted,
// failed, or left Running by a workflow that is over) stops where the workflow
// did: drawn up to now it would stretch the axis of a one-hour run to today
// and squeeze the real bars into a corner.
func (b timelineBuilder) spanEnd(a workflow.Call) time.Time {
	if !a.End.IsZero() && !a.End.Before(a.Start) {
		return a.End
	}
	if b.live && a.Status == workflow.StatusRunning {
		return b.now
	}
	if b.finished.After(a.Start) {
		return b.finished
	}
	return a.Start
}

// timelineInstance is one run of a (sub)workflow whose calls make a level of
// rows, with its execution key.
type timelineInstance struct {
	wf  *WorkflowMetadata
	key string
}

// shardKey identifies one execution of a call across the merged workflow
// instances: the same shard index in two instances is two executions.
type shardKey struct {
	instance int
	shard    int
}

// rows merges the calls of every workflow instance into one level of rows.
func (b timelineBuilder) rows(instances []timelineInstance) []*timelineRow {
	byName := make(map[string]map[shardKey][]workflow.Call)
	for i, inst := range instances {
		for name, calls := range inst.wf.Calls {
			if byName[name] == nil {
				byName[name] = make(map[shardKey][]workflow.Call)
			}
			for _, c := range calls {
				k := shardKey{instance: i, shard: c.ShardIndex}
				byName[name][k] = append(byName[name][k], c)
			}
		}
	}

	rows := make([]*timelineRow, 0, len(byName))
	for name, executions := range byName {
		if row := b.row(name, executions, instances); row != nil {
			rows = append(rows, row)
		}
	}
	return rows
}

// row builds the line of one call. Every attempt that started is drawn; the
// last attempt of each execution decides the status, the rest are lost time.
// Returns nil when no attempt has started yet.
func (b timelineBuilder) row(callName string, executions map[shardKey][]workflow.Call, instances []timelineInstance) *timelineRow {
	row := &timelineRow{name: callTaskName(callName), cached: true}
	var finals []workflow.Call
	var finalKeys []string
	for sk, attempts := range executions {
		final := attempts[0]
		for _, a := range attempts[1:] {
			if a.Attempt > final.Attempt {
				final = a
			}
		}
		started := false
		for _, a := range attempts {
			if a.Start.IsZero() {
				continue
			}
			started = true
			end := b.spanEnd(a)
			lost := a.Attempt != final.Attempt
			if lost {
				row.retried++
			}
			row.spans = append(row.spans, timelineSpan{start: a.Start, end: end, lost: lost})
			row.extend(a.Start, end)
		}
		if started {
			finals = append(finals, final)
			finalKeys = append(finalKeys, workflow.ExecutionKey(instances[sk.instance].key, callName, sk.shard))
			row.cached = row.cached && final.CacheHit
		}
	}
	if len(finals) == 0 {
		return nil
	}

	row.instances = len(finals)
	row.keys = finalKeys
	row.status = tree.AggregateStatus(finals)
	b.tl.retried += row.retried

	if !isSubworkflowCall(finals) {
		b.tl.tasks += len(finals)
		return row
	}

	row.subworkflow = true
	row.cached = false // a subworkflow call is never a cache hit itself
	b.tl.subworkflows += len(finals)
	var subs []timelineInstance
	for i, f := range finals {
		if sub := b.subworkflowOf(f); sub != nil {
			subs = append(subs, timelineInstance{wf: sub, key: finalKeys[i]})
		} else {
			row.pending++
		}
	}
	b.tl.pending += row.pending
	if len(subs) > 0 {
		row.children = b.rows(subs)
	}
	return row
}

func (b timelineBuilder) subworkflowOf(call workflow.Call) *WorkflowMetadata {
	if call.SubWorkflowMetadata != nil {
		return call.SubWorkflowMetadata
	}
	if b.resolve == nil {
		return nil
	}
	return b.resolve(call)
}

func isSubworkflowCall(calls []workflow.Call) bool {
	for _, c := range calls {
		if c.SubWorkflowID != "" || c.SubWorkflowMetadata != nil {
			return true
		}
	}
	return false
}

// callTaskName drops the workflow prefix of a call name ("Wf.Task" → "Task").
func callTaskName(callName string) string {
	if i := strings.LastIndex(callName, "."); i >= 0 {
		return callName[i+1:]
	}
	return callName
}

// sortTimelineRows orders every level of rows in place.
func sortTimelineRows(rows []*timelineRow, by timelineSort) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if by == timelineByDuration && a.duration() != b.duration() {
			return a.duration() > b.duration()
		}
		if !a.start.Equal(b.start) {
			return a.start.Before(b.start)
		}
		return a.name < b.name
	})
	for _, r := range rows {
		sortTimelineRows(r.children, by)
	}
}

// indexWorkflows records wf and every subworkflow loaded inside it by ID.
func indexWorkflows(wf *WorkflowMetadata, into map[string]*WorkflowMetadata) {
	if wf == nil {
		return
	}
	if wf.ID != "" {
		into[wf.ID] = wf
	}
	for _, calls := range wf.Calls {
		for _, c := range calls {
			indexWorkflows(c.SubWorkflowMetadata, into)
		}
	}
}
