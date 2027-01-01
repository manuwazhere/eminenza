package embedded

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/anacrolix/dht/v2"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

func netStats(t *testing.T, e *Engine) download.NetStats {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ns, err := e.NetStats(ctx)
	if err != nil {
		t.Fatalf("NetStats: %v", err)
	}
	return ns
}

func savedTotals(t *testing.T, db Persister) store.EngineMoved {
	t.Helper()
	m, err := db.EngineTotals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The totals of all time count what a download received and what its seed
// sent; a save puts them in the database, a restart does not take them to
// zero, and removing the torrent does not lower them.
func TestAllTimeTotals(t *testing.T) {
	t.Parallel()
	const size = 2 << 20
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": size})
	cfg := testConfig(t)
	l := newEngine(t, cfg)
	ctx := context.Background()
	if ns := netStats(t, l); ns.AllTimeDown != 0 || ns.AllTimeUp != 0 {
		t.Fatalf("a new engine: %+v, want no bytes", ns)
	}
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	got := netStats(t, l)
	if got.AllTimeDown < size {
		t.Errorf("received of all time after the download = %d, want at least %d", got.AllTimeDown, size)
	}
	if up := netStats(t, s).AllTimeUp; up < size {
		t.Errorf("sent of all time by the seed = %d, want at least %d", up, size)
	}
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	saved := savedTotals(t, cfg.DB)
	if saved.Downloaded != got.AllTimeDown {
		t.Errorf("saved %d received, want what was shown, %d", saved.Downloaded, got.AllTimeDown)
	}
	// A second save adds nothing: nothing moved.
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	if again := savedTotals(t, cfg.DB); again != saved {
		t.Errorf("after a second save: %+v, want %+v", again, saved)
	}

	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	r := newEngine(t, cfg)
	if ns := netStats(t, r); ns.AllTimeDown != got.AllTimeDown {
		t.Errorf("received of all time after a restart = %d, want %d", ns.AllTimeDown, got.AllTimeDown)
	}
	if err := r.Delete(ctx, hs.V1, true); err != nil {
		t.Fatal(err)
	}
	if ns := netStats(t, r); ns.AllTimeDown != got.AllTimeDown {
		t.Errorf("received of all time after the torrent was removed = %d, want %d", ns.AllTimeDown, got.AllTimeDown)
	}
	if m := savedTotals(t, cfg.DB); m.Downloaded != got.AllTimeDown {
		t.Errorf("saved received after the removal = %d, want %d", m.Downloaded, got.AllTimeDown)
	}
}

// A torrent removed before any save of its bytes: they go into the totals
// in the transaction that deletes its row. If that deletion fails, they
// are still shown, and saved when the deletion is done again.
func TestAllTimeTotalsOfATorrentRemovedBeforeItsSave(t *testing.T) {
	t.Parallel()
	const size = 2 << 20
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": size})
	cfg := testConfig(t)
	f := &testDBFault{Store: cfg.DB.(*store.Store)}
	cfg.DB = f
	l := newEngine(t, cfg)
	ctx := context.Background()
	f.mu.Lock()
	f.failSave = true
	f.mu.Unlock()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	shown := netStats(t, l).AllTimeDown
	if m := savedTotals(t, f); m.Downloaded != 0 {
		t.Fatalf("saved with every save failing = %d, want 0", m.Downloaded)
	}

	f.mu.Lock()
	f.failDelete = true
	f.mu.Unlock()
	if err := l.Delete(ctx, hs.V1, true); err != nil {
		t.Fatal(err)
	}
	if ns := netStats(t, l); ns.AllTimeDown != shown {
		t.Errorf("shown with the deletion of the row failed = %d, want %d", ns.AllTimeDown, shown)
	}
	if m := savedTotals(t, f); m.Downloaded != 0 {
		t.Errorf("saved with the deletion of the row failed = %d, want 0", m.Downloaded)
	}

	f.mu.Lock()
	f.failSave, f.failDelete = false, false
	f.mu.Unlock()
	if err := l.save(); err != nil { // the deletion is done again first
		t.Fatal(err)
	}
	if m := savedTotals(t, f); m.Downloaded != shown {
		t.Errorf("saved after the deletion went through = %d, want %d", m.Downloaded, shown)
	}
	if ns := netStats(t, l); ns.AllTimeDown != shown {
		t.Errorf("shown after the deletion went through = %d, want %d", ns.AllTimeDown, shown)
	}
	if rows, _ := f.EngineTorrents(ctx); len(rows) != 0 {
		t.Errorf("rows left: %+v", rows)
	}
}

// The port lamp: a peer that connected to us and completed its handshake
// is an incoming connection, at the time it came, and on loopback it proves
// nothing of the port; the side that dialed has none. The DHT lamp: off without the DHT; on, with the good nodes of its
// table.
func TestNetworkSignals(t *testing.T) {
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 1 << 20})
	l := newEngine(t, testConfig(t))
	if ns := netStats(t, s); !ns.LastIncoming.IsZero() || !ns.LastIncomingOther.IsZero() || ns.DHT || ns.DHTNodes != 0 {
		t.Fatalf("a seed no one connected to, offline: %+v, want no incoming connection and no DHT", ns)
	}
	before := time.Now()
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if ns := netStats(t, s); ns.LastIncomingOther.Before(before) || ns.LastIncomingOther.After(time.Now()) || !ns.LastIncoming.IsZero() {
		t.Errorf("incoming connection of the seed = %v (proof %v), want between %v and now, and no proof", ns.LastIncomingOther, ns.LastIncoming, before)
	}
	if in := netStats(t, l).LastIncomingOther; !in.IsZero() {
		t.Errorf("incoming connection of the side that dialed = %v, want none", in)
	}

	noTrackers(t)
	var es []*Engine
	for range 2 {
		cfg := testConfig(t)
		cfg.Offline = false
		es = append(es, newEngine(t, cfg))
	}
	if ns := netStats(t, es[0]); !ns.DHT || ns.DHTNodes != 0 {
		t.Errorf("DHT on, no node yet: %+v, want on with 0 good nodes", ns)
	}
	if res := onlyDHT(t, es[0]).PingQueryInput(ownDHT(t, es[1]), dht.QueryInput{}); res.Err != nil {
		t.Fatalf("DHT ping: %v", res.Err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for netStats(t, es[0]).DHTNodes < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("good nodes after a ping answered = %+v, want 1", netStats(t, es[0]))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The status bar of the Download section says the port the peers reach the
// engine at, the one it really listens on, and whether uTP is on beside TCP.
func TestNetStatsSayThePortAndTheTransports(t *testing.T) {
	t.Parallel()
	for _, utp := range []bool{false, true} {
		cfg := testConfig(t)
		cfg.UTP = utp
		e := newEngine(t, cfg)
		ns := netStats(t, e)
		want := 0
		for _, a := range e.ListenAddrs() {
			if ta, ok := a.(*net.TCPAddr); ok {
				want = ta.Port
			}
		}
		if want == 0 || ns.Port != want || ns.UTP != utp {
			t.Errorf("utp %v: port %d, utp %v; want port %d (listening), utp %v", utp, ns.Port, ns.UTP, want, utp)
		}
	}
}
