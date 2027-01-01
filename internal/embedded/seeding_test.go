package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// seedingSetup is a seeder of a torrent of 1 MiB that already sent sent
// bytes in the runs before (its row says so), restarted with the
// thresholds given.
func seedingSetup(t *testing.T, sent int64, minimum, maximum float64) (*Engine, Config, []byte, string) {
	t.Helper()
	cfg := testConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	hs := mustHashes(t, data)
	e := open(t, cfg)
	if err := e.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hs.V1, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	setRole(t, cfg, hs.V1, Managed, sent)
	cfg.SeedRatioMin, cfg.SeedRatioMax = minimum, maximum
	return open(t, cfg), cfg, data, hs.V1
}

// leechFor reports whether a leecher gets the torrent from the seeder
// within d.
func leechFor(t *testing.T, s *Engine, hash string, d time.Duration) bool {
	t.Helper()
	l := newEngine(t, testConfig(t))
	if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hash, "Film", peerAddr(t, s))}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if got, err := l.Get(context.Background(), hash); err == nil && got.Progress == 1 {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// At the maximum ratio a complete torrent seeds no more ("seeding done",
// paused, its files kept); the state comes from the counters and the
// thresholds in force: a maximum raised makes it seed again, at once.
func TestSeedingStopsAtTheMaximum(t *testing.T) {
	t.Parallel()
	const size = 1 << 20
	s, _, _, h := seedingSetup(t, 3*size, 1, 2) // ratio 3, over the maximum
	ctx := context.Background()
	got := waitFor(t, s, h, 5*time.Second, func(tor download.Torrent) bool { return tor.Detail == "seeding done" })
	if got.State != download.StatePaused || got.Progress != 1 || got.Ratio != 3 {
		t.Errorf("at the maximum = %+v; want paused, complete, ratio 3", got)
	}
	time.Sleep(1500 * time.Millisecond) // the sampler stops the upload
	if leechFor(t, s, h, 3*time.Second) {
		t.Fatal("a leecher got the torrent from a seeder past the maximum")
	}
	if err := s.SetSeedRatios(ctx, 1, 5); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, h); got.State != download.StateActive || got.Detail != "seeding" {
		t.Errorf("maximum raised = %v (%s), want seeding", got.State, got.Detail)
	}
	if !leechFor(t, s, h, 20*time.Second) {
		t.Error("no leecher got the torrent once the maximum was raised")
	}
	if err := s.SetSeedRatios(ctx, 2, 2); err == nil {
		t.Error("a maximum equal to the minimum was taken")
	}
	if err := s.SetSeedRatios(ctx, 0.5, 0); err == nil {
		t.Error("a minimum under 1 was taken")
	}
	if minimum, maximum := s.SeedRatios(); minimum != 1 || maximum != 5 {
		t.Errorf("thresholds = %g, %g", minimum, maximum)
	}
}

// Resume at the maximum seeds on past it, also after a restart (the row
// keeps it), until the torrent is paused: then the maximum holds again.
func TestResumeAtTheMaximum(t *testing.T) {
	t.Parallel()
	const size = 1 << 20
	s, cfg, _, h := seedingSetup(t, 3*size, 1, 2)
	ctx := context.Background()
	waitFor(t, s, h, 5*time.Second, func(tor download.Torrent) bool { return tor.Detail == "seeding done" })
	if r := savedRow(t, cfg, h); r.Paused {
		t.Error("seeding done written as a pause")
	}
	if err := s.Resume(ctx, h); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, h); got.Detail != "seeding" {
		t.Errorf("resumed at the maximum = %v (%s), want seeding", got.State, got.Detail)
	}
	if !leechFor(t, s, h, 20*time.Second) {
		t.Error("no leecher got the torrent once resumed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if r := savedRow(t, cfg, h); !r.IgnoreMax {
		t.Fatal("the resume at the maximum was not kept")
	}
	s = open(t, cfg)
	if got := waitFor(t, s, h, 5*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 }); got.Detail != "seeding" {
		t.Errorf("after the restart = %v (%s), want still seeding", got.State, got.Detail)
	}
	if err := s.Pause(ctx, h); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if r := savedRow(t, cfg, h); r.IgnoreMax || !r.Paused {
		t.Errorf("after the pause: ignore the maximum %t, paused %t; want false, true", r.IgnoreMax, r.Paused)
	}
}

// With no maximum (0) a torrent seeds whatever its ratio.
func TestNoMaximum(t *testing.T) {
	t.Parallel()
	s, _, _, h := seedingSetup(t, 50<<20, 1, 0)
	time.Sleep(1500 * time.Millisecond)
	if got, _ := s.Get(context.Background(), h); got.Detail != "seeding" {
		t.Errorf("no maximum = %v (%s), want seeding", got.State, got.Detail)
	}
}
