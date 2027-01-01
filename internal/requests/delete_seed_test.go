package requests

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// seedingTorrents is a downloader that seeds to a minimum ratio, as the
// embedded engine: a TorrentRemover and a Retirer, with its torrents in a
// map. Retire refuses one not complete, as the engine does.
type seedingTorrents struct {
	mu       sync.Mutex
	torrents map[string]download.Torrent
	minimum  float64
	retired  []string
	deleted  []string // "hash deleteFiles"
	// beforeGet, when set, runs at each Get, before the fake answers and
	// without its lock: what changes while a delete reads.
	beforeGet func()
}

var errNotComplete = errors.New("not complete")

func (s *seedingTorrents) Get(_ context.Context, hash string) (download.Torrent, error) {
	if s.beforeGet != nil {
		s.beforeGet()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.torrents[hash]
	if !ok {
		return download.Torrent{}, download.ErrNoTorrent
	}
	return t, nil
}

func (s *seedingTorrents) Delete(_ context.Context, hash string, files bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.torrents, hash)
	s.deleted = append(s.deleted, hash+" "+map[bool]string{true: "true", false: "false"}[files])
	return nil
}

func (s *seedingTorrents) SeedRatios() (float64, float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.minimum, 0
}

func (s *seedingTorrents) Retire(_ context.Context, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.torrents[hash]
	switch {
	case !ok:
		return download.ErrNoTorrent
	case t.Progress < 1:
		return errNotComplete
	}
	delete(s.torrents, hash) // List and Get show it no more
	s.retired = append(s.retired, hash)
	return nil
}

func (s *seedingTorrents) set(hash string, f func(*download.Torrent)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.torrents[hash]
	f(&t)
	s.torrents[hash] = t
}

// newSeedEnv is a delete with a downloader that seeds to the minimum ratio
// 1, holding the given torrents (inside savePath, with their files).
func newSeedEnv(t *testing.T, torrents ...download.Torrent) (*deleteEnv, *seedingTorrents) {
	t.Helper()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	s := &seedingTorrents{torrents: map[string]download.Torrent{}, minimum: 1}
	for _, tor := range torrents {
		tor.Name, tor.ContentPath = "Film "+tor.Hash[:1], savePath+"/Film "+tor.Hash[:1]
		s.torrents[tor.Hash] = tor
	}
	return &deleteEnv{st: st, d: &Deleter{Store: st, Torrents: s, SavePath: savePath,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}, s
}

// With a downloader that seeds to a minimum ratio, «delete everything»
// leaves a complete torrent below the minimum to seed to it (Retire), and
// removes at once, with its files, one at the minimum or over it and one not
// complete (decided on 11 November).
func TestDeleteRetiresBelowTheMinimum(t *testing.T) {
	t.Parallel()
	e, s := newSeedEnv(t,
		download.Torrent{Hash: hash('a'), Progress: 1, Ratio: 0.4},
		download.Torrent{Hash: hash('b'), Progress: 1, Ratio: 1},
		download.Torrent{Hash: hash('c'), Progress: 0.5, Ratio: 0},
	)
	id := e.request(t, 1, hash('a'), hash('b'), hash('c'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		h                     byte
		retire, remove, files bool
		complete              bool
		ratio                 float64
	}{
		{'a', true, false, true, true, 0.4},
		{'b', false, true, true, true, 1},
		{'c', false, true, true, false, 0},
	} {
		tp := planFor(t, plan, hash(c.h))
		if !tp.Seeding || tp.Retire != c.retire || tp.Remove != c.remove || tp.DeleteFiles != c.files ||
			tp.Complete != c.complete || tp.Ratio != c.ratio || tp.MinRatio != 1 {
			t.Errorf("torrent %c: plan %+v, want retire=%v remove=%v files=%v complete=%v ratio=%v minimum 1",
				c.h, tp, c.retire, c.remove, c.files, c.complete, c.ratio)
		}
	}
	if len(s.retired)+len(s.deleted) != 0 {
		t.Fatal("Plan changed something")
	}
	out, err := e.d.Execute(ctx, plan)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Join(s.retired, ",") != hash('a') {
		t.Errorf("retired = %v, want only %c", s.retired, 'a')
	}
	if want := hash('b') + " true," + hash('c') + " true"; strings.Join(s.deleted, ",") != want {
		t.Errorf("deleted = %v, want %s", s.deleted, want)
	}
	if !out.Torrents[0].Retired || out.Torrents[0].Removed || !out.Torrents[1].Removed || out.Torrents[1].Retired {
		t.Errorf("outcomes = %+v", out.Torrents)
	}
	if e.exists(t, id) {
		t.Error("request still in the database")
	}
}

// The other choices and modes never retire: the forced removal at once,
// -keep-files (the torrent goes, its files stay) and -db-only (nothing
// touched, nothing read).
func TestDeleteBelowTheMinimumOtherChoices(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		mode    DeleteMode
		below   BelowMinimum
		deleted string
		seeding bool
	}{
		{"remove now", DeleteAll, RemoveNow, hash('a') + " true", true},
		{"keep files", KeepFiles, RetireInBackground, hash('a') + " false", true},
		{"db only", DBOnly, RetireInBackground, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, s := newSeedEnv(t, download.Torrent{Hash: hash('a'), Progress: 1, Ratio: 0.4})
			e.d.BelowMinimum = c.below
			id := e.request(t, 1, hash('a'))
			ctx := context.Background()
			plan, err := e.d.Plan(ctx, id, c.mode)
			if err != nil {
				t.Fatal(err)
			}
			if tp := plan.Torrents[0]; tp.Retire || tp.Seeding != c.seeding {
				t.Errorf("plan %+v, want no retire, seeding=%v", tp, c.seeding)
			}
			if _, err := e.d.Execute(ctx, plan); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(s.retired) != 0 || strings.Join(s.deleted, ",") != c.deleted {
				t.Errorf("retired %v, deleted %v; want none retired, deleted %q", s.retired, s.deleted, c.deleted)
			}
		})
	}
}

