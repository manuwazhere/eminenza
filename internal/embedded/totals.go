package embedded

import (
	"context"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The totals of all time and the signals of the network, for the status bar
// of the Download section.
//
// Totals: the bytes received (useful data) and sent since the first start of
// the engine, removed torrents included. The database keeps them
// (store.EngineTotals): every save adds the new part of the counters of each
// torrent (what they have more than its row) in the transaction that writes
// the rows, and the removal of a torrent adds its part not saved in the
// transaction that deletes its row. What is shown is the saved total plus the
// part of each torrent not saved yet: a restart does not take it to zero, a
// removal never lowers it.
//
// Signals: the DHT (on, and its good nodes, from the library's DHT servers),
// and the last connections the peers opened to us (incoming.go).

func addMoved(a, b store.EngineMoved) store.EngineMoved {
	return store.EngineMoved{Downloaded: a.Downloaded + b.Downloaded, Uploaded: a.Uploaded + b.Uploaded}
}

func subMoved(a, b store.EngineMoved) store.EngineMoved {
	return store.EngineMoved{Downloaded: a.Downloaded - b.Downloaded, Uploaded: a.Uploaded - b.Uploaded}
}

// counters returns the bytes a torrent received (useful data) and sent, of
// every run. Not under mu.
func (e *Engine) counters(en *entry) (down, up int64) {
	st := en.t.Stats()
	e.mu.Lock()
	defer e.mu.Unlock()
	return en.downloadedBase + st.BytesReadUsefulData.Int64(), en.uploadedBase + st.BytesWrittenData.Int64()
}

// allTimeNow is the total of all time: saved, plus the removals still to
// save, plus the part of each torrent not saved yet. Not under mu.
func (e *Engine) allTimeNow() store.EngineMoved {
	type seen struct {
		en         *entry
		down, up   int64 // as saved
		downB, upB int64 // the bases
	}
	e.mu.Lock()
	total := addMoved(e.allTime, e.pendingMoved)
	var list []seen
	for _, en := range e.entries {
		if en.t != nil {
			list = append(list, seen{en, en.savedDown, en.savedUp, en.downloadedBase, en.uploadedBase})
		}
	}
	e.mu.Unlock()
	for _, s := range list {
		st := s.en.t.Stats()
		down := s.downB + st.BytesReadUsefulData.Int64()
		up := s.upB + st.BytesWrittenData.Int64()
		total.Downloaded += max(down-s.down, 0)
		total.Uploaded += max(up-s.up, 0)
	}
	return total
}

// NetStats returns the totals of all time and the signals of the network.
// It waits for the reading until ctx ends (reads.go).
func (e *Engine) NetStats(ctx context.Context) (download.NetStats, error) {
	const op = "network stats"
	return shared(ctx, e, op, "net stats", func() (download.NetStats, error) {
		e.mu.Lock()
		err := e.unreachable(op)
		e.mu.Unlock()
		if err != nil {
			return download.NetStats{}, err
		}
		all := e.allTimeNow()
		out := download.NetStats{AllTimeDown: all.Downloaded, AllTimeUp: all.Uploaded}
		for _, s := range e.DHT() {
			out.DHT = true
			out.DHTNodes += s.GoodNodes
		}
		out.LastIncoming, out.LastIncomingV6, out.LastIncomingOther = e.incoming.last(fromOutside), e.incoming.last(fromIPv6), e.incoming.last(fromElsewhere)
		out.Port, out.UTP = e.listenPort(), e.cfg.UTP
		out.Router = e.portStatus()
		return out, nil
	})
}
