package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

const filmName = "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP"

// adoptEnv is the engine as serve opens it, a movie request, and the
// service of the requests over the engine, with a library to import into.
type adoptEnv struct {
	cfg config.Config
	st  *store.Store
	eng *embedded.Engine
	svc *requests.Service
	req store.Request
}

func newAdoptEnv(t *testing.T) *adoptEnv {
	t.Helper()
	cfg := embeddedConfig(t)
	cfg.MoviesDir = t.TempDir()
	cfg.SeedRatioMin = 1
	st := openStore(t)
	a := &adoptEnv{cfg: cfg, st: st}
	a.open(t)
	var err error
	a.req, _, err = st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986, Runtime: 131}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// open starts the engine (again) and the service over it.
func (a *adoptEnv) open(t *testing.T) {
	t.Helper()
	d, closeDL, err := OpenDownloader(a.cfg, a.st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	a.eng = d.(*embedded.Engine)
	if a.svc, _, err = NewBareServiceWith(a.cfg, a.st, nil, d, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
}

// addByHand writes a film in the folder of the downloads and adds its
// .torrent by hand; it returns the hash once the engine has checked it.
func (a *adoptEnv) addByHand(t *testing.T) string { return a.addNamed(t, filmName) }

// addNamed is addByHand with the name of the folder and of the film.
func (a *adoptEnv) addNamed(t *testing.T, filmName string) string {
	t.Helper()
	dir := filepath.Join(a.cfg.DownloadDir, filmName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 1<<20)
	rand.Read(data)
	if err := os.WriteFile(filepath.Join(dir, filmName+".mkv"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 256 << 10}
	if err := info.BuildFromFilePath(dir); err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{}
	var err error
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	if err := a.eng.AddManual(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Name: "film.torrent", Data: buf.Bytes()}}}); err != nil {
		t.Fatal(err)
	}
	hash := mi.HashInfoBytes().HexString()
	a.waitRole(t, hash, func(tor download.Torrent) bool { return tor.Progress == 1 })
	a.waitChecked(t, hash) // at 100% the check may not be over yet
	return hash
}

