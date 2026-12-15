package debug

import (
	"strings"
	"testing"
	"time"
)

// inZone runs the rest of the test with loc as the local time zone.
func inZone(t *testing.T, loc *time.Location) {
	t.Helper()
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
}

var (
	brasilia = time.FixedZone("-03", -3*60*60)
	india    = time.FixedZone("+0530", 5*60*60+30*60)
)

// Cromwell reports times in UTC; the screen shows them on the local clock, as
// the run history does.
func TestTimesShowOnTheLocalClock(t *testing.T) {
	inZone(t, brasilia)
	m, _ := depsModel(t)
	m = loadSub(t, m)
	selectNamed(t, &m, "Merge") // ran 19:01 → 19:19 UTC, after Align[1] ended at 19:00

	details := m.renderDetailsContent(m.selectedNode())
	for _, want := range []string{"16:01:00", "16:19:00", "ended 16:00:00"} {
		if !strings.Contains(details, want) {
			t.Errorf("details lack the local %q:\n%s", want, details)
		}
	}
	if strings.Contains(details, "19:01:00") {
		t.Errorf("details show the UTC start:\n%s", details)
	}

	m, cmd := openTimeline(t, m, m.tree)
	m = settle(m, cmd)
	view := m.View()
	for _, want := range []string{"10 Dec 15:00 → 10 Dec 16:40", "16:01:00→16:19:00"} {
		if !strings.Contains(view, want) {
			t.Errorf("the timeline lacks the local %q:\n%s", want, view)
		}
	}
}

func TestTimelineAxisTicksOnTheLocalClock(t *testing.T) {
	start := time.Date(2026, 12, 10, 18, 23, 0, 0, time.UTC)

	// Day ticks sit on local midnights: counted from UTC, the first one would
	// fall at 21:00 on the 10th and be labeled with that date.
	inZone(t, brasilia)
	if got, want := firstTick(start, 24*time.Hour), time.Date(2026, 12, 11, 0, 0, 0, 0, brasilia); !got.Equal(want) {
		t.Errorf("first day tick at -03:00 = %v, want %v", got, want)
	}
	labels, _ := timelineAxis(start, 72*time.Hour, 40)
	if strings.Contains(labels, "10 Dec") || !strings.Contains(labels, "11 Dec") || !strings.Contains(labels, "13 Dec") {
		t.Errorf("day ticks at -03:00 = %q, want 11 Dec onwards", labels)
	}

	// A half-hour offset keeps hourly ticks on the hour: the run goes from
	// 23:53 to 09:53 on the local clock.
	inZone(t, india)
	if got, want := firstTick(start, time.Hour), time.Date(2026, 12, 11, 0, 0, 0, 0, india); !got.Equal(want) {
		t.Errorf("first hour tick at +05:30 = %v, want %v", got, want)
	}
	labels, _ = timelineAxis(start, 10*time.Hour, 100)
	if strings.Contains(labels, ":30") || !strings.Contains(labels, "11 Dec") || !strings.Contains(labels, "09:00") {
		t.Errorf("hour ticks at +05:30 = %q, want round local hours from the local midnight to 09:00", labels)
	}
}
