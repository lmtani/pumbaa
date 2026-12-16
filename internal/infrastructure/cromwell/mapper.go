package cromwell

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

// mapMetadataToWorkflow converts a metadata response to a domain Workflow.
func (c *Client) mapMetadataToWorkflow(m *metadataResponse) *workflow.Workflow {
	return mapMetadataResponseToWorkflow(m)
}

// mapMetadataResponseToWorkflow converts a metadata response to a domain Workflow.
// This is the internal function that can be used without a Client instance.
func mapMetadataResponseToWorkflow(m *metadataResponse) *workflow.Workflow {
	wf := &workflow.Workflow{
		ID:          m.ID,
		Name:        m.WorkflowName,
		Status:      workflow.Status(m.Status),
		Start:       m.Start,
		End:         m.End,
		SubmittedAt: m.Submission,
		Labels:      m.Labels,
		Inputs:      m.Inputs,
		Outputs:     m.Outputs,
		Calls:       make(map[string][]workflow.Call),
		Failures:    make([]workflow.Failure, 0),

		// Detailed fields
		WorkflowRoot:            m.WorkflowRoot,
		WorkflowLog:             m.WorkflowLog,
		WorkflowLanguage:        m.ActualWorkflowLanguage,
		WorkflowLanguageVersion: m.ActualWorkflowLanguageVersion,
	}

	// Map submitted files
	if m.SubmittedFiles != nil {
		wf.SubmittedWorkflow = m.SubmittedFiles.Workflow
		wf.SubmittedInputs = m.SubmittedFiles.Inputs
		wf.SubmittedOptions = m.SubmittedFiles.Options
	}

	// Map calls with all detailed fields
	for callName, calls := range m.Calls {
		wf.Calls[callName] = make([]workflow.Call, 0, len(calls))
		for _, call := range calls {
			wf.Calls[callName] = append(wf.Calls[callName], mapCallMetadataToCall(callName, &call))
		}
	}

	// Map failures
	wf.Failures = mapFailures(m.Failures)

	return wf
}

// mapCallMetadataToCall converts a callMetadata to a domain Call with all fields.
func mapCallMetadataToCall(callName string, call *callMetadata) workflow.Call {
	c := workflow.Call{
		// Identification
		Name:       callName,
		ShardIndex: call.ShardIndex,
		Attempt:    call.Attempt,
		JobID:      call.JobID,

		// Status
		Status:        workflow.Status(call.ExecutionStatus),
		BackendStatus: call.BackendStatus,
		ReturnCode:    call.ReturnCode,

		// Timing
		Start:       call.Start,
		End:         call.End,
		VMStartTime: call.VMStartTime,
		VMEndTime:   call.VMEndTime,

		// Execution
		Backend:           call.Backend,
		CommandLine:       call.CommandLine,
		CallRoot:          call.CallRoot,
		RuntimeAttributes: call.RuntimeAttributes,

		// Logs
		Stdout:        call.Stdout,
		Stderr:        call.Stderr,
		MonitoringLog: call.MonitoringLog,

		// Docker
		DockerImageUsed: call.DockerImageUsed,
		DockerSize:      formatBytes(parseDockerSize(call.CompressedDockerSize)),

		// Cost
		VMCostPerHour: call.VMCostPerHour,

		// Inputs/Outputs
		Inputs:  call.Inputs,
		Outputs: call.Outputs,

		// Labels
		Labels: call.Labels,

		// Failures
		Failures: mapFailures(call.Failures),

		// SubWorkflow
		SubWorkflowID: call.SubWorkflowID,
	}

	// Map runtime attributes to convenience fields
	if call.RuntimeAttributes != nil {
		if cpu, ok := call.RuntimeAttributes["cpu"].(string); ok {
			c.CPU = cpu
		} else if cpuNum, ok := call.RuntimeAttributes["cpu"].(float64); ok {
			c.CPU = fmt.Sprintf("%v", cpuNum)
		}
		if mem, ok := call.RuntimeAttributes["memory"].(string); ok {
			c.Memory = mem
		}
		if disk, ok := call.RuntimeAttributes["disks"].(string); ok {
			c.Disk = disk
		}
		if preempt, ok := call.RuntimeAttributes["preemptible"].(string); ok {
			c.Preemptible = preempt
		} else if preemptNum, ok := call.RuntimeAttributes["preemptible"].(float64); ok {
			c.Preemptible = fmt.Sprintf("%v", preemptNum)
		}
		if zones, ok := call.RuntimeAttributes["zones"].(string); ok {
			c.Zones = zones
		}
		if machine, ok := call.RuntimeAttributes["predefinedMachineType"].(string); ok {
			c.MachineType = machine
		}
		// Cromwell reports the accelerator only when the task asks for one.
		if gpuType, ok := call.RuntimeAttributes["gpuType"].(string); ok {
			c.GPUType = gpuType
			// A task that names an accelerator and no count gets one.
			c.GPUCount = 1
			if n, ok := runtimeInt(call.RuntimeAttributes["gpuCount"]); ok {
				c.GPUCount = n
			}
		}
		if docker, ok := call.RuntimeAttributes["docker"].(string); ok {
			c.DockerImage = docker
		}
	}

	c.RanPreemptible = ranPreemptible(call.Preemptible, c.Preemptible, c.Attempt)

	// Map call caching
	if call.CallCaching != nil {
		c.CacheHit = call.CallCaching.Hit
		c.CacheResult = call.CallCaching.Result
		c.CacheMode = call.CallCaching.EffectiveCallCachingMode
		c.AllowResultReuse = call.CallCaching.AllowResultReuse
		if len(call.CallCaching.Hashes) > 0 {
			c.Fingerprint = workflow.FlattenHashes(call.CallCaching.Hashes)
		}
	}

	// Map execution events
	c.ExecutionEvents = mapExecutionEvents(call.ExecutionEvents)

	// Map subworkflow metadata recursively
	if call.SubWorkflowMetadata != nil {
		c.SubWorkflowMetadata = mapMetadataResponseToWorkflow(call.SubWorkflowMetadata)
	}

	return c
}

