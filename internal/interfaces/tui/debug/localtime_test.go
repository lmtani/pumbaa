package debug

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the daylight-saving test needs a real zone wherever it runs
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
	if got, want := timelineTicks(start, 72*time.Hour, 24*time.Hour)[0], time.Date(2026, 12, 11, 0, 0, 0, 0, brasilia); !got.Equal(want) {
		t.Errorf("first day tick at -03:00 = %v, want %v", got, want)
	}
	labels, _ := timelineAxis(start, 72*time.Hour, 40)
	if strings.Contains(labels, "10 Dec") || !strings.Contains(labels, "11 Dec") || !strings.Contains(labels, "13 Dec") {
		t.Errorf("day ticks at -03:00 = %q, want 11 Dec onwards", labels)
	}

	// A half-hour offset keeps hourly ticks on the hour: the run goes from
	// 23:53 to 09:53 on the local clock.
	inZone(t, india)
	if got, want := timelineTicks(start, 10*time.Hour, time.Hour)[0], time.Date(2026, 12, 11, 0, 0, 0, 0, india); !got.Equal(want) {
		t.Errorf("first hour tick at +05:30 = %v, want %v", got, want)
	}
	labels, _ = timelineAxis(start, 10*time.Hour, 100)
	if strings.Contains(labels, ":30") || !strings.Contains(labels, "11 Dec") || !strings.Contains(labels, "09:00") {
		t.Errorf("hour ticks at +05:30 = %q, want round local hours from the local midnight to 09:00", labels)
	}
}

// Ticks counted in elapsed time from the first one drift an hour when the
// clock changes under the run: day ticks at 23:00 carrying the day before's
// date, six-hour ticks on odd hours and a midnight that never gets its date.
func TestTimelineAxisKeepsRoundTimesAcrossADaylightSavingChange(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	inZone(t, newYork)

	// Clocks go back on 1 Nov 2026: that day has 25 hours.
	fall := time.Date(2026, 10, 30, 18, 0, 0, 0, newYork)
	for _, tick := range timelineTicks(fall, 6*24*time.Hour, 24*time.Hour) {
		if h, m, _ := tick.Clock(); h != 0 || m != 0 {
			t.Errorf("day tick at %s, want local midnight", tick.Format("02 Jan 15:04"))
		}
	}
	labels, _ := timelineAxis(fall, 6*24*time.Hour, 60)
	if got, want := strings.Join(strings.Fields(labels), ","), "31,Oct,01,Nov,02,Nov,03,Nov,04,Nov,05,Nov"; got != want {
		t.Errorf("day labels across the fall change = %q, want each date once", labels)
	}

	// Clocks go forward on 8 Mar 2026: that day has 23 hours.
	spring := time.Date(2026, 3, 7, 20, 0, 0, 0, newYork)
	var clocks []string
	for _, tick := range timelineTicks(spring, 30*time.Hour, 6*time.Hour) {
		clocks = append(clocks, tick.Format("02 15:04"))
	}
	if got, want := strings.Join(clocks, " "), "08 00:00 08 06:00 08 12:00 08 18:00 09 00:00"; got != want {
		t.Errorf("six-hour ticks across the spring change = %q, want %q", got, want)
	}
	labels, _ = timelineAxis(spring, 30*time.Hour, 60)
	if got, want := strings.Join(strings.Fields(labels), " "), "08 Mar 06:00 12:00 18:00 09 Mar"; got != want {
		t.Errorf("labels across the spring change = %q, want %q", labels, want)
	}

	// Hourly ticks skip the hour that does not exist and never go back.
	var previous time.Time
	for _, tick := range timelineTicks(spring, 12*time.Hour, time.Hour) {
		if !tick.After(previous) {
			t.Errorf("tick %s does not come after %s", tick, previous)
		}
		if _, m, s := tick.Clock(); m != 0 || s != 0 {
			t.Errorf("hourly tick at %s, want on the hour", tick.Format("15:04:05"))
		}
		previous = tick
	}
}
