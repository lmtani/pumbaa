package presenter

import (
	"io"
	"testing"
	"time"
)

// TestFormatTimeUsesTheLocalClock: Cromwell reports times in UTC; the CLI
// shows them on the local clock, as the history commands do.
func TestFormatTimeUsesTheLocalClock(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("-03", -3*60*60)
	t.Cleanup(func() { time.Local = old })

	p := New(io.Discard)
	if got := p.FormatTime(time.Date(2026, 12, 10, 18, 23, 5, 0, time.UTC)); got != "2026-12-10 15:23:05" {
		t.Errorf("FormatTime = %q, want 2026-12-10 15:23:05", got)
	}
	if got := p.FormatTime(time.Time{}); got != "-" {
		t.Errorf("FormatTime(zero) = %q, want -", got)
	}
}
