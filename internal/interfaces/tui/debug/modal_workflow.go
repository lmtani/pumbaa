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
	title := m.standardModalTitle(icon + " " + m.workflowModalTitle)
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

// workflowModalContent is what an inputs, outputs or options modal shows for
// a workflow node, and what y copies from it.
type workflowModalContent struct {
	title  string
	values map[string]any
	raw    string // shown as it is: a submitted file that is not a JSON object
	// copyText is the submitted file as it was sent when the modal shows one,
	// else the listed values as JSON; copyLabel names it in the status bar.
	copyText  string
	copyLabel string
}

func (c workflowModalContent) empty() bool {
	return len(c.values) == 0 && c.raw == ""
}

// submittedFile reads a file given at submission: its values when it is a JSON
// object, else the text as it is.
func submittedFile(text string) (values map[string]any, raw string) {
	if text == "" {
		return nil, ""
	}
	if err := json.Unmarshal([]byte(text), &values); err != nil {
		return nil, text
	}
	return values, ""
}

// valuesJSON is how values that came from no file are copied.
func valuesJSON(values map[string]any) string {
	if len(values) == 0 {
		return "{}"
	}
	data, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(data)
}

// workflowInputs returns what the inputs modal shows for a workflow node: the
// inputs file as submitted for the root (raw when it is not a JSON object),
// the call's inputs for a subworkflow.
func (m Model) workflowInputs(node *TreeNode) workflowModalContent {
	if call := subworkflowCall(node); call != nil {
		return workflowModalContent{
			title:  "Subworkflow Inputs: " + node.Name,
			values: call.Inputs, copyText: valuesJSON(call.Inputs), copyLabel: "subworkflow inputs",
		}
	}
	values, raw := submittedFile(m.metadata.SubmittedInputs)
	return workflowModalContent{
		title:  "Workflow Inputs: " + m.metadata.Name,
		values: values, raw: raw, copyText: m.metadata.SubmittedInputs, copyLabel: "workflow inputs",
	}
}

// workflowOutputs returns what the outputs modal shows for a workflow node.
func (m Model) workflowOutputs(node *TreeNode) workflowModalContent {
	if call := subworkflowCall(node); call != nil {
		return workflowModalContent{
			title:  "Subworkflow Outputs: " + node.Name,
			values: call.Outputs, copyText: valuesJSON(call.Outputs), copyLabel: "subworkflow outputs",
		}
	}
	return workflowModalContent{
		title:  "Workflow Outputs: " + m.metadata.Name,
		values: m.metadata.Outputs, copyText: valuesJSON(m.metadata.Outputs), copyLabel: "workflow outputs",
	}
}

// workflowOptions returns what the options modal shows for a workflow node.
// Options are given once, at submission, and every subworkflow runs with the
// root's: on a subworkflow they are the root's, and the title says so.
func (m Model) workflowOptions(node *TreeNode) workflowModalContent {
	title := "Workflow Options: " + m.metadata.Name
	if subworkflowCall(node) != nil {
		title += " (inherited by " + node.Name + ")"
	}
	values, raw := submittedFile(m.metadata.SubmittedOptions)
	return workflowModalContent{
		title: title, values: values, raw: raw,
		copyText: m.metadata.SubmittedOptions, copyLabel: "workflow options",
	}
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
