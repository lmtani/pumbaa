package debug

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/lmtani/pumbaa/internal/domain/workflow"
)

func testModel(t *testing.T, width, height int) Model {
	t.Helper()

	wf := &workflow.Workflow{
		ID:     "11111111-2222-3333-4444-555555555555",
		Name:   "Tso500SomaticAnalysis",
		Status: workflow.StatusSucceeded,
	}
	m := NewModel(wf, nil, nil, nil, nil)

	updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	resized, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update returned %T, want Model", updated)
	}
	return resized
}

// TestViewFillsTerminalExactly guards the layout math: header bar, panels and
// footer must add up to exactly the terminal height. A single extra line
// pushes the header bar off the top of the screen (regression: the details
// title used a style with MarginBottom, hiding the header with name/cost).
func TestViewFillsTerminalExactly(t *testing.T) {
	sizes := []struct{ w, h int }{
		{80, 24},
		{120, 40},
		{60, 16},
		{160, 64},
	}

	for _, size := range sizes {
		m := testModel(t, size.w, size.h)
		view := m.View()

		if got := lipgloss.Height(view); got != size.h {
			t.Errorf("View() at %dx%d has height %d, want %d", size.w, size.h, got, size.h)
		}
		if got := lipgloss.Width(view); got > size.w {
			t.Errorf("View() at %dx%d has width %d, want <= %d", size.w, size.h, got, size.w)
		}
	}
}

// TestModalsFitTheTerminal guards the modals' height budget the way
// TestViewFillsTerminalExactly guards the screen's: BubbleTea keeps the last
// lines of a view taller than the terminal, so a single extra line costs the
// modal its top border, and more cost its title.
func TestModalsFitTheTerminal(t *testing.T) {
	long := strings.Repeat("a line of content\n", 300)
	modals := map[string]ModalKind{
		"log": ModalLog, "inputs": ModalInputs, "outputs": ModalOutputs, "options": ModalOptions,
		"call inputs": ModalCallInputs, "call outputs": ModalCallOutputs, "command": ModalCallCommand,
		"batch logs": ModalBatchLogs, "failure summary": ModalFailureSummary, "error": ModalError, "cost": ModalCost,
	}
	for _, size := range []struct{ w, h int }{{80, 24}, {120, 40}, {160, 64}} {
		for name, kind := range modals {
			m := testModel(t, size.w, size.h)
			m.activeModal = kind
			m.logModalContent = long
			m.resizeActiveModal()
			for _, vp := range []*viewport.Model{
				&m.inputsModalViewport, &m.outputsModalViewport, &m.optionsModalViewport,
				&m.callInputsViewport, &m.callOutputsViewport, &m.callCommandViewport,
				&m.batchLogsViewport, &m.failureSummaryViewport, &m.errorModalViewport, &m.costViewport,
			} {
				vp.SetContent(long)
			}

			if got := lipgloss.Height(m.View()); got != size.h {
				t.Errorf("%s modal at %dx%d has height %d, want %d", name, size.w, size.h, got, size.h)
			}
		}
	}
}

// A title or a footer that wraps adds a line the height budget does not count:
// a long workflow name in the title, a long message next to the key hints.
func TestModalTitlesAndFootersStayOnOneLine(t *testing.T) {
	name := strings.Repeat("GermlineVariantCalling", 6)
	modals := map[string]ModalKind{
		"inputs": ModalInputs, "outputs": ModalOutputs, "options": ModalOptions,
		"call inputs": ModalCallInputs, "call outputs": ModalCallOutputs, "command": ModalCallCommand,
		"error": ModalError,
	}
	for _, size := range []struct{ w, h int }{{60, 20}, {80, 24}, {100, 30}, {160, 64}} {
		for label, kind := range modals {
			for _, status := range []string{"", "✓ Copied subworkflow outputs!", "✗ Copy failed: " + name} {
				m := testModel(t, size.w, size.h)
				m.activeModal = kind
				m.workflowModalTitle = "Workflow Options: " + name + " (inherited by " + name + ")"
				m.nodes[m.cursor].Name = name
				m.statusMessage = status
				m.resizeActiveModal()

				view := m.View()
				if got := lipgloss.Height(view); got != size.h {
					t.Errorf("%s modal at %dx%d with status %q has height %d, want %d", label, size.w, size.h, status, got, size.h)
				}
				if got := lipgloss.Width(view); got > size.w {
					t.Errorf("%s modal at %dx%d with status %q has width %d", label, size.w, size.h, status, got)
				}
				if status != "" && !strings.Contains(view, status[:len("✓ Copied")]) {
					t.Errorf("%s modal at %dx%d lost the status message %q", label, size.w, size.h, status)
				}
			}
		}
	}
}

