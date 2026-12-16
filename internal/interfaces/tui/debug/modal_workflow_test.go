package debug

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// workflowModalFixture: the root was submitted with an inputs and an options
// file and has its own output; Sub is a subworkflow call with inputs and
// outputs of its own, loaded or not.
func workflowModalFixture(t *testing.T, loaded bool) Model {
	t.Helper()
	wf, fetcher := depsFixture()
	wf.SubmittedInputs = `{"Main.reads": "gs://in/reads"}`
	wf.SubmittedOptions = `{"final_workflow_outputs_dir": "gs://out"}`
	wf.Outputs = map[string]any{"Main.report": "gs://run/report"}
	m := timelineTestModel(t, wf, fetcher, 120, 40)
	if loaded {
		m = loadSub(t, m)
	}
	return m
}

// openOn presses a quick-action key with the named node selected and returns
// the open modal's title and content.
func openOn(t *testing.T, m Model, node, key string) (view string, status string) {
	t.Helper()
	selectNamed(t, &m, node)
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	m = updated.(Model)
	if m.activeModal == ModalNone {
		return "", m.statusMessage
	}
	return m.View(), m.statusMessage
}

func TestWorkflowModalsOnASubworkflowShowItsOwnValues(t *testing.T) {
	for _, loaded := range []bool{false, true} {
		m := workflowModalFixture(t, loaded)

		inputs, _ := openOn(t, m, "Sub", "1")
		if !strings.Contains(inputs, "Subworkflow Inputs: Sub") || !strings.Contains(inputs, "gs://run/prep/x") {
			t.Errorf("loaded=%v: the inputs modal on Sub should list the call's inputs:\n%s", loaded, inputs)
		}
		if strings.Contains(inputs, "gs://in/reads") {
			t.Errorf("loaded=%v: the inputs modal on Sub shows the root's submitted inputs", loaded)
		}

		outputs, _ := openOn(t, m, "Sub", "2")
		if !strings.Contains(outputs, "Subworkflow Outputs: Sub") || !strings.Contains(outputs, "gs://run/sub/merge/m") {
			t.Errorf("loaded=%v: the outputs modal on Sub should list the call's outputs:\n%s", loaded, outputs)
		}
		if strings.Contains(outputs, "gs://run/report") {
			t.Errorf("loaded=%v: the outputs modal on Sub shows the root's outputs", loaded)
		}

		options, _ := openOn(t, m, "Sub", "3")
		if !strings.Contains(options, "inherited by Sub") || !strings.Contains(options, "gs://out") {
			t.Errorf("loaded=%v: options on Sub are the root's, said to be inherited:\n%s", loaded, options)
		}
	}
}

func TestWorkflowModalsOnTheRoot(t *testing.T) {
	m := workflowModalFixture(t, false)

	inputs, _ := openOn(t, m, "Main", "1")
	if !strings.Contains(inputs, "Workflow Inputs: Main") || !strings.Contains(inputs, "gs://in/reads") {
		t.Errorf("the root's inputs are the submitted file:\n%s", inputs)
	}
	outputs, _ := openOn(t, m, "Main", "2")
	if !strings.Contains(outputs, "gs://run/report") {
		t.Errorf("the root's outputs:\n%s", outputs)
	}
	options, _ := openOn(t, m, "Main", "3")
	if !strings.Contains(options, "Workflow Options: Main") || strings.Contains(options, "inherited") {
		t.Errorf("the root's options:\n%s", options)
	}

	m.metadata.SubmittedOptions = ""
	if view, status := openOn(t, m, "Main", "3"); view != "" || status != "No options available" {
		t.Errorf("without options no modal opens, got status %q", status)
	}
}

// modalOn presses a quick-action key with the named node selected and returns
// the model with the modal open.
func modalOn(t *testing.T, m Model, node, key string) Model {
	t.Helper()
	selectNamed(t, &m, node)
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
	m = updated.(Model)
	if m.activeModal == ModalNone {
		t.Fatalf("%s on %s opened no modal: %q", key, node, m.statusMessage)
	}
	return m
}

// y copied the root's submitted inputs and outputs whatever the modal listed:
// on a subworkflow the clipboard got another workflow's values.
func TestCopyOnAWorkflowModalCopiesWhatItShows(t *testing.T) {
	for _, loaded := range []bool{false, true} {
		m := workflowModalFixture(t, loaded)
		call := treeNode(t, m, "Sub").CallData

		for key, want := range map[string]struct {
			values map[string]any
			label  string
		}{
			"1": {call.Inputs, "subworkflow inputs"},
			"2": {call.Outputs, "subworkflow outputs"},
		} {
			opened := modalOn(t, m, "Sub", key)
			var copied map[string]any
			if err := json.Unmarshal([]byte(opened.workflowModalCopy), &copied); err != nil {
				t.Fatalf("loaded=%v key %s: y would not copy JSON: %v\n%s", loaded, key, err, opened.workflowModalCopy)
			}
			if !reflect.DeepEqual(copied, want.values) {
				t.Errorf("loaded=%v key %s: y would copy %v, the modal lists %v", loaded, key, copied, want.values)
			}
			if opened.workflowModalCopyAs != want.label {
				t.Errorf("loaded=%v key %s: copied as %q, want %q", loaded, key, opened.workflowModalCopyAs, want.label)
			}
		}

		// Options are the root's on a subworkflow too, and so is the copy.
		if got := modalOn(t, m, "Sub", "3").workflowModalCopy; got != m.metadata.SubmittedOptions {
			t.Errorf("loaded=%v: y on Sub's options would copy %q, want the submitted file", loaded, got)
		}
	}
}

// On the root the submitted file is copied as it was sent, not re-encoded.
func TestCopyOnTheRootsModalsCopiesTheSubmittedFiles(t *testing.T) {
	m := workflowModalFixture(t, false)

	inputs := modalOn(t, m, "Main", "1")
	if inputs.workflowModalCopy != m.metadata.SubmittedInputs || inputs.workflowModalCopyAs != "workflow inputs" {
		t.Errorf("y on the root's inputs would copy %q as %q", inputs.workflowModalCopy, inputs.workflowModalCopyAs)
	}
	outputs := modalOn(t, m, "Main", "2")
	if !strings.Contains(outputs.workflowModalCopy, "gs://run/report") || outputs.workflowModalCopyAs != "workflow outputs" {
		t.Errorf("y on the root's outputs would copy %q as %q", outputs.workflowModalCopy, outputs.workflowModalCopyAs)
	}
	options := modalOn(t, m, "Main", "3")
	if options.workflowModalCopy != m.metadata.SubmittedOptions || options.workflowModalCopyAs != "workflow options" {
		t.Errorf("y on the root's options would copy %q as %q", options.workflowModalCopy, options.workflowModalCopyAs)
	}
}
