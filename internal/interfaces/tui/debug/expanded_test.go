package debug

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func escape(m Model) Model {
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	return updated.(Model)
}

// The cost breakdown and the timeline need the same thing, the subworkflows
// the tree has not loaded: whichever is opened first fetches it, once, and
// the other uses it. The dependencies are refined from it too.
func TestCostAndTimelineShareOneFetch(t *testing.T) {
	for _, costFirst := range []bool{true, false} {
		m, fetcher := depsModel(t)

		openCost := func(m Model) Model { return pressKey(t, m, "$") }
		openTL := func(m Model) Model {
			m, cmd := openTimeline(t, m, m.tree)
			return settle(m, cmd)
		}
		first, second := openCost, openTL
		if !costFirst {
			first, second = openTL, openCost
		}
		m = escape(first(m))

		if e := m.deps.Executions["Main.Sub[-1]/Sub.Merge[-1]"]; e == nil {
			t.Errorf("costFirst=%v: the fetched metadata should refine the dependencies down to Sub's tasks", costFirst)
		}

		m = second(m)
		if len(fetcher.fetches) != 1 || fetcher.fetches[0] != "main expand=true" {
			t.Errorf("costFirst=%v: fetches = %v, want the expanded root once", costFirst, fetcher.fetches)
		}

		cost := m.buildCostContent()
		if !strings.Contains(cost, "Merge") || strings.Contains(cost, "not included") || strings.Contains(cost, "Loading") {
			t.Errorf("costFirst=%v: the breakdown should include Sub's tasks:\n%s", costFirst, cost)
		}
		m = openTL(escape(m))
		if text := timelineText(m); !strings.Contains(text, "Merge") || strings.Contains(text, "not loaded") {
			t.Errorf("costFirst=%v: the timeline should draw Sub's tasks:\n%s", costFirst, text)
		}
	}
}

// A failed fetch is not retried while the modal redraws, only when a modal
// is opened again — the cost one or the timeline, since they share it.
func TestFailedExpandedFetchRetriesOnTheNextOpen(t *testing.T) {
	m, fetcher := depsModel(t)
	delete(fetcher.expanded, "main")

	m = pressKey(t, m, "$")
	if cost := m.buildCostContent(); !strings.Contains(cost, "Could not load subworkflow costs") {
		t.Errorf("the cost modal should say the fetch failed:\n%s", cost)
	}
	updated, cmd := m.Update(tea.WindowSizeMsg{Width: 150, Height: 45})
	m = settle(updated.(Model), cmd)
	if len(fetcher.fetches) != 1 {
		t.Errorf("a redraw retried the fetch: %v", fetcher.fetches)
	}

	m, cmd = openTimeline(t, escape(m), m.tree)
	if cmd == nil {
		t.Fatal("opening the timeline should try again")
	}
	m = settle(m, cmd)
	if len(fetcher.fetches) != 2 || !strings.Contains(timelineText(m), "Could not load subworkflows") {
		t.Errorf("fetches = %v, timeline:\n%s", fetcher.fetches, timelineText(m))
	}
}