func (a *adoptEnv) waitRole(t *testing.T, hash string, ok func(download.Torrent) bool) download.Torrent {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		ts, _ := a.eng.ListAll(context.Background())
		for _, tor := range ts {
			if tor.Has(hash) && ok(tor) {
				return tor
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("torrent %s: %+v", hash, ts)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitChecked waits for the end of the check of a torrent: at 100% it may
// be checked still for a moment, and Remove refuses one being checked
// (download.ErrChecking).
func (a *adoptEnv) waitChecked(t *testing.T, hash string) {
	t.Helper()
	a.waitRole(t, hash, func(tor download.Torrent) bool { return !tor.Checking })
}

func (a *adoptEnv) grabs(t *testing.T) []store.Grab {
	t.Helper()
	gs, err := a.st.Grabs(context.Background(), a.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return gs
}

// A torrent added by hand is linked to a request: the plan says it is
// added by hand and becomes the request's, the confirmation makes it one of
// the requests in the engine and records the grab (adopted: never replaced
// on its own), and the monitor imports it as any other.
func TestAdoptATorrentAddedByHand(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdoptEnv(t)
	hash := a.addByHand(t)
	// At 100% the check may not be over: the monitor would leave the grab
	// for its next round (in completamento), not import it in this one.
	a.waitChecked(t, hash)
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Manual || !plan.InQBT || !plan.Complete || len(plan.Files) != 1 {
		t.Fatalf("plan = %+v", plan)
	}
	text := view.AdoptPlanText(plan)
	if !strings.Contains(strings.Join(text.Sections[0].Lines, "\n"), "aggiunto a mano nel motore, già scaricato") {
		t.Errorf("plan text = %+v", text.Sections[0])
	}
	if ts, _ := a.eng.List(ctx); len(ts) != 0 {
		t.Fatalf("a plan changed the engine: %+v", ts)
	}
	res, err := a.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Grab.Method != requests.MethodAdopted {
		t.Errorf("grab = %+v, want adopted", res.Grab)
	}
	if tor := a.waitRole(t, hash, func(download.Torrent) bool { return true }); tor.Role != download.RoleManaged {
		t.Errorf("role after the adoption = %s, want managed", tor.Role)
	}
	rep, err := a.svc.Check(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if gs := a.grabs(t); len(gs) != 1 || gs[0].State != store.GrabImported {
		// Rare (2 rounds of go test ./... in 24 on 22 November, none on the
		// library v1.61.0): what the adoption left (it imports at once a
		// torrent complete and checked), what the monitor saw, and whether
		// the check of the torrent ends by itself, for the next time.
		t.Logf("the adoption: grab %s, note %q", res.Grab.State, res.Grab.Note)
		t.Logf("the monitor: %d checked, %d busy (left to the next round), %d orphans", len(rep.Checks), len(rep.Busy), len(rep.Orphans))
		for _, c := range rep.Checks {
			if c.Torrent != nil {
				t.Logf("the monitor: action %q, note %q; torrent %s %q, checking %v, progress %v", c.Action, c.Grab.Note, c.Torrent.State, c.Torrent.Detail, c.Torrent.Checking, c.Torrent.Progress)
			} else {
				t.Logf("the monitor: action %q, note %q; no torrent", c.Action, c.Grab.Note)
			}
		}
		for i, wait := range []time.Duration{0, 200 * time.Millisecond} {
			time.Sleep(wait)
			ts, err := a.eng.List(ctx)
			for _, tor := range ts {
				if tor.Has(hash) {
					t.Logf("list %d: %s %q, checking %v, progress %v", i+1, tor.State, tor.Detail, tor.Checking, tor.Progress)
				}
			}
			if err != nil {
				t.Logf("list %d: %v", i+1, err)
			}
		}
		t.Errorf("grabs after a round of the monitor = %+v, want imported", gs)
	}
}

// A retiring torrent (its request deleted, seeding to the minimum) is not
// linked: the plan says why, nothing changes.
func TestAdoptARetiringTorrentRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdoptEnv(t)
	hash := a.addByHand(t)
	if err := a.eng.Adopt(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if err := a.eng.Retire(ctx, hash); err != nil {
		t.Fatal(err)
	}
	_, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: hash})
	if err == nil || !strings.Contains(err.Error(), "in semina fino al minimo, poi si toglie da solo: non si collega") {
		t.Fatalf("plan of a retiring torrent = %v", err)
	}
	if gs := a.grabs(t); len(gs) != 0 {
		t.Errorf("grabs = %+v", gs)
	}
}

// What was planned is no longer true at the confirmation: nothing happens.
// Made one of the requests meanwhile (here by hand of the engine): the plan
// made again is not "added by hand" (ErrAdoptChanged). Linked to another
// request meanwhile: ErrAdoptShared. Removed meanwhile: an error, no grab.
func TestAdoptOfAManualTorrentChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, change := range map[string]func(t *testing.T, a *adoptEnv, hash string) error{
		"made one of the requests": func(t *testing.T, a *adoptEnv, hash string) error {
			return a.eng.Adopt(ctx, hash)
		},
		"linked to another request": func(t *testing.T, a *adoptEnv, hash string) error {
			other, _, err := a.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 193, Title: "Altro", Year: 1990}, []store.Item{{}})
			if err != nil {
				return err
			}
			plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: other.ID, Hash: hash})
			if err != nil {
				return err
			}
			_, err = a.svc.Adopt(ctx, plan)
			return err
		},
		"removed": func(t *testing.T, a *adoptEnv, hash string) error {
			a.waitChecked(t, hash)
			return a.eng.Remove(ctx, hash, false)
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAdoptEnv(t)
			hash := a.addByHand(t)
			plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: hash})
			if err != nil {
				t.Fatal(err)
			}
			if err := change(t, a, hash); err != nil {
				t.Fatal(err)
			}
			_, err = a.svc.Adopt(ctx, plan)
			switch name {
			case "made one of the requests":
				if !errors.Is(err, requests.ErrAdoptChanged) {
					t.Errorf("confirmation = %v, want ErrAdoptChanged", err)
				}
			case "linked to another request":
				if !errors.Is(err, requests.ErrAdoptShared) {
					t.Errorf("confirmation = %v, want ErrAdoptShared", err)
				}
			default:
				if err == nil {
					t.Error("confirmation of a torrent removed went through")
				}
			}
			if gs := a.grabs(t); len(gs) != 0 {
				t.Errorf("grabs of the request = %+v, want none", gs)
			}
		})
	}
}

