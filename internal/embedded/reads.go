package embedded

import (
	"context"
	"fmt"
	"sync"

	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// A reading of the engine (List, ListAll, Get) waits for the library's lock
// and may look at the files on the disk (checkFiles): either can stay
// blocked, by a library that holds its lock or by a disk that does not
// answer. The reading then runs in its own goroutine and its caller stops
// waiting when its context ends, with an error of an engine that does not
// answer, as qBittorrent's timeout gives. Who asks for the same reading while
// one is running waits for that one instead of starting another: a blocked
// engine holds at most one goroutine for each reading (each Get by its hash),
// however often the pages ask.

// flight is a reading running, shared by everyone who asks for it until it
// ends.
type flight struct {
	done   chan struct{}
	val    any
	err    error
	joined int // under flights.mu: the callers that joined it after the first
}

// flights are the readings running, by key.
type flights struct {
	mu   sync.Mutex
	runs map[string]*flight
}

// shared runs read under the key, or joins the reading of the key already
// running, and waits for it until ctx ends. A reading that ends with no one
// waiting is dropped: the next caller starts a new one. Every caller gets the
// same value: one that holds a slice is copied by the caller (List, ListAll).
func shared[T any](ctx context.Context, e *Engine, op, key string, read func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, svcerr.New(service, svcerr.Unreachable, fmt.Errorf("%s: %w", op, err))
	}
	e.reads.mu.Lock()
	f := e.reads.runs[key]
	if f != nil {
		f.joined++
	} else {
		f = &flight{done: make(chan struct{})}
		if e.reads.runs == nil {
			e.reads.runs = map[string]*flight{}
		}
		e.reads.runs[key] = f
		go func() {
			if e.readHook != nil {
				e.readHook(key)
			}
			v, err := read()
			e.reads.mu.Lock()
			f.val, f.err = v, err
			delete(e.reads.runs, key)
			e.reads.mu.Unlock()
			close(f.done)
		}()
	}
	e.reads.mu.Unlock()
	select {
	case <-f.done:
		if f.err != nil {
			return zero, f.err
		}
		return f.val.(T), nil
	case <-ctx.Done():
		return zero, svcerr.New(service, svcerr.Unreachable, fmt.Errorf("%s: the engine did not answer in time: %w", op, ctx.Err()))
	}
}
