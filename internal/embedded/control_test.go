package embedded

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A torrent paused gets no data until it is resumed, and the pause stays
// after a restart; resumed, it completes, and the resume stays too.
func TestPauseAndResume(t *testing.T) {
	t.Parallel()
	const size = 8 << 20
	scfg := testConfig(t)
	data := makeTorrent(t, scfg.DownloadDir, "Film", 256<<10, map[string]int{"": size})
	hs := mustHashes(t, data)
	scfg.UploadLimit = 2 << 20 // the download lasts long enough to pause it
	s := newEngine(t, scfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })

	lcfg := testConfig(t)
	l := open(t, lcfg)
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress > 0.1 })
	if err := l.Pause(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // the requests on the way
	got, _ := l.Get(ctx, hs.V1)
	if got.State != download.StatePaused {
		t.Errorf("after Pause = %v (%s), want paused", got.State, got.Detail)
	}
	before := got.Downloaded
	time.Sleep(1500 * time.Millisecond)
	if got, _ = l.Get(ctx, hs.V1); got.Downloaded > before+(256<<10) {
		t.Errorf("paused, %d bytes came", got.Downloaded-before)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	l = open(t, lcfg)
	if got, err := l.Get(ctx, hs.V1); err != nil || got.State != download.StatePaused {
		t.Fatalf("after the restart = %+v, %v; want paused", got, err)
	}
	if err := l.Resume(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	waitWithPeer(t, l, hs.V1, peerAddr(t, s), 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if r := savedRow(t, lcfg, hs.V1); r.Paused {
		t.Error("the resume was not kept")
	}
}

// A torrent added paused asks for its pieces once resumed.
func TestAddedPausedThenResumed(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"": 1 << 20})
	l := newEngine(t, testConfig(t))
	ctx := context.Background()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if got, _ := l.Get(ctx, hs.V1); got.State != download.StatePaused || got.Progress != 0 {
		t.Fatalf("added paused = %+v", got)
	}
	if err := l.Resume(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
}

// Recheck checks every piece again from the disk: the torrent is settling
// meanwhile, and a piece spoiled on the disk comes out not complete.
func TestRecheck(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	h, data := shutTorrent(t, cfg, "Film")
	e := open(t, cfg)
	ctx := context.Background()
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, h.V1, 1)
	spoil(t, cfg, "Film", 2, time.Now())
	stays(t, e, h.V1, 1) // nothing looks at the data on its own
	if err := e.Recheck(ctx, h.V1); err != nil {
		t.Fatal(err)
	}
	en, err := e.findAny(h.V1)
	if err != nil {
		t.Fatal(err)
	}
	// Read while it checks: the state read is settling when the check was
	// still going after the read.
	got := e.torrentOf(en)
	e.mu.Lock()
	still := en.verifying
	e.mu.Unlock()
	if still && got.State != download.StateSettling {
		t.Errorf("while checking again = %v (%s), want settling", got.State, got.Detail)
	}
	settled(t, e, h.V1, 0.75)
	if err := e.Recheck(ctx, strings.Repeat("0", 40)); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("Recheck of a torrent not there: %v", err)
	}
}

