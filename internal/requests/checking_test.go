package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// seedingRemover makes the fake qBittorrent a downloader that seeds to a
// minimum ratio of 1, as the embedded engine: torrents retired are noted,
// and DeleteIncomplete answers ErrBecameComplete when completed is set.
type seedingRemover struct {
	TorrentRemover
	mu        sync.Mutex
	retired   []string
	completed bool
}

func (s *seedingRemover) SeedRatios() (float64, float64) { return 1, 0 }

func (s *seedingRemover) Retire(_ context.Context, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retired = append(s.retired, hash)
	return nil
}

func (s *seedingRemover) DeleteIncomplete(ctx context.Context, hash string, files bool) error {
	s.mu.Lock()
	completed := s.completed
	s.mu.Unlock()
	if completed {
		return fmt.Errorf("delete torrent %s: %w", hash, download.ErrBecameComplete)
	}
	return s.TorrentRemover.Delete(ctx, hash, files)
}

// A torrent being checked: complete or not is not known, so the plan
// decides nothing for it and says to try again at the end of the check,
// and the confirmation is refused with nothing removed.
func TestDeleteWhileATorrentIsChecked(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), State: download.StateSettling, Checking: true, Detail: "checkingDL", Progress: 1, ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	e.d.Torrents = &seedingRemover{TorrentRemover: e.d.Torrents}
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := plan.Torrents[0]; !tp.Checking || tp.Remove || tp.Retire || !strings.Contains(tp.Note, "riprova allora") {
		t.Fatalf("plan = %+v, want nothing decided while checked", tp)
	}
	if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrTorrentChecking) || !strings.Contains(err.Error(), "riprova a controllo finito") {
		t.Fatalf("Execute = %v, want ErrTorrentChecking", err)
	}
	if len(e.qbt.deletes) != 0 || !e.exists(t, id) {
		t.Errorf("deletes %v, request there %v: want nothing done", e.qbt.deletes, e.exists(t, id))
	}
}

// A check that starts after the plan: the confirmation is refused too.
func TestDeleteRefusedWhenACheckStartsAfterThePlan(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), State: download.StateActive, Progress: .5, ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	e.d.Torrents = &seedingRemover{TorrentRemover: e.d.Torrents}
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	e.qbt.Lock()
	tell(&e.qbt.Entries[0], "checkingDL")
	e.qbt.Unlock()
	if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrTorrentChecking) {
		t.Fatalf("Execute = %v, want ErrTorrentChecking", err)
	}
	if len(e.qbt.deletes) != 0 || !e.exists(t, id) {
		t.Errorf("deletes %v: want nothing done", e.qbt.deletes)
	}
}

// Planned as not complete (it goes at once), it completes between the last
// check of the plan and its removal: the engine refuses it, and it is left
// to seed to the minimum, the default; never removed by force.
func TestDeleteOfATorrentThatCompletedMeanwhile(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), State: download.StateActive, Progress: .5, ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	sr := &seedingRemover{TorrentRemover: e.d.Torrents}
	e.d.Torrents = sr
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := plan.Torrents[0]; !tp.Remove || tp.Retire || tp.Complete {
		t.Fatalf("plan = %+v, want not complete, removed now", tp)
	}
	sr.completed = true
	out, err := e.d.Execute(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if o := out.Torrents[0]; !o.Retired || o.Removed || !strings.Contains(o.Note, "completato nel frattempo") {
		t.Errorf("outcome = %+v, want left to seed", o)
	}
	if len(e.qbt.deletes) != 0 || len(sr.retired) != 1 {
		t.Errorf("deletes %v, retired %v", e.qbt.deletes, sr.retired)
	}
}

// A replacement of a torrent being checked is refused at the plan, with
// the same message.
func TestReplaceWhileTheOldTorrentIsChecked(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	old := e.ours(movieName, 1)
	tell(&e.qbt.Entries[0], "checkingUP")
	e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: old, InfoHash: old, Title: movieName, Method: "torrent"})
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	newer := e.ours("Il.Nome.Della.Rosa.1986.720p.BluRay.x264.ITA-ALTRO", 0.2)
	e.svc.Torrents = seedingService{e.svc.Torrents}
	if _, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Hash: newer, Replace: true}); !errors.Is(err, ErrTorrentChecking) {
		t.Fatalf("PlanAdopt = %v, want ErrTorrentChecking", err)
	}
	e.untouched(t)
}

type seedingService struct{ Torrents }

func (seedingService) SeedRatios() (float64, float64)       { return 1, 0 }
func (seedingService) Retire(context.Context, string) error { return nil }
