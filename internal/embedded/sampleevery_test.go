package embedded

import (
	"sync/atomic"
	"testing"
	"time"
)

// Config.SampleEvery left at 0 is a second: the product does not change.
func TestSampleEveryDefault(t *testing.T) {
	if got := (Config{}).sampleEvery(); got != time.Second {
		t.Errorf("default turn of the sampler = %v, want 1s", got)
	}
	if got := (Config{SampleEvery: fastSample}).sampleEvery(); got != fastSample {
		t.Errorf("turn of the sampler set to %v = %v", fastSample, got)
	}
}

// The hook of the sampler is of one engine: two engines in the same process
// do not pass it on to each other, and each turns at its own SampleEvery.
func TestSampleHookIsPerEngine(t *testing.T) {
	t.Parallel()
	a, b := testConfig(t), testConfig(t)
	a.SampleEvery = fastSample
	var turnsA, turnsB atomic.Int32
	fa, fb := func() { turnsA.Add(1) }, func() { turnsB.Add(1) }
	a.hooks.sample.Store(&fa)
	newEngine(t, a)
	newEngine(t, b)
	deadline := time.Now().Add(20 * time.Second)
	for turnsA.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("the sampler of the first engine did not turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := turnsB.Load(); n != 0 {
		t.Errorf("the hook of the second engine ran %d times before it was set", n)
	}
	b.hooks.sample.Store(&fb)
	for turnsB.Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the sampler of the second engine did not turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	before := turnsA.Load()
	for turnsA.Load() == before {
		if time.Now().After(deadline) {
			t.Fatal("the hook of the first engine stopped when the second was set")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
