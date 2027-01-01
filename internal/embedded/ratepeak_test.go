package embedded

import (
	"sync/atomic"
	"testing"
	"time"
)

// rate_max_mib_s and rate_up_max_mib_s: the highest total of the speeds of
// the samples of the minute just gone, on the line of the memory; taken
// again from 0 at every minute, also a minute with no line, so a line never
// tells a peak of hours before.
func TestRatePeakOfTheMinuteOnTheLineOfTheMemory(t *testing.T) {
	quietBrake(t)
	fakeMemory(t)
	rec := recordLog(t)
	start := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	e, err := newEngineWith(testConfig(t), now, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	w := newMemoryWatch()
	lines := func() [][2]string {
		var out [][2]string
		rec.mu.Lock()
		defer rec.mu.Unlock()
		for _, r := range rec.recs {
			if r.Message == "embedded: memory" {
				out = append(out, [2]string{recAttr(r, "rate_max_mib_s"), recAttr(r, "rate_up_max_mib_s")})
			}
		}
		return out
	}
	minute := func(m int) {
		clock.Store(start.Add(time.Duration(m) * time.Minute).UnixNano())
		e.memoryMinute(w)
	}
	// three samples in the minute: the line tells the highest of each
	e.peaks.note(100<<20, 2<<20)
	e.peaks.note(231<<20+400<<10, 1<<20)
	e.peaks.note(50<<20, 12<<20)
	minute(1)
	if got := lines(); len(got) != 1 || got[0] != [2]string{"231.4", "12"} {
		t.Fatalf("first line: %v, want 231.4 and 12", got)
	}
	// a peak in a minute with no line (at rest: a line an hour after the
	// last) is not on the line of the next hour
	e.peaks.note(300<<20, 30<<20)
	minute(2)
	for m := 3; m <= 61; m++ {
		minute(m)
	}
	if got := lines(); len(got) != 2 || got[1] != [2]string{"0", "0"} {
		t.Errorf("line an hour after a peak in a minute without a line: %v, want 0 and 0", got)
	}
	if d, u := e.peaks.take(); d != 0 || u != 0 {
		t.Errorf("after the minute the peaks are %d %d, want 0", d, u)
	}
}