// ListAll shows every torrent with its role; Adopt makes one added by hand
// one of the requests, kept after a restart; a retiring one is not adopted.
func TestListAllAndAdopt(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	e := open(t, cfg)
	ctx := context.Background()
	managed, manual := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if err := e.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + managed}}); err != nil {
		t.Fatal(err)
	}
	if err := e.AddManual(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + manual}}); err != nil {
		t.Fatal(err)
	}
	all, err := e.ListAll(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("ListAll = %+v, %v", all, err)
	}
	roles := map[string]download.Role{}
	for _, tor := range all {
		roles[tor.Hash] = tor.Role
	}
	if roles[managed] != download.RoleManaged || roles[manual] != download.RoleManual {
		t.Errorf("roles = %v", roles)
	}
	if list, _ := e.List(ctx); len(list) != 1 {
		t.Errorf("List = %+v, want only the torrent of the requests", list)
	}
	if err := e.Adopt(ctx, manual); err != nil {
		t.Fatal(err)
	}
	if got, err := e.Get(ctx, manual); err != nil || got.Role != download.RoleManaged {
		t.Errorf("Get after Adopt = %+v, %v", got, err)
	}
	if err := e.Adopt(ctx, managed); err != nil {
		t.Errorf("Adopt of one of the requests: %v, want nothing to do", err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if r := savedRow(t, cfg, manual); r.Role != string(Managed) {
		t.Errorf("row after Adopt = %s, want managed", r.Role)
	}
	setRole(t, cfg, managed, Retiring, 0)
	e = open(t, cfg)
	if err := e.Adopt(ctx, managed); err == nil {
		t.Error("a retiring torrent was adopted")
	}
}

// The counters of a torrent: the seeder sent the size (ratio over the size:
// it did not download it), the leecher received it; peers and speeds while
// it goes.
func TestTorrentCounters(t *testing.T) {
	t.Parallel()
	const size = 4 << 20
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 256<<10, map[string]int{"": size})
	hs := mustHashes(t, data)
	cfg.UploadLimit = 2 << 20
	s := newEngine(t, cfg)
	ctx := context.Background()
	if err := s.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, hs.V1, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	l := newEngine(t, testConfig(t))
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	mid := waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress > 0.3 && tor.DLSpeed > 0 })
	if mid.NumPeers < 1 {
		t.Errorf("leecher while downloading: %d peers", mid.NumPeers)
	}
	// The seeder has its own sampler, once a second out of step with the
	// leecher's: its speed may come up to a second after.
	waitFor(t, s, hs.V1, 5*time.Second, func(tor download.Torrent) bool { return tor.UpSpeed > 0 })
	waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	got, _ := l.Get(ctx, hs.V1)
	if got.Downloaded < size || got.Ratio != 0 {
		t.Errorf("leecher = downloaded %d, ratio %g; want the size, 0", got.Downloaded, got.Ratio)
	}
	sd, _ := s.Get(ctx, hs.V1)
	if sd.Uploaded < size || sd.Downloaded != 0 || sd.Ratio < 1 {
		t.Errorf("seeder = uploaded %d, downloaded %d, ratio %g; want the size sent, ratio over the size", sd.Uploaded, sd.Downloaded, sd.Ratio)
	}
}

func TestSeedRatio(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		up, down, size int64
		want           float64
	}{
		{0, 0, 0, 0},
		{100, 0, 100, 1},    // not downloaded by us: over the size
		{50, 100, 100, 0.5}, // downloaded: over what came
		{300, 150, 100, 2},  // more came than the size (pieces again): over what came
		{100, 60, 100, 1},   // part downloaded: over the size
	} {
		if got := seedRatio(c.up, c.down, c.size); got != c.want {
			t.Errorf("seedRatio(%d, %d, %d) = %g, want %g", c.up, c.down, c.size, got, c.want)
		}
	}
}

// The speed limits change while the engine runs: a limit set holds on the
// swarm, and RateLimits reads it back; 0 takes it away.
func TestSetRateLimitsWhileRunning(t *testing.T) {
	const size = 8 << 20
	s, _, hs := seeder(t, "Film", map[string]int{"": size})
	l := newEngine(t, testConfig(t))
	ctx := context.Background()
	if d, u := l.RateLimits(); d != 0 || u != 0 {
		t.Fatalf("limits at the start = %d, %d; want none", d, u)
	}
	if err := l.SetRateLimits(ctx, 2<<20, 512<<10); err != nil {
		t.Fatal(err)
	}
	if d, u := l.RateLimits(); d != 2<<20 || u != 512<<10 {
		t.Errorf("limits = %d, %d", d, u)
	}
	start := time.Now()
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, l, hs.V1, 60*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	rate := float64(size) / time.Since(start).Seconds()
	t.Logf("8 MiB at %.2f MiB/s with a limit of 2 set while running", rate/(1<<20))
	if rate > 1.25*float64(2<<20) {
		t.Errorf("%.2f MiB/s, over the limit of 2 MiB/s", rate/(1<<20))
	}
	if err := l.SetRateLimits(ctx, 0, 0); err != nil {
		t.Fatal(err)
	}
	if d, u := l.RateLimits(); d != 0 || u != 0 {
		t.Errorf("limits taken away = %d, %d", d, u)
	}
	if err := l.SetRateLimits(ctx, -1, 0); err == nil {
		t.Error("a negative limit was taken")
	}
}
