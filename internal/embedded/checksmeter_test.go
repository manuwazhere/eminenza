package embedded

import (
	"sync/atomic"
	"testing"
	"time"
)

// checks_mib_s is the speed of the last minute on the line of the memory,
// and of the last one to two minutes on the line of the brake, also after
// an hour and more at rest: never the bytes of a minute over the time since
// the line before (outcome 355), and on the first line of the brake a
// measure, not 0.
func TestChecksRateOfTheLastMinute(t *testing.T) {
	quietBrake(t)
	_, held := fakeMemory(t)
	rec := recordLog(t)
	start := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	e, err := newEngineWith(testConfig(t), now, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	w := newMemoryWatch()
	lines := func() []string {
		var out []string
		rec.mu.Lock()
		defer rec.mu.Unlock()
		for _, r := range rec.recs {
			if r.Message == "embedded: memory" {
				out = append(out, recAttr(r, "checks_mib_s"))
			}
		}
		return out
	}
	// Two hours at rest, a minute at a time: lines at the first minute and
	// an hour after.
	for m := 1; m <= 120; m++ {
		clock.Store(start.Add(time.Duration(m) * time.Minute).UnixNano())
		e.memoryMinute(w)
	}
	if got := lines(); len(got) != 2 || got[0] != "0" || got[1] != "0" {
		t.Fatalf("lines of the memory at rest: checks_mib_s %v, want 0 and 0", got)
	}
	// A minute of checks, 600 MiB: the line of the next hour tells 10 MiB/s.
	e.checked.Add(600 << 20)
	clock.Store(start.Add(121 * time.Minute).UnixNano())
	e.memoryMinute(w)
	if got := lines(); len(got) != 3 || got[2] != "10" {
		t.Errorf("line of the memory after a minute of checks: checks_mib_s %v, want 10 on the third", got)
	}
	// The first line of the brake, half a minute later: the 600 MiB over the
	// 90 s since the sample before the last one.
	e.memLimit.Store(1 << 30)
	held.Store(800 << 20)
	var b brakeState
	e.brakeStep(&b, start.Add(121*time.Minute+30*time.Second))
	if !e.Braked() {
		t.Fatal("not braked")
	}
	rec.mu.Lock()
	var got string
	for _, r := range rec.recs {
		if r.Message == "embedded: brake on: the memory is near its cap" {
			got = recAttr(r, "checks_mib_s")
		}
	}
	rec.mu.Unlock()
	if got != "6.7" {
		t.Errorf("first line of the brake: checks_mib_s %q, want 6.7", got)
	}
}
