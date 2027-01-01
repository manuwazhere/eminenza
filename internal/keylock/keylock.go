// Package keylock gives a lock for each key, made when someone wants it and
// dropped when nobody holds it or waits for it.
package keylock

import (
	"context"
	"sync"
)

// Locks is a set of locks, one per key. The zero value is ready to use.
type Locks struct {
	mu sync.Mutex
	m  map[int64]*entry
}

type entry struct {
	ch   chan struct{} // holds a value while the key is locked
	refs int           // the holder and the waiters
}

// Lock waits until the lock of key is free and takes it, or returns the
// error of ctx. The function returned unlocks it; calling it again does
// nothing.
func (l *Locks) Lock(ctx context.Context, key int64) (unlock func(), err error) {
	e := l.ref(key)
	select {
	case e.ch <- struct{}{}:
		return l.unlocker(key, e), nil
	case <-ctx.Done():
		l.unref(key, e)
		return nil, ctx.Err()
	}
}

// TryLock takes the lock of key if it is free, without waiting.
func (l *Locks) TryLock(key int64) (unlock func(), ok bool) {
	e := l.ref(key)
	select {
	case e.ch <- struct{}{}:
		return l.unlocker(key, e), true
	default:
		l.unref(key, e)
		return nil, false
	}
}

// Len is the number of keys that are held or waited for.
func (l *Locks) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.m)
}

// Waiting is the number of callers waiting for the lock of key (one about
// to take a free lock counts too).
func (l *Locks) Waiting(key int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.m[key]
	if e == nil {
		return 0
	}
	return e.refs - len(e.ch)
}

func (l *Locks) ref(key int64) *entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[int64]*entry{}
	}
	e := l.m[key]
	if e == nil {
		e = &entry{ch: make(chan struct{}, 1)}
		l.m[key] = e
	}
	e.refs++
	return e
}

func (l *Locks) unref(key int64, e *entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e.refs--; e.refs == 0 {
		delete(l.m, key)
	}
}

func (l *Locks) unlocker(key int64, e *entry) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			<-e.ch
			l.unref(key, e)
		})
	}
}
