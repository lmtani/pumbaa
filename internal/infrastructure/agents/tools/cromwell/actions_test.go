package cromwell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/infrastructure/agents/tools/types"
)

// stubFetcher returns a pre-built workflow, standing in for the expanded
// metadata fetch + parse round trip.
type stubFetcher struct {
	wf          *workflow.Workflow
	apiCost     float64
	apiProblems []string
	err         error
}

func (s *stubFetcher) GetRawMetadataWithOptions(ctx context.Context, workflowID string, expand bool) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}
	return []byte("{}"), nil
}

func (s *stubFetcher) ParseMetadata(data []byte) (*workflow.Workflow, error) {
	return s.wf, nil
}

func (s *stubFetcher) GetSubmittedInputs(context.Context, string) (string, error) {
	return "", nil
}

func (s *stubFetcher) GetWorkflowCost(ctx context.Context, workflowID string) (workflow.ServerCost, error) {
	if s.apiCost == 0 && len(s.apiProblems) == 0 {
		return workflow.ServerCost{}, errors.New("cost endpoint unavailable")
	}
	return workflow.ServerCost{Total: s.apiCost, Currency: "USD", Problems: s.apiProblems}, nil
}

func window(h float64) (time.Time, time.Time) {
	s, _ := time.Parse(time.RFC3339, "2026-07-16T06:00:00Z")
	return s, s.Add(time.Duration(h * float64(time.Hour)))
}

func failedWorkflow() *workflow.Workflow {
	s, e := window(1)
	return &workflow.Workflow{
		Status: workflow.StatusFailed,
		Calls: map[string][]workflow.Call{
			"WF.Align": {
				{Name: "WF.Align", ShardIndex: 0, Attempt: 1, Status: workflow.StatusFailed, Start: s, End: e,
					Stderr:   "gs://bucket/align-0/stderr",
					Failures: []workflow.Failure{{Message: "exit code 137 at gs://bucket/align-0/stderr"}}},
				{Name: "WF.Align", ShardIndex: 1, Attempt: 1, Status: workflow.StatusFailed, Start: s, End: e,
					Stderr:   "gs://bucket/align-1/stderr",
					Failures: []workflow.Failure{{Message: "exit code 137 at gs://bucket/align-1/stderr"}}},
			},
			"WF.Sort": {
				{Name: "WF.Sort", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded, Start: s, End: e, VMCostPerHour: 0.5},
			},
		},
	}
}

func TestFailuresHandlerGroupsAndHints(t *testing.T) {
	h := NewFailuresHandler(&stubFetcher{wf: failedWorkflow()})

	out, err := h.Handle(context.Background(), types.Input{Action: "failures", WorkflowID: "wf-1"})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}

	data := out.Data.(map[string]any)
	if data["failed_tasks"] != 2 {
		t.Errorf("failed_tasks = %v, want 2", data["failed_tasks"])
	}
	groups := data["groups"].([]map[string]any)
	if len(groups) != 1 {
		t.Fatalf("expected 1 deduplicated group, got %+v", groups)
	}
	if groups[0]["count"] != 2 {
		t.Errorf("group count = %v, want 2 (same signature across shards)", groups[0]["count"])
	}
	tasks := groups[0]["tasks"].([]map[string]any)
	if tasks[0]["stderr"] == "" {
		t.Errorf("group tasks should carry stderr paths for read_log chaining")
	}
}

func TestFailuresHandlerRequiresWorkflowID(t *testing.T) {
	h := NewFailuresHandler(&stubFetcher{wf: failedWorkflow()})
	out, _ := h.Handle(context.Background(), types.Input{Action: "failures"})
	if out.Success {
		t.Error("missing workflow_id should fail")
	}
}

