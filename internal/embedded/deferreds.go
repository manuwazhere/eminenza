package embedded

import (
	"errors"
	"reflect"
	"sync"
	"unsafe"

	"github.com/anacrolix/torrent"
)

// Deferreds is what the library's client keeps of the actions it defers to
// its unlock (lockWithDeferreds.unlockActions, deferrwl.go): Unlock runs
// them and truncates the slice with [:0], so the slots past the length
// still hold the functions run, method values bound to a *PeerConn, which
// holds its *Torrent.
type Deferreds struct {
	Len, Cap int
	Stale    int // non-nil slots past the length
}

// libraryDeferreds reads the slice through reflect, read only, under the
// read lock of the client's mutex (Unlock runs the actions with it held for
// writing). The fields are the library's private ones of v1.61.0.
func libraryDeferreds(cl *torrent.Client) (d Deferreds, err error) {
	s, rw, err := deferredSlice(cl)
	if err != nil {
		return d, err
	}
	rw.RLock()
	defer rw.RUnlock()
	d.Len, d.Cap = len(*s), cap(*s)
	for _, f := range (*s)[len(*s):cap(*s)] {
		if f != nil {
			d.Stale++
		}
	}
	return d, nil
}

// deferredSlice finds the slice of deferred actions of the client and the
// mutex that guards it (the standard one inside the anacrolix/sync.RWMutex
// of the lock: same exclusion, without the holders' bookkeeping, which is
// off unless contention is tracked).
func deferredSlice(cl *torrent.Client) (*[]func(), *sync.RWMutex, error) {
	mu := reflect.ValueOf(cl).Elem().FieldByName("_mu")
	if !mu.IsValid() {
		return nil, nil, errors.New("the client's lock is not the one of v1.61.0")
	}
	in, ua := mu.FieldByName("internal"), mu.FieldByName("unlockActions")
	if in.IsValid() {
		in = in.FieldByName("inner")
	}
	if !in.IsValid() || !ua.IsValid() || in.Type() != reflect.TypeFor[sync.RWMutex]() || ua.Type() != reflect.TypeFor[[]func()]() {
		return nil, nil, errors.New("the client's lock is not the one of v1.61.0")
	}
	return (*[]func())(unsafe.Pointer(ua.UnsafeAddr())), (*sync.RWMutex)(unsafe.Pointer(in.UnsafeAddr())), nil
}