// TestWorkflowPanelShowsTheLocalNote covers the run's description in the
// workflow panel, including the wrapping a long one needs.
func TestWorkflowPanelShowsTheLocalNote(t *testing.T) {
	m := testModel(t, 100, 30)
	updated, _ := m.Update(runNoteLoadedMsg{
		description: "reprocessing the January cohort after the reference panel was rebuilt, to check whether the ancestry step still disagrees with the clinical call",
	})
	m, ok := updated.(Model)
	if !ok {
		t.Fatalf("Update returned %T, want Model", updated)
	}

	view := m.View()
	if !strings.Contains(view, "Note") {
		t.Error("workflow panel has no Note section")
	}
	if !strings.Contains(view, "reprocessing the January cohort") {
		t.Error("workflow panel does not show the note")
	}
	if got := lipgloss.Height(view); got != 30 {
		t.Errorf("view height %d, want 30 — a long note must wrap inside the panel, not grow it", got)
	}
	if got := lipgloss.Width(view); got > 100 {
		t.Errorf("view width %d, want <= 100", got)
	}
}

// TestWorkflowPanelWithoutANoteHasNoSection keeps the panel quiet for runs
// nobody wrote about, which is most of them.
func TestWorkflowPanelWithoutANoteHasNoSection(t *testing.T) {
	m := testModel(t, 100, 30)

	if strings.Contains(m.View(), "Note") {
		t.Error("Note section rendered for a run with no local record")
	}
}

func TestNoteWrapWidthHasAFloor(t *testing.T) {
	if got := noteWrapWidth(10); got != 20 {
		t.Errorf("noteWrapWidth(10) = %d, want the floor of 20", got)
	}
	if got := noteWrapWidth(60); got != 54 {
		t.Errorf("noteWrapWidth(60) = %d, want the panel width less its padding", got)
	}
}

// TestHelpScrollsWithinTheTerminal: the help text is longer than most
// terminals are tall. It used to be drawn whole, so the terminal kept its
// bottom and the title and first sections were never seen.
func TestHelpScrollsWithinTheTerminal(t *testing.T) {
	press := func(m Model, msg tea.KeyMsg) Model {
		updated, _ := m.Update(msg)
		return updated.(Model)
	}
	question := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")}

	m := press(testModel(t, 80, 24), question)
	view := m.View()
	if got := lipgloss.Height(view); got != 24 {
		t.Fatalf("help at 80x24 has height %d, want 24", got)
	}
	if !strings.Contains(view, "? Help") || !strings.Contains(view, "Navigation") || !strings.Contains(view, "↑↓ scroll") {
		t.Errorf("the help should open at its top, saying it scrolls:\n%s", view)
	}
	if strings.Contains(view, "Close modal") {
		t.Errorf("the last line cannot fit at 80x24:\n%s", view)
	}

	for range 80 {
		m = press(m, tea.KeyMsg{Type: tea.KeyDown})
	}
	if view := m.View(); !strings.Contains(view, "Close modal") || lipgloss.Height(view) != 24 {
		t.Errorf("scrolling should reach the end, within the terminal:\n%s", view)
	}

	// Resized to a tall terminal, all of it shows and nothing scrolls.
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 80})
	m = updated.(Model)
	view = m.View()
	if !strings.Contains(view, "? Help") || !strings.Contains(view, "Close modal") || strings.Contains(view, "↑↓ scroll") {
		t.Errorf("at 120x80 the whole help fits:\n%s", view)
	}
	if got := lipgloss.Height(view); got != 80 {
		t.Errorf("help at 120x80 has height %d, want 80", got)
	}

	if m = press(m, question); m.activeModal != ModalNone {
		t.Error("? closes the help")
	}
}