func TestCostHandlerSeparatesUnitsAndAPITotal(t *testing.T) {
	s, e := window(2)
	wf := &workflow.Workflow{
		Status: workflow.StatusSucceeded,
		Calls: map[string][]workflow.Call{
			"WF.Priced": {{Name: "WF.Priced", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
				Start: s, End: e, VMCostPerHour: 0.5, Preemptible: "2"}},
			"WF.Unpriced": {{Name: "WF.Unpriced", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
				Start: s, End: e, CPU: "2", Memory: "4 GB"}},
		},
	}
	h := NewCostHandler(&stubFetcher{wf: wf, apiCost: 1.05}, nil)

	out, err := h.Handle(context.Background(), types.Input{Action: "cost", WorkflowID: "wf-1"})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}

	data := out.Data.(map[string]any)
	if data["total_cost_usd"] != 1.0 {
		t.Errorf("total_cost_usd = %v, want 1.0 (2h × $0.5)", data["total_cost_usd"])
	}
	if data["estimated_total_resource_hours"] != 16.0 {
		t.Errorf("estimated_total_resource_hours = %v, want 16 (2cpu × 4GB × 2h)", data["estimated_total_resource_hours"])
	}
	if data["api_total"] != 1.05 {
		t.Errorf("api_total = %v, want 1.05", data["api_total"])
	}
	tasks := data["tasks"].([]map[string]any)
	if tasks[0]["task"] != "Priced" {
		t.Errorf("dollar-bearing task should sort first, got %+v", tasks[0])
	}
	if _, hasUSD := tasks[1]["cost_usd"]; hasUSD {
		t.Errorf("estimate-only task must not report cost_usd: %+v", tasks[1])
	}
}

// fakePricer answers every need with fixed rates and records what it was
// asked.
type fakePricer struct {
	asked workflow.PricingNeeds
}

func (f *fakePricer) PriceVMs(_ context.Context, needs workflow.PricingNeeds) *workflow.PriceList {
	f.asked = needs
	list := workflow.NewPriceList()
	list.AsOf = time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	for _, m := range needs.Machines {
		list.SetMachine(m, workflow.MachineRate{PerHour: 0.85, GPUPerHour: 0.56, BuiltInGPUs: 1})
	}
	for _, g := range needs.GPUs {
		list.MissGPU(g, "not in the price list")
	}
	return list
}

// A machine Cromwell cannot price gets a list price of its own field, next
// to the server's own account of what it could not do.
func TestCostHandlerReportsTheListPriceWhereCromwellIsShort(t *testing.T) {
	s, e := window(2)
	wf := &workflow.Workflow{
		Status: workflow.StatusSucceeded,
		Calls: map[string][]workflow.Call{
			"WF.Priced": {{Name: "WF.Priced", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
				Start: s, End: e, VMCostPerHour: 0.5}},
			"WF.Variants": {{Name: "WF.Variants", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
				Start: s, End: e, VMStartTime: s, VMEndTime: e, VMCostPerHour: -1,
				MachineType: "g2-standard-8", GPUType: "nvidia-l4", GPUCount: 1, Zones: "us-east1-b"}},
		},
	}
	pricer := &fakePricer{}
	problem := "Couldn't find valid vmCostPerHour for WF.Variants.-1.1"
	h := NewCostHandler(&stubFetcher{wf: wf, apiProblems: []string{problem}}, pricer)

	out, err := h.Handle(context.Background(), types.Input{Action: "cost", WorkflowID: "wf-1"})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}
	if len(pricer.asked.Machines) != 1 || pricer.asked.Machines[0].Type != "g2-standard-8" {
		t.Errorf("pricer asked for %+v, want the one machine Cromwell could not price", pricer.asked.Machines)
	}

	data := out.Data.(map[string]any)
	if data["total_cost_usd"] != 1.0 {
		t.Errorf("total_cost_usd = %v, want 1.0: Cromwell's dollars are untouched", data["total_cost_usd"])
	}
	if data["list_price_total_usd"] != 2.7 {
		t.Errorf("list_price_total_usd = %v, want 2.7 (1.0 + 2h × 0.85)", data["list_price_total_usd"])
	}
	if data["gpu_total_usd"] != 1.12 || data["list_prices_as_of"] != "2026-12-16" {
		t.Errorf("gpu_total_usd = %v, list_prices_as_of = %v", data["gpu_total_usd"], data["list_prices_as_of"])
	}
	parts, _ := data["list_price_parts"].(map[string]any)
	if parts["cromwell_rates_usd"] != 1.0 || parts["machines_cromwell_could_not_price_usd"] != 1.7 || parts["machines_cromwell_could_not_price_attempts"] != 1 {
		t.Errorf("list_price_parts = %v, want Cromwell's $1.00 as it is and $1.70 for the machine it could not price", parts)
	}
	if gaps, ok := data["list_price_gaps"].([]map[string]string); !ok || len(gaps) != 1 {
		t.Errorf("list_price_gaps = %v, want the accelerator the pricer missed", data["list_price_gaps"])
	}
	if problems, ok := data["api_cost_problems"].([]string); !ok || len(problems) != 1 || problems[0] != problem {
		t.Errorf("api_cost_problems = %v, want the server's", data["api_cost_problems"])
	}

	tasks := data["tasks"].([]map[string]any)
	if tasks[0]["task"] != "Variants" || tasks[0]["list_price_usd"] != 1.7 {
		t.Errorf("first task = %+v, want Variants at a list price of 1.7", tasks[0])
	}
	if _, hasUSD := tasks[0]["cost_usd"]; hasUSD {
		t.Errorf("Cromwell had no dollars for Variants: %+v", tasks[0])
	}
	if _, estimated := tasks[0]["estimated_resource_hours"]; estimated {
		t.Errorf("a list-priced task is not a resource-hours guess: %+v", tasks[0])
	}
}

