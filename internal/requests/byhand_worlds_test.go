package requests

import (
	"context"
	"errors"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// sends counts what is sent and removed through a downloader; refuse makes a
// send fail.
type sends struct {
	Torrents
	added, removed int
}

func (s *sends) Add(ctx context.Context, o download.AddOptions) error {
	s.added++
	return s.Torrents.Add(ctx, o)
}

func (s *sends) Delete(ctx context.Context, hash string, files bool) error {
	s.removed++
	return s.Torrents.Delete(ctx, hash, files)
}

func countSends(s *Service) *sends {
	c := &sends{Torrents: s.Torrents}
	s.Torrents = c
	return c
}

func setHand(t *testing.T, st *store.Store, id int64) {
	t.Helper()
	if err := st.SetByHand(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
}

// The automatic replacement (D48), of a film, of a film asked at 2160p (message
// 656) and of a double by two episodes: never of a title by hand, neither when
// it is so from the start nor when it becomes so during the search or while the
// file is fetched. The old one stays as it was.
func TestByHandIsNeverUpgraded(t *testing.T) {
	t.Parallel()
	const uhd = "Il.Nome.Della.Rosa.1986.2160p.WEB-DL.x265.ITA-UHD"
	for _, kind := range []string{"movie", "movie at 2160p", "group"} {
		for _, when := range []string{"never", "before", "search", "file"} {
			t.Run(kind+"/"+when, func(t *testing.T) {
				t.Parallel()
				var svc *Service
				var id int64
				var results []indexer.Release
				var up func(*testing.T) UpgradeResult
				ix := (*fakeIndexer)(nil)
				if kind == "group" {
					w := newShowWorld(t, upDouble, map[string]int{"Serie Finta - S01E01-E02.mkv": 1})
					results = []indexer.Release{up1080("E01"), up1080("E02")}
					svc, id, up, ix = w.svc, w.req.ID, w.upgrade, w.ix
				} else {
					w := newUpgradeWorld(t)
					results = []indexer.Release{rel(upNew1080, 4*gib, 10)}
					if kind == "movie at 2160p" {
						results = append(results, rel(uhd, 9*gib, 10))
						if err := w.st.SetQuality(ctx, w.req.ID, 2160); err != nil {
							t.Fatal(err)
						}
					}
					svc, id, up, ix = w.svc, w.req.ID, w.upgrade, w.ix
				}
				was, _ := svc.Store.Grabs(ctx, id)
				c := countSends(svc)
				ix.search = func(indexer.Query) []indexer.Release {
					if when == "search" {
						setHand(t, svc.Store, id)
					}
					return results
				}
				files := 0
				svc.Indexer = &hookIndexer{Indexer: svc.Indexer, file: func(context.Context, indexer.Release) error {
					if files++; when == "file" {
						setHand(t, svc.Store, id)
					}
					return nil
				}}
				if when == "before" {
					setHand(t, svc.Store, id)
				}
				res := up(t)
				if when == "never" {
					if want := map[bool]int{true: 2, false: 1}[kind == "group"]; c.added != want || res.Status != UpgradeSent {
						t.Errorf("automatic: %d sent, %+v", c.added, res)
					}
					return
				}
				now, _ := svc.Store.Grabs(ctx, id)
				if c.added != 0 || c.removed != 0 || res.Status == UpgradeSent || len(now) != len(was) || now[0].State != was[0].State || now[0].RemovePending {
					t.Errorf("%d sent, %d removed, %+v; grabs %+v", c.added, c.removed, res, now)
				}
				if when == "before" && (res.Searched || len(ix.queries) != 0) {
					t.Errorf("searched for nothing: %+v", res)
				}
				if when == "file" && files == 0 {
					t.Error("no file was fetched: nothing is proved")
				}
			})
		}
	}
}

// A replaced download still in the client is taken up again with no Add: it is
// a send like the others, and only the person makes it.
func TestByHandReviveInPlaceIsOfThePerson(t *testing.T) {
	t.Parallel()
	for _, byHand := range []bool{false, true} {
		for _, by := range []Chooser{ByProgram, ByPerson} {
			re := newReviveEnv(t, true, false)
			plan, err := re.svc.PlanChoose(ctx, ChooseRequest{By: by, RequestID: re.movie.ID, ReleaseID: re.fg.ReleaseID, Replace: true})
			if err != nil || plan.Revive == nil || plan.Revive.How != ReviveInClient {
				t.Fatalf("setup: %+v, %v", plan.Revive, err)
			}
			if byHand {
				setHand(t, re.st, re.movie.ID)
			}
			_, err = re.svc.Adopt(ctx, plan)
			if byHand && by == ByProgram {
				if g := re.grab(t, re.r.ID); !errors.Is(err, ErrChoiceByHand) || len(re.resumed) != 0 || g.State != store.GrabReplaced || !g.RemovePending {
					t.Errorf("the program: %v, resumed %v, grab %+v", err, re.resumed, g)
				}
			} else if err != nil || len(re.resumed) != 1 {
				t.Errorf("by hand %v, by %d: %v, resumed %v", byHand, by, err, re.resumed)
			}
		}
	}
}

// A held pack whose torrent is broken stays, for a title by hand: it is never
// removed by itself (TestHeldBrokenTorrents is the automatic one).
func TestByHandHeldBrokenStays(t *testing.T) {
	t.Parallel()
	for _, invalid := range []bool{false, true} {
		for _, byHand := range []bool{false, true} {
			h := newHeldEnv(t, "it")
			h.incomplete()
			c := countSends(h.svc)
			h.svc.Torrents = brokenTorrents{Torrents: c, hash: h.pack.InfoHash, invalid: invalid, conflict: !invalid}
			if byHand {
				setHand(t, h.st, h.req.ID)
			}
			h.check(t)
			h.check(t)
			if byHand != (c.removed == 0) || c.added != 0 {
				t.Errorf("invalid %v, by hand %v: %d removed, %d sent", invalid, byHand, c.removed, c.added)
			}
			if byHand && (h.state(t, h.pack) != store.GrabHeld || len(h.discarded(t)) != 0) {
				t.Errorf("invalid %v: pack %s, discarded %v", invalid, h.state(t, h.pack), h.discarded(t))
			}
		}
	}
}

// A magnet of the program that turns out to say nothing is left for another
// pack; not if the title has become by hand meanwhile: what is on its way stays.
func TestByHandMagnetIsNotLeft(t *testing.T) {
	t.Parallel()
	for _, byHand := range []bool{false, true} {
		w := newNamedWorld(t, 6, 6)
		w.unread(t, "U", 6, true)
		w.season(t, "", "720p", "P", 1, 6)
		w.search(t)
		if got := w.groups(t); got != "U" {
			t.Fatalf("setup: sent %q", got)
		}
		if byHand {
			setHand(t, w.st, w.req.ID)
		}
		c := countSends(w.svc)
		for range 4 {
			w.round(t, true)
		}
		if byHand && (c.added != 0 || c.removed != 0 || w.grabOf(t, "U").State != store.GrabDownloading) || !byHand && c.added == 0 {
			t.Errorf("by hand %v: %d sent, %d removed, %+v", byHand, c.added, c.removed, w.grabOf(t, "U"))
		}
	}
}

// A send of the program cut by a stop is not made at the start, whoever chooses.
func TestAReservedGrabIsNotSentAtTheStart(t *testing.T) {
	t.Parallel()
	b := newHandBench(t)
	r := b.offer(handMovieA, 6)
	req := b.movie(t, true)
	if _, err := b.st.AddGrab(ctx, store.Grab{RequestID: req.ID, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: r.Title, Method: "torrent", State: store.GrabReserved}); err != nil {
		t.Fatal(err)
	}
	b.svc = b.again()
	b.round(t)
	b.round(t)
	b.wantSent(t)
}

// again is the service of a new process on the same database.
func (b *handBench) again() *Service {
	s := b.svc
	return &Service{Store: s.Store, TMDB: s.TMDB, Indexer: s.Indexer, Torrents: s.Torrents, SavePath: s.SavePath, Profile: s.Profile, Now: s.Now, AddedWait: s.AddedWait, Log: s.Log}
}

// «Prendi la serie completa» is of the person, on a title by hand too; the same
// plan of the program is refused, before anything.
func TestByHandSeriesTakenByThePersonOnly(t *testing.T) {
	t.Parallel()
	e, both, _ := seriesEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{both} }
	req := e.showRequest(t, 1)
	setHand(t, e.st, req.ID)
	if _, err := e.svc.Process(ctx, req.ID, false); err != nil {
		t.Fatal(err)
	}
	c := countSends(e.svc)
	for _, by := range []Chooser{ByProgram, ByPerson} {
		plan, err := e.svc.PlanSeries(ctx, SeriesRequest{By: by, RequestID: req.ID, Season: 1, ReleaseID: both.ID()})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.svc.TakeSeries(ctx, plan)
		if want := int(by); c.added != want || errors.Is(err, ErrChoiceByHand) != (by == ByProgram) || by == ByPerson && err != nil {
			t.Errorf("by %d: %d sent, %v", by, c.added, err)
		}
	}
}

// The person takes what they want of a title by hand: one that fits, one that
// was refused, a pack, more episodes, a torrent adopted.
func TestByHandThePersonSends(t *testing.T) {
	t.Parallel()
	const refused = "Il.Nome.Della.Rosa.1986.ENG.1080p.BluRay.x264-NO"
	for name, c := range map[string]struct {
		offer   func(b *handBench) indexer.Release
		season  int
		episode int
	}{
		"fits":         {func(b *handBench) indexer.Release { return b.offer(handMovieA, 6) }, 0, 0},
		"refused":      {func(b *handBench) indexer.Release { return b.offer(refused, 6) }, 0, 0},
		"pack":         {func(b *handBench) indexer.Release { return b.offerFiles(handPack+"A", 6, 1, 3) }, 1, 0},
		"pack too big": {func(b *handBench) indexer.Release { return b.offerFiles(handPack+"BIG", 60, 1, 3) }, 1, 0},
		"more episodes": {func(b *handBench) indexer.Release {
			return b.offerFiles("Serie.Finta.S01E01-E02.ITA.1080p.WEB-DL.x264-A", 4, 1, 2)
		}, 1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := newHandBench(t)
			over(b)
			r := c.offer(b)
			req := store.Request{}
			if c.season > 0 {
				req = b.show(t, true, 1)
			} else {
				req = b.movie(t, true)
			}
			b.search(t, req.ID)
			b.wantSent(t)
			plan, err := b.svc.PlanChoose(ctx, ChooseRequest{By: ByPerson, RequestID: req.ID, Season: c.season, Episode: c.episode, ReleaseID: r.ID(), Override: name == "refused"})
			if err != nil {
				t.Fatal(err)
			}
			res, err := b.svc.Adopt(ctx, plan)
			if err != nil {
				t.Fatal(err)
			}
			if g := res.Grab; g.Method != MethodManual || !g.State.Active() {
				t.Errorf("grab = %+v", g)
			}
			b.wantSent(t, r)
			b.search(t, req.ID)
			b.round(t)
			b.wantSent(t, r)
		})
	}
	t.Run("adopted", func(t *testing.T) {
		b := newHandBench(t)
		r := b.offer(handMovieA, 6)
		req := b.movie(t, true)
		p := b.ix.payloads[r.Title]
		for _, by := range []Chooser{ByProgram, ByPerson} {
			plan, err := b.svc.PlanAdopt(ctx, AdoptRequest{By: by, RequestID: req.ID, Payload: &p, Target: &AdoptTarget{}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = b.svc.Adopt(ctx, plan); by == ByProgram && !errors.Is(err, ErrChoiceByHand) || by == ByPerson && err != nil {
				t.Errorf("by %d: %v", by, err)
			}
		}
		b.wantSent(t, r)
	})
}

// Who chooses is written when the request is born, by every way that makes one:
// the setting, or what the person said; the setting changed after counts for
// the new ones only.
func TestWhoChoosesIsWrittenWithTheRequest(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	for _, setting := range []bool{false, true} {
		for _, said := range []*bool{nil, &yes, &no} {
			want := setting
			if said != nil {
				want = *said
			}
			for _, way := range []string{"movie", "show", "followed", "adopted"} {
				if way == "adopted" && said != nil {
					continue // it says nothing of its own
				}
				b := newHandBench(t)
				over(b)
				b.svc.ReleaseByHand = func(context.Context) (bool, error) { return setting, nil }
				var opts []CreateOption
				if said != nil {
					opts = append(opts, WithChoice(*said))
				}
				kind, id, seasons := tmdb.KindMovie, 192, []int(nil)
				switch way {
				case "show":
					kind, id, seasons = tmdb.KindShow, 7, []int{1}
				case "followed":
					kind, id, opts = tmdb.KindShow, 7, append(opts, Follow())
				}
				if way == "adopted" {
					r := b.offer(handMovieA, 6)
					p := b.ix.payloads[r.Title]
					plan, err := b.svc.PlanAdoptForTitle(ctx, AdoptTitleRequest{By: ByPerson, Title: TitleRef{Kind: kind, TMDBID: id}, Payload: &p, Target: &AdoptTarget{}})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := b.svc.AdoptForTitle(ctx, plan); err != nil {
						t.Fatal(err)
					}
				} else if _, _, err := b.svc.Create(ctx, kind, id, seasons, opts...); err != nil {
					t.Fatal(err)
				}
				b.svc.ReleaseByHand = func(context.Context) (bool, error) { return !setting, nil }
				req, err := b.st.RequestByTMDB(ctx, string(kind), id)
				if err != nil || req.ByHand != want {
					t.Errorf("%s, setting %v, said %v: by hand %v, %v", way, setting, said, req.ByHand, err)
				}
				if again, created, err := b.svc.Create(ctx, kind, id, seasons, onlyFollow(way)...); err != nil || created || again.ByHand != want {
					t.Errorf("%s asked again: %v, %v, %v", way, again.ByHand, created, err)
				}
			}
		}
	}
	// A setting that cannot be read makes no request.
	b := newHandBench(t)
	b.svc.ReleaseByHand = func(context.Context) (bool, error) { return false, errors.New("disk") }
	if _, _, err := b.svc.Create(ctx, tmdb.KindMovie, 192, nil); err == nil {
		t.Error("created without knowing who chooses")
	}
}

func onlyFollow(way string) []CreateOption {
	if way == "followed" {
		return []CreateOption{Follow()}
	}
	return nil
}
