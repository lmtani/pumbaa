package debug

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/viewport"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
	"github.com/lmtani/pumbaa/internal/interfaces/tui/common"
)

// renderInputsModal renders the inputs modal.
func (m Model) renderInputsModal() string {
	return m.renderWorkflowModal(common.IconInputs, m.inputsModalViewport)
}

// renderOutputsModal renders the outputs modal.
func (m Model) renderOutputsModal() string {
	return m.renderWorkflowModal(common.IconOutputs, m.outputsModalViewport)
}

// renderOptionsModal renders the options modal.
func (m Model) renderOptionsModal() string {
	return m.renderWorkflowModal(common.IconOptions, m.optionsModalViewport)
}

func (m Model) renderWorkflowModal(icon string, vp viewport.Model) string {
	title := modalTitleStyle.Render(icon + " " + m.workflowModalTitle)
	content := renderModalViewportContent(vp.View(), vp.Width, false, "")
	return m.renderStandardModal(title, content, m.modalFooter())
}

// subworkflowCall returns the call behind a subworkflow node, nil for the
// root workflow. A subworkflow has no submitted files of its own: what it
// received and returned are its call's inputs and outputs, recorded in the
// parent's metadata whether or not the subworkflow itself has been loaded.
func subworkflowCall(node *TreeNode) *workflow.Call {
	if node != nil && node.Type == NodeTypeSubWorkflow {
		return node.CallData
	}
	return nil
}

// workflowInputs returns what the inputs modal shows for a workflow node: the
// inputs file as submitted for the root (raw when it is not a JSON object),
// the call's inputs for a subworkflow.
func (m Model) workflowInputs(node *TreeNode) (title string, values map[string]any, raw string) {
	if call := subworkflowCall(node); call != nil {
		return "Subworkflow Inputs: " + node.Name, call.Inputs, ""
	}
	title = "Workflow Inputs: " + m.metadata.Name
	if m.metadata.SubmittedInputs == "" {
		return title, nil, ""
	}
	if err := json.Unmarshal([]byte(m.metadata.SubmittedInputs), &values); err != nil {
		return title, nil, m.metadata.SubmittedInputs
	}
	return title, values, ""
}

// workflowOutputs returns what the outputs modal shows for a workflow node.
func (m Model) workflowOutputs(node *TreeNode) (title string, values map[string]any) {
	if call := subworkflowCall(node); call != nil {
		return "Subworkflow Outputs: " + node.Name, call.Outputs
	}
	return "Workflow Outputs: " + m.metadata.Name, m.metadata.Outputs
}

// workflowOptions returns what the options modal shows for a workflow node.
// Options are given once, at submission, and every subworkflow runs with the
// root's: on a subworkflow they are the root's, and the title says so.
func (m Model) workflowOptions(node *TreeNode) (title string, values map[string]any, raw string) {
	title = "Workflow Options: " + m.metadata.Name
	if subworkflowCall(node) != nil {
		title += " (inherited by " + node.Name + ")"
	}
	if m.metadata.SubmittedOptions == "" {
		return title, nil, ""
	}
	if err := json.Unmarshal([]byte(m.metadata.SubmittedOptions), &values); err != nil {
		return title, nil, m.metadata.SubmittedOptions
	}
	return title, values, ""
}

// formatValuesForModal lists values by name, skipping nulls; raw, when set,
// is shown as is (a submitted file that is not a JSON object).
func (m Model) formatValuesForModal(values map[string]any, raw string) string {
	if raw != "" {
		return modalValueStyle.Render(raw)
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for _, k := range keys {
		if values[k] == nil {
			continue
		}
		sb.WriteString(modalLabelStyle.Render(k) + "\n")
		sb.WriteString(formatValueForModal(values[k], m.width-16) + "\n\n")
	}
	return sb.String()
}