// The process dies between Adopt and the transaction (here: Adopt alone,
// then a restart). The torrent is one of the requests with no grab: an
// orphan, in Orfani; the monitor does not touch it on its own; it is
// adopted again as any orphan, no more "added by hand".
func TestDeathBetweenAdoptAndTheGrab(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdoptEnv(t)
	hash := a.addByHand(t)
	if err := a.eng.Adopt(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if err := a.eng.Close(); err != nil {
		t.Fatal(err)
	}
	a.open(t)
	tor := a.waitRole(t, hash, func(tor download.Torrent) bool { return tor.Progress == 1 })
	if tor.Role != download.RoleManaged {
		t.Fatalf("role after the restart = %s, want managed (Adopt was saved)", tor.Role)
	}
	a.waitChecked(t, hash) // the rounds of the monitor below see it settled
	orphans, err := a.svc.OrphanTorrents(ctx)
	if err != nil || len(orphans) != 1 || !orphans[0].Has(hash) {
		t.Fatalf("orphans = %+v, %v; want the torrent", orphans, err)
	}
	for range 3 {
		rep, err := a.svc.Check(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Orphans) != 1 {
			t.Errorf("orphans of the round = %+v", rep.Orphans)
		}
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DownloadDir, filmName, filmName+".mkv")); err != nil {
		t.Errorf("the file of the orphan: %v, want it untouched", err)
	}
	a.waitRole(t, hash, func(tor download.Torrent) bool { return tor.Role == download.RoleManaged })
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Manual || !plan.InQBT {
		t.Errorf("plan of the orphan = manual %v, in the client %v; want an orphan of the requests", plan.Manual, plan.InQBT)
	}
	if _, err := a.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if gs := a.grabs(t); len(gs) != 1 {
		t.Errorf("grabs = %+v, want the adoption", gs)
	}
}

// racingEngine is the engine with a search that sends another release for
// the item while the adoption makes the torrent one of the requests.
type racingEngine struct {
	*embedded.Engine
	race func()
}

func (r racingEngine) Adopt(ctx context.Context, hash string) error {
	err := r.Engine.Adopt(ctx, hash)
	r.race()
	return err
}

// The grab cannot be recorded after Adopt (a search covered the item
// meanwhile): the adoption fails with ErrAdoptCovered and the torrent goes
// back to the hand (Release), never left one of the requests with no grab.
func TestAdoptOfAManualTorrentNotRecordedGoesBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdoptEnv(t)
	hash := a.addByHand(t)
	other := strings.Repeat("e", 40)
	a.svc.Torrents = racingEngine{Engine: a.eng, race: func() {
		if _, err := a.st.AddGrab(ctx, store.Grab{RequestID: a.req.ID, ReleaseID: "search:" + other, InfoHash: other, Title: "Altra release", Method: "magnet"}); err != nil {
			t.Error(err)
		}
	}}
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: hash})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.Adopt(ctx, plan); !errors.Is(err, requests.ErrAdoptCovered) {
		t.Fatalf("adoption with the item covered meanwhile = %v, want ErrAdoptCovered", err)
	}
	if tor := a.waitRole(t, hash, func(download.Torrent) bool { return true }); tor.Role != download.RoleManual {
		t.Errorf("role after the adoption not recorded = %s, want manual again", tor.Role)
	}
	if gs := a.grabs(t); len(gs) != 1 || gs[0].InfoHash != other {
		t.Errorf("grabs = %+v, want only the one of the search", gs)
	}
}

// The rules of the adoption hold for a torrent added by hand: an item with
// a download takes no other unless «sostituisci»; with it, the plan says
// what it replaces.
func TestAdoptOfAManualTorrentKeepsTheRules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdoptEnv(t)
	hash := a.addByHand(t)
	other := strings.Repeat("e", 40)
	if _, err := a.st.AddGrab(ctx, store.Grab{RequestID: a.req.ID, ReleaseID: "search:" + other, InfoHash: other, Title: "Altra release", Method: "magnet"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: hash}); !errors.Is(err, requests.ErrAdoptCovered) {
		t.Errorf("plan for an item with a download = %v, want ErrAdoptCovered", err)
	}
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: hash, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Manual || len(plan.Replaces) != 1 || plan.Replaces[0].Grab.InfoHash != other {
		t.Errorf("plan with «sostituisci» = manual %v, replaces %+v", plan.Manual, plan.Replaces)
	}
	if tor := a.waitRole(t, hash, func(download.Torrent) bool { return true }); tor.Role != download.RoleManual {
		t.Errorf("a plan changed the role: %s", tor.Role)
	}
}

// The status of the engine counts all its torrents, those added by hand
// too («N torrent nel motore» of the Status page).
func TestDownloaderStatusCountsTheManual(t *testing.T) {
	a := newAdoptEnv(t)
	a.addByHand(t)
	st, err := ReadDownloaderStatus(context.Background(), a.eng)
	if err != nil || st.Torrents != 1 {
		t.Errorf("status = %+v, %v; want 1 torrent, the one added by hand", st, err)
	}
}
