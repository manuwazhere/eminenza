package runs

import (
	"context"
	"testing"
	"time"
)

func TestStopCancelsTheRunsOfItsKeyOnly(t *testing.T) {
	var s Set
	a := s.Start(context.Background(), 1)
	b := s.Start(context.Background(), 2)
	go func() {
		<-a.Context().Done()
		a.End()
	}()
	n, ended := s.Stop(context.Background(), 1, time.Second)
	if n != 1 || !ended {
		t.Errorf("Stop = %d, %v; want 1, true", n, ended)
	}
	if !a.Stopped() || b.Stopped() || b.Context().Err() != nil {
		t.Errorf("stopped: a %v, b %v (ctx %v)", a.Stopped(), b.Stopped(), b.Context().Err())
	}
	b.End()
	b.End() // a second call does nothing
	if s.Len() != 0 {
		t.Errorf("%d keys left", s.Len())
	}
	if n, ended := s.Stop(context.Background(), 1, time.Second); n != 0 || !ended {
		t.Errorf("Stop of a key without runs = %d, %v", n, ended)
	}
}

func TestStopWaitsAtMostWait(t *testing.T) {
	var s Set
	r := s.Start(context.Background(), 1)
	defer r.End()
	start := time.Now()
	if n, ended := s.Stop(context.Background(), 1, 20*time.Millisecond); n != 1 || ended {
		t.Errorf("Stop = %d, %v; want 1, false", n, ended)
	}
	if time.Since(start) > time.Second {
		t.Error("Stop waited past its limit")
	}
}