// The plan confirmed is the one shown: when the decision about the minimum
// is no longer the same at Execute (the ratio reached the minimum, the
// download completed, the minimum was raised), nothing is done, not even in
// the library, and the request stays. A ratio that changes without changing
// the decision does not count.
func TestDeleteSeedDecisionChanged(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		tor     download.Torrent
		change  func(*seedingTorrents)
		changed bool
	}{
		{"ratio reached the minimum", download.Torrent{Progress: 1, Ratio: 0.4},
			func(s *seedingTorrents) { s.set(hash('a'), func(t *download.Torrent) { t.Ratio = 1.01 }) }, true},
		{"download completed", download.Torrent{Progress: 0.9},
			func(s *seedingTorrents) { s.set(hash('a'), func(t *download.Torrent) { t.Progress = 1 }) }, true},
		{"minimum raised", download.Torrent{Progress: 1, Ratio: 1.2},
			func(s *seedingTorrents) { s.mu.Lock(); s.minimum = 1.5; s.mu.Unlock() }, true},
		{"ratio grew below the minimum", download.Torrent{Progress: 1, Ratio: 0.4},
			func(s *seedingTorrents) { s.set(hash('a'), func(t *download.Torrent) { t.Ratio = 0.9 }) }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.tor.Hash = hash('a')
			e, s := newSeedEnv(t, c.tor)
			id := e.request(t, 1, hash('a'))
			movies, inLib, _ := e.withImports(t, id)
			e.d.MoviesDir = movies
			ctx := context.Background()
			plan, err := e.d.Plan(ctx, id, DeleteAll)
			if err != nil {
				t.Fatal(err)
			}
			c.change(s)
			_, err = e.d.Execute(ctx, plan)
			if !c.changed {
				if err != nil {
					t.Fatalf("Execute: %v", err)
				}
				if len(s.retired) != 1 || e.exists(t, id) {
					t.Errorf("retired %v, request there %v; want it retired and the request deleted", s.retired, e.exists(t, id))
				}
				return
			}
			if !errors.Is(err, ErrDeleteChanged) {
				t.Fatalf("Execute = %v, want ErrDeleteChanged", err)
			}
			if len(s.retired)+len(s.deleted) != 0 || !e.exists(t, id) {
				t.Errorf("retired %v, deleted %v, request there %v: want nothing done", s.retired, s.deleted, e.exists(t, id))
			}
			for _, p := range inLib {
				if !exists(p) {
					t.Errorf("library file %s removed", p)
				}
			}
		})
	}
}

// A torrent that cannot be retired when the delete reaches it (no longer
// complete) is an error and the request stays: never a forced removal in its
// place.
func TestDeleteRetireRefused(t *testing.T) {
	t.Parallel()
	e, s := newSeedEnv(t, download.Torrent{Hash: hash('a'), Progress: 1, Ratio: 0.4})
	id := e.request(t, 1, hash('a'))
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	// The decision is read again first (same), then the torrent is no
	// longer complete when Retire comes.
	gets := 0
	s.beforeGet = func() {
		if gets++; gets == 2 {
			s.set(hash('a'), func(t *download.Torrent) { t.Progress = 0.99 })
		}
	}
	out, err := e.d.Execute(ctx, plan)
	if err == nil || !errors.Is(out.Torrents[0].Err, errNotComplete) {
		t.Fatalf("Execute = %v, outcome %+v; want the refusal of Retire", err, out.Torrents)
	}
	if len(s.deleted) != 0 || !e.exists(t, id) {
		t.Errorf("deleted %v, request there %v; want nothing removed and the request kept", s.deleted, e.exists(t, id))
	}
}
