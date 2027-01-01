package keylock

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// Holders of the same key never overlap; other keys are not held up.
func TestLockExcludesTheSameKeyOnly(t *testing.T) {
	var l Locks
	var wg sync.WaitGroup
	var mu sync.Mutex
	inside := map[int64]int{}
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(key int64) {
			defer wg.Done()
			unlock, err := l.Lock(context.Background(), key)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			inside[key]++
			if inside[key] > 1 {
				t.Errorf("key %d held twice", key)
			}
			mu.Unlock()
			time.Sleep(time.Microsecond)
			mu.Lock()
			inside[key]--
			mu.Unlock()
			unlock()
		}(int64(i % 4))
	}
	wg.Wait()
	if n := l.Len(); n != 0 {
		t.Errorf("%d keys left after every unlock", n)
	}

	unlock, _ := l.Lock(context.Background(), 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	other, err := l.Lock(ctx, 2)
	if err != nil {
		t.Fatalf("another key waited for key 1: %v", err)
	}
	other()
	unlock()
}

func TestTryLockAndCancel(t *testing.T) {
	var l Locks
	unlock, ok := l.TryLock(7)
	if !ok {
		t.Fatal("TryLock of a free key failed")
	}
	if _, ok := l.TryLock(7); ok {
		t.Error("TryLock of a held key succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		_, err := l.Lock(ctx, 7)
		done <- err
	}()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Lock after cancel: %v", err)
	}
	unlock()
	unlock() // a second call does nothing
	if n := l.Len(); n != 0 {
		t.Errorf("%d keys left", n)
	}
	again, ok := l.TryLock(7)
	if !ok {
		t.Fatal("key not free after unlock")
	}
	again()
}

func TestWaiting(t *testing.T) {
	var l Locks
	if n := l.Waiting(3); n != 0 {
		t.Errorf("free key: %d waiting", n)
	}
	unlock, _ := l.Lock(context.Background(), 3)
	if n := l.Waiting(3); n != 0 {
		t.Errorf("held key: %d waiting", n)
	}
	got := make(chan func())
	go func() {
		u, _ := l.Lock(context.Background(), 3)
		got <- u
	}()
	for l.Waiting(3) != 1 {
		time.Sleep(time.Millisecond)
	}
	unlock()
	(<-got)()
	if n := l.Waiting(3); n != 0 {
		t.Errorf("after both: %d waiting", n)
	}
}