// mapExecutionEvents converts execution event metadata to domain events.
func mapExecutionEvents(events []executionEventMeta) []workflow.ExecutionEvent {
	result := make([]workflow.ExecutionEvent, 0, len(events))
	for _, e := range events {
		result = append(result, workflow.ExecutionEvent{
			Description: e.Description,
			Start:       parseTimeString(e.StartTime),
			End:         parseTimeString(e.EndTime),
		})
	}
	return result
}

// mapFailures converts failure metadata to domain failures.
func mapFailures(failures []failureMetadata) []workflow.Failure {
	result := make([]workflow.Failure, 0, len(failures))
	for _, f := range failures {
		result = append(result, workflow.Failure{
			Message:  f.Message,
			CausedBy: mapFailures(f.CausedBy),
		})
	}
	return result
}

// ParseDetailedMetadata parses raw JSON metadata into a domain Workflow.
// This is the detailed version used for debugging and analysis.
func ParseDetailedMetadata(data []byte) (*workflow.Workflow, error) {
	var m metadataResponse
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return mapMetadataResponseToWorkflow(&m), nil
}

// --- Helper Functions ---

// parseTimeString parses a time string in RFC3339 format.
func parseTimeString(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t, _ = time.Parse("2006-01-02T15:04:05.000Z", s)
	}
	return t
}

// formatBytes formats bytes into a human-readable string.
func formatBytes(b int64) string {
	if b == 0 {
		return ""
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// parseDockerSize parses compressed docker size from interface{} (can be string or number).
func parseDockerSize(v any) int64 {
	if v == nil {
		return 0
	}
	switch val := v.(type) {
	case float64:
		return int64(val)
	case int64:
		return val
	case int:
		return int64(val)
	case string:
		if val == "" {
			return 0
		}
		// Parse string as int64
		var result int64
		for _, c := range val {
			if c < '0' || c > '9' {
				break
			}
			result = result*10 + int64(c-'0')
		}
		return result
	default:
		return 0
	}
}

// runtimeInt reads a runtime attribute that is a whole number. Cromwell
// reports them as strings; a number is accepted too.
func runtimeInt(v any) (int, bool) {
	switch n := v.(type) {
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		return i, err == nil
	case float64:
		return int(n), true
	}
	return 0, false
}

// ranPreemptible tells whether an attempt ran on a spot VM. Cromwell says so
// per attempt; when it does not, the attempts within the task's preemptible
// allowance are the ones that did.
func ranPreemptible(reported any, allowance string, attempt int) bool {
	switch v := reported.(type) {
	case bool:
		return v
	case string:
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return attempt >= 1 && attempt <= workflow.ParseMaxPreemptible(allowance)
}
