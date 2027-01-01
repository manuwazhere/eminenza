package embedded

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// fastSample is Config.SampleEvery for a test that counts the turns of the
// sampler (samplerRounds) and proves no window of time: what it proves
// holds at any turn, and the turns are five times as many a second.
const fastSample = 200 * time.Millisecond

// samplerRounds counts the turns of the sampler of the engines of cfg
// (hooks.sample); wait returns once n more turns have started after its
// call, so that n-1 rounds are over.
func samplerRounds(t *testing.T, cfg Config) (wait func(n int32)) {
	t.Helper()
	var turns atomic.Int32
	f := func() { turns.Add(1) }
	cfg.hooks.sample.Store(&f)
	t.Cleanup(func() { cfg.hooks.sample.Store(nil) })
	return func(n int32) {
		t.Helper()
		want := turns.Load() + n
		deadline := time.Now().Add(20 * time.Second)
		for turns.Load() < want {
			if time.Now().After(deadline) {
				t.Fatalf("the sampler did not turn %d times", n)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// notJudgedAtAStart makes a row of the database not judged (no owned_at,
// no complete_at: a stop between checkForeign and own) whose pieces the
// library keeps complete from an earlier run, with the file film.mkv of
// 1 MiB; other, when not nil, takes the place of the file (same size,
// other bytes). It returns the hash of the torrent.
func notJudgedAtAStart(t *testing.T, cfg Config, other []byte) string {
	t.Helper()
	ctx := context.Background()
	data := makeTorrent(t, cfg.DownloadDir, "Y", 64<<10, map[string]int{"film.mkv": 1 << 20})
	hash := mustHashes(t, data).V1
	e := open(t, cfg)
	if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	settled(t, e, hash, 1)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	rows := savedRows(t, cfg)
	if len(rows) != 1 || rows[0].OwnedAt.IsZero() {
		t.Fatalf("rows = %+v, want one judged", rows)
	}
	r := rows[0]
	r.OwnedAt, r.CompleteAt = time.Time{}, time.Time{}
	if err := cfg.DB.DeleteEngineTorrent(ctx, hash, store.EngineMoved{}); err != nil {
		t.Fatal(err)
	}
	keepRow(t, cfg, r)
	if other != nil {
		if err := os.WriteFile(filepath.Join(cfg.DownloadDir, "Y", "film.mkv"), other, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return hash
}

// heldNotComplete checks a torrent at 100% from the completion kept, its
// judgement held: no data out, not marked complete by the sampler (no
// complete, no full, no CompletedAt), after two rounds of it.
func heldNotComplete(t *testing.T, e *Engine, hash string, rounds func(int32)) {
	t.Helper()
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Progress == 1 })
	rounds(3)
	got, err := e.Get(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	complete, full := en.complete, en.full
	e.mu.Unlock()
	_, up := libData(en.t)
	if up || !complete.IsZero() || full || !got.CompletedAt.IsZero() || !got.Checking {
		t.Errorf("judgement held: data up %v, complete %v, full %v, CompletedAt %v, checking %v; want nothing out, not complete, checking",
			up, complete, full, got.CompletedAt, got.Checking)
	}
}

// A torrent not judged at a start, at 100% from the completion of its
// pieces kept, its file replaced by one of the same size: until its
// judgement nothing goes out and the sampler does not mark it complete;
// judged in conflict, its row has no complete_at (message 075, finding 2).
func TestNothingGoesOutBeforeTheJudgement(t *testing.T) {
	cfg := testConfig(t)
	cfg.SampleEvery = fastSample
	other := make([]byte, 1<<20)
	for i := range other {
		other[i] = 7
	}
	hash := notJudgedAtAStart(t, cfg, other)
	rounds := samplerRounds(t, cfg)
	reached, release := holdJudgement(t)
	e := open(t, cfg)
	t.Cleanup(release) // before Close, which waits for a judgement held
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("checkForeign did not find the files")
	}
	heldNotComplete(t, e, hash, rounds)
	release()
	waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool { return tor.Conflict })
	rounds(2)
	got, err := e.Get(context.Background(), hash)
	if err != nil {
		t.Fatal(err)
	}
	if !got.CompletedAt.IsZero() {
		t.Errorf("in conflict: CompletedAt %v, want none", got.CompletedAt)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	for _, r := range savedRows(t, cfg) {
		if !r.CompleteAt.IsZero() || !r.OwnedAt.IsZero() {
			t.Errorf("row in conflict: owned_at %v, complete_at %v; want neither", r.OwnedAt, r.CompleteAt)
		}
	}
}

// The same with its own file: held as above; judged, its data go out
// again (syncData after the judgement) and the sampler marks it complete.
func TestJudgedOwnFilesSeedAfterTheJudgement(t *testing.T) {
	cfg := testConfig(t)
	cfg.SampleEvery = fastSample
	hash := notJudgedAtAStart(t, cfg, nil)
	rounds := samplerRounds(t, cfg)
	reached, release := holdJudgement(t)
	e := open(t, cfg)
	t.Cleanup(release) // before Close, which waits for a judgement held
	select {
	case <-reached:
	case <-time.After(20 * time.Second):
		t.Fatal("checkForeign did not find the files")
	}
	heldNotComplete(t, e, hash, rounds)
	release()
	got := waitFor(t, e, hash, 20*time.Second, func(tor download.Torrent) bool {
		return !tor.Checking && !tor.CompletedAt.IsZero()
	})
	en, err := e.findAny(hash)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	full := en.full
	e.mu.Unlock()
	_, up := libData(en.t)
	if got.Detail != "seeding" || got.Progress != 1 || !full || !up {
		t.Errorf("judged: %s %q, progress %v, full %v, data up %v; want seeding, complete, data out", got.State, got.Detail, got.Progress, full, up)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	for _, r := range savedRows(t, cfg) {
		if r.CompleteAt.IsZero() || r.OwnedAt.IsZero() {
			t.Errorf("row judged: owned_at %v, complete_at %v; want both", r.OwnedAt, r.CompleteAt)
		}
	}
}