// When the list price has nothing to add, the answer is Cromwell's alone.
func TestCostHandlerOmitsAListPriceThatAgrees(t *testing.T) {
	s, e := window(2)
	wf := &workflow.Workflow{Calls: map[string][]workflow.Call{
		"WF.Priced": {{Name: "WF.Priced", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
			Start: s, End: e, VMCostPerHour: 0.5}},
	}}
	pricer := &fakePricer{}
	h := NewCostHandler(&stubFetcher{wf: wf, apiCost: 1.0}, pricer)

	out, err := h.Handle(context.Background(), types.Input{Action: "cost", WorkflowID: "wf-1"})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}
	if !pricer.asked.Empty() {
		t.Errorf("pricer asked for %+v, want nothing", pricer.asked)
	}
	data := out.Data.(map[string]any)
	for _, key := range []string{"list_price_total_usd", "list_price_note", "list_price_gaps"} {
		if _, present := data[key]; present {
			t.Errorf("%s reported though the list price agrees with Cromwell's", key)
		}
	}
	if _, present := data["tasks"].([]map[string]any)[0]["list_price_usd"]; present {
		t.Error("list_price_usd reported though it agrees with cost_usd")
	}
}

func TestPreemptionHandlerReportsChains(t *testing.T) {
	s, e := window(1)
	s2, e2 := window(2)
	wf := &workflow.Workflow{
		Calls: map[string][]workflow.Call{
			"WF.Flaky": {
				{Name: "WF.Flaky", ShardIndex: -1, Attempt: 1, Status: "RetryableFailure", Start: s, End: e,
					VMCostPerHour: 0.5, Preemptible: "3"},
				{Name: "WF.Flaky", ShardIndex: -1, Attempt: 2, Status: workflow.StatusSucceeded, Start: s2, End: e2,
					VMCostPerHour: 0.5, Preemptible: "3"},
			},
		},
	}
	h := NewPreemptionHandler(&stubFetcher{wf: wf})

	out, err := h.Handle(context.Background(), types.Input{Action: "preemption", WorkflowID: "wf-1"})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}

	data := out.Data.(map[string]any)
	if data["total_preemptions"] != 1 {
		t.Errorf("total_preemptions = %v, want 1", data["total_preemptions"])
	}
	if data["total_attempts"] != 2 {
		t.Errorf("total_attempts = %v, want 2", data["total_attempts"])
	}
}

// stubLogsRepo implements the subset of ports.WorkflowReader used by read_log.
type stubLogsRepo struct {
	logs map[string][]workflow.CallLog
}

func (s *stubLogsRepo) Query(ctx context.Context, f workflow.QueryFilter) (*workflow.QueryResult, error) {
	return nil, errors.New("not implemented")
}
func (s *stubLogsRepo) GetStatus(ctx context.Context, id string) (workflow.Status, error) {
	return "", errors.New("not implemented")
}
func (s *stubLogsRepo) GetMetadata(ctx context.Context, id string) (*workflow.Workflow, error) {
	return nil, errors.New("not implemented")
}
func (s *stubLogsRepo) GetOutputs(ctx context.Context, id string) (map[string]any, error) {
	return nil, errors.New("not implemented")
}
func (s *stubLogsRepo) GetLogs(ctx context.Context, id string) (map[string][]workflow.CallLog, error) {
	return s.logs, nil
}

