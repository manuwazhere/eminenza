package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A torrent tells when it was added and when it was first complete: zero
// before the end, then the moment the engine saw it complete, after the
// moment it was added. Both stay the same after a restart.
func TestTorrentDates(t *testing.T) {
	t.Parallel()
	s, _, hs := seeder(t, "Film", map[string]int{"film.mkv": 2 << 20})
	cfg := testConfig(t)
	l := newEngine(t, cfg)
	ctx := context.Background()
	before := time.Now().Truncate(time.Second)
	if err := l.Add(ctx, download.AddOptions{URLs: []string{magnetTo(hs.V1, "Film", peerAddr(t, s))}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	got, err := l.Get(ctx, hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	if got.AddedAt.Before(before) || got.AddedAt.After(time.Now()) {
		t.Errorf("AddedAt = %v, want between %v and now", got.AddedAt, before)
	}
	if !got.CompletedAt.IsZero() {
		t.Errorf("CompletedAt of a paused torrent with no data = %v, want zero", got.CompletedAt)
	}
	added := got.AddedAt
	if err := l.Resume(ctx, hs.V1); err != nil {
		t.Fatal(err)
	}
	got = waitFor(t, l, hs.V1, 30*time.Second, func(tor download.Torrent) bool { return !tor.CompletedAt.IsZero() })
	if got.Progress != 1 || got.CompletedAt.Before(added) || got.CompletedAt.After(time.Now()) {
		t.Errorf("complete: progress %v, CompletedAt %v; want 1, between %v and now", got.Progress, got.CompletedAt, added)
	}
	completed := got.CompletedAt

	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	r := newEngine(t, cfg)
	again, err := r.Get(ctx, hs.V1)
	if err != nil {
		t.Fatal(err)
	}
	if !again.AddedAt.Equal(added.Truncate(time.Second)) && !again.AddedAt.Equal(added) {
		t.Errorf("AddedAt after a restart = %v, want %v", again.AddedAt, added)
	}
	if !again.CompletedAt.Equal(completed.Truncate(time.Second)) && !again.CompletedAt.Equal(completed) {
		t.Errorf("CompletedAt after a restart = %v, want %v", again.CompletedAt, completed)
	}
}
