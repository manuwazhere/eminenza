package embedded

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/anacrolix/torrent"
)

// The queue (TORRENT_MAX_ACTIVE, phase 2, session 4b): at most maxActive
// torrents download at once, the others wait in the queue, by when they
// were added. A torrent counts while it downloads: not complete and never
// complete before (a magnet without its metadata too, one added by hand
// too), not paused, no file missing, not being checked again. A torrent
// waiting gets no data and no peers (StateQueued): never a stall, and the
// monitor never replaces it. When a slot frees (a download completes, is
// paused, removed, stopped for a missing file), the first one waiting
// takes it, and its last activity starts from there. A torrent that starts
// to count (added, resumed, out of a check) joins the queue at its place by
// when it was added; one that holds a slot keeps it (no torrent is pushed
// back for an older one), until maxActive is lowered under the torrents
// holding a slot: then the newest go back to the queue.
//
// Queued, a torrent's download is disallowed and its cap of peers is 0; its
// upload is left as it is (with no peer nothing goes out). It still
// announces itself to the trackers and the DHT: the peers they give wait in
// the library's reserve, and are dialed when it leaves the queue. The peers
// of its magnet (x.pe) are given to the library again then: dialed when it
// is added, they would be refused by the cap of 0 and lost. The queue's
// disallow is given back when the torrent leaves the queue with nothing
// else stopping it (queueHeld); Resume and the checks again let the data
// through only to a torrent not queued (release, syncdata.go).

// MaxActive returns how many torrents download at once, 0 for no queue.
func (e *Engine) MaxActive() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.maxActive
}

// SetMaxActive changes how many torrents download at once, 0 for no queue,
// and puts torrents in and out of the queue before it returns.
func (e *Engine) SetMaxActive(_ context.Context, n int) error {
	if n < 0 {
		return fmt.Errorf("set max active: %d: not negative", n)
	}
	e.mu.Lock()
	err := e.unreachable("set max active")
	if err == nil {
		e.maxActive = n
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.log().Info("embedded: downloads at once changed", "max_active", n)
	e.applyBudget()
	return nil
}

// counts reports whether a torrent counts for the queue: a download, not
// stopped. Under mu.
func (en *entry) counts() bool {
	return en.t != nil && !en.paused && en.missing == "" && !en.verifying && !en.invalid && !en.conflict && !en.checkFailed && !en.diskHeld && !en.full && en.complete.IsZero()
}

// queueMoves are the torrents put in the queue (in) and taken out of it
// (out) by requeue, for applyBudget to tell the library.
type queueMoves struct {
	in, out []*entry
}

// requeue decides which torrents wait in the queue, and sets queued: the
// torrents that count, by when they were added, the ones holding a slot
// first. Under mu; it calls nothing in the library.
func (e *Engine) requeue(now time.Time) queueMoves {
	var m queueMoves
	leave := func(en *entry) {
		en.queued = false
		en.activity = now // its idle time starts from here, not from when it was queued
		m.out = append(m.out, en)
	}
	var holding, waiting []*entry
	for _, en := range e.entries {
		if en.t == nil {
			continue // being added
		}
		if !en.counts() {
			en.counted = false
			if en.queued {
				leave(en)
			}
			continue
		}
		if en.queued || !en.counted || e.maxActive <= 0 {
			waiting = append(waiting, en)
		} else {
			holding = append(holding, en)
		}
		en.counted = true
	}
	if e.maxActive <= 0 {
		for _, en := range waiting {
			if en.queued {
				leave(en)
			}
		}
		return m
	}
	byAdded := func(a, b *entry) int { return a.added.Compare(b.added) }
	slices.SortStableFunc(holding, byAdded)
	slices.SortStableFunc(waiting, byAdded)
	for len(holding) > e.maxActive {
		en := holding[len(holding)-1]
		holding = holding[:len(holding)-1]
		en.queued, en.queueHeld = true, true
		m.in = append(m.in, en)
	}
	slots := e.maxActive - len(holding)
	for _, en := range waiting {
		switch {
		case slots > 0:
			slots--
			if en.queued {
				leave(en)
			}
		case !en.queued:
			en.queued, en.queueHeld = true, true
			m.in = append(m.in, en)
		}
	}
	return m
}

// tellQueue logs the torrents that went in the queue and the ones that came
// out of it after waiting there. A torrent queued when it was added and let
// through at once is not told. Under mu.
func (e *Engine) tellQueue(now time.Time, m queueMoves) {
	for _, en := range e.entries {
		if en.queued && !en.queueTold {
			en.queueTold, en.queuedAt = true, now
			e.log().Info("embedded: torrent queued: as many downloads as TORRENT_MAX_ACTIVE already going", "hash", en.hash(),
				"max_active", e.maxActive)
		}
	}
	for _, en := range m.out {
		if en.queueTold {
			en.queueTold = false
			e.log().Info("embedded: torrent out of the queue", "hash", en.hash(), "waited", now.Sub(en.queuedAt).Round(time.Second).String())
		}
	}
}

// queuesOnAdd reports whether a torrent being added goes in the queue
// first, when the queue is on: added stopped (no data, cap of peers 0) and
// queued, the next applyBudget lets it through at once if a slot is free.
// Not a torrent paused, nor one complete before, nor one refused before.
func (e *Engine) queuesOnAdd(o addOpts) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.maxActive > 0 && !o.paused && !o.invalid && !o.diskHeld && o.complete.IsZero()
}

// directPeers are the peers given in a magnet (x.pe), for the library.
func directPeers(addrs []string) []torrent.PeerInfo {
	out := make([]torrent.PeerInfo, len(addrs))
	for i, a := range addrs {
		out[i] = torrent.PeerInfo{Addr: torrent.StringAddr(a), Source: torrent.PeerSourceDirect, Trusted: true}
	}
	return out
}