func TestReadLogResolvesTaskAndTails(t *testing.T) {
	dir := t.TempDir()
	stderrPath := filepath.Join(dir, "stderr")
	var content strings.Builder
	for i := 1; i <= 150; i++ {
		content.WriteString("line\n")
	}
	content.WriteString("FATAL: out of memory\n")
	if err := os.WriteFile(stderrPath, []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	repo := &stubLogsRepo{logs: map[string][]workflow.CallLog{
		"WF.Align": {
			{Stderr: filepath.Join(dir, "attempt1-stderr"), Stdout: "x", Attempt: 1, ShardIndex: -1},
			{Stderr: stderrPath, Stdout: "x", Attempt: 2, ShardIndex: -1},
		},
	}}
	h := NewReadLogHandler(repo)

	// Short task name resolves the call; the latest attempt wins.
	out, err := h.Handle(context.Background(), types.Input{Action: "read_log", WorkflowID: "wf-1", Task: "Align", Lines: 10})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}
	data := out.Data.(map[string]any)
	if data["path"] != stderrPath {
		t.Errorf("path = %v, want the latest attempt's stderr", data["path"])
	}
	if data["total_lines"] != 151 || data["truncated"] != true {
		t.Errorf("tail accounting wrong: %+v", data)
	}
	if !strings.HasSuffix(data["content"].(string), "FATAL: out of memory") {
		t.Errorf("tail should end with the last line, got %q", data["content"])
	}
}

func TestReadLogUnknownTaskListsAvailable(t *testing.T) {
	repo := &stubLogsRepo{logs: map[string][]workflow.CallLog{
		"WF.Align": {{Stderr: "s", Attempt: 1, ShardIndex: -1}},
	}}
	h := NewReadLogHandler(repo)

	out, _ := h.Handle(context.Background(), types.Input{Action: "read_log", WorkflowID: "wf-1", Task: "Nope"})
	if out.Success {
		t.Fatal("unknown task should fail")
	}
	if !strings.Contains(out.Error, "WF.Align") {
		t.Errorf("error should list available tasks, got %q", out.Error)
	}
}

func TestReadLogDirectPathSkipsResolution(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "stderr")
	if err := os.WriteFile(p, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := NewReadLogHandler(nil) // repo unused when path is explicit

	out, err := h.Handle(context.Background(), types.Input{Action: "read_log", Path: p})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}
	if out.Data.(map[string]any)["content"] != "a\nb" {
		t.Errorf("content = %q", out.Data.(map[string]any)["content"])
	}
}

func TestTailLines(t *testing.T) {
	tail, total := tailLines("a\nb\nc\n", 2)
	if tail != "b\nc" || total != 3 {
		t.Errorf("tailLines = %q/%d, want b\\nc / 3", tail, total)
	}
	tail, total = tailLines("", 5)
	if tail != "" || total != 0 {
		t.Errorf("empty content should be 0 lines, got %q/%d", tail, total)
	}
}

// Cromwell names one problem per attempt it could not price: a large scatter
// would fill the model's context with near-copies.
func TestCostCapsTheServersProblems(t *testing.T) {
	s, e := time.Date(2026, 7, 6, 6, 0, 0, 0, time.UTC), time.Date(2026, 7, 6, 8, 0, 0, 0, time.UTC)
	wf := &workflow.Workflow{Status: workflow.StatusSucceeded, Calls: map[string][]workflow.Call{
		"WF.Priced": {{Name: "WF.Priced", ShardIndex: -1, Attempt: 1, Status: workflow.StatusSucceeded,
			Start: s, End: e, VMCostPerHour: 0.5}},
	}}
	problems := make([]string, 3000)
	for i := range problems {
		problems[i] = fmt.Sprintf("Couldn't find valid vmCostPerHour for WF.Variants.%d.1", i)
	}
	h := NewCostHandler(&stubFetcher{wf: wf, apiProblems: problems}, nil)

	out, err := h.Handle(context.Background(), types.Input{Action: "cost", WorkflowID: "wf-1"})
	if err != nil || !out.Success {
		t.Fatalf("Handle failed: err=%v out=%+v", err, out)
	}
	data := out.Data.(map[string]any)
	if got, ok := data["api_cost_problems"].([]string); !ok || len(got) != maxCostProblems || got[0] != problems[0] {
		t.Errorf("api_cost_problems = %d entries, want the first %d", len(got), maxCostProblems)
	}
	if data["api_cost_problem_count"] != 3000 {
		t.Errorf("api_cost_problem_count = %v, want 3000", data["api_cost_problem_count"])
	}
}
