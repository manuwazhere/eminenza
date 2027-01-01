package embedded

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The speed the flusher measures at the first flush after a long rest is
// that of the data just come, not of the data over the rest (outcome 355:
// the caps of the disk and of the checks stayed at their least for a few
// rounds after a rest).
func TestArrivalAfterARest(t *testing.T) {
	quietBrake(t)
	old := flushBytes
	flushBytes = 1 << 20 // a flush on the first round with data
	t.Cleanup(func() { flushBytes = old })
	s, _, hs := seeder(t, "Riposo", map[string]int{"": 16 << 20})
	var offset atomic.Int64
	l, err := newEngineWith(testConfig(t), func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	// An hour at rest, then a few rounds of the flusher with nothing come.
	offset.Store(int64(time.Hour))
	time.Sleep(2500 * time.Millisecond)
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Riposo", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for l.flushes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	got := l.arrival.Load()
	if l.flushes.Load() == 0 {
		t.Fatal("no flush")
	}
	// At least 1 MiB (flushBytes) over at most two rounds of the flusher;
	// over the hour of rest it would be under 5 KiB/s.
	if got < 256<<10 {
		t.Errorf("speed measured at the first flush after an hour at rest: %d B/s, want at least 256 KiB/s", got)
	}
}
