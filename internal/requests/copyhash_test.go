package requests

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The copies of every torrent of an item, sent or discarded, get their hash
// (message 492); before, only the ones of a torrent added by hand.

func hash40(c string) string { return strings.Repeat(c, 40) }

// copyEnv is a film with the grabs given and the checking indexer.
func copyEnv(t *testing.T, found []indexer.Release, hashes map[string]string, grabs ...store.Grab) (*env, *checkingIndexer, store.Request, []store.Grab) {
	t.Helper()
	e := newEnv(t)
	ci := &checkingIndexer{fakeIndexer: e.ix, hashes: hashes, fail: map[string]bool{}}
	e.svc.Indexer = ci
	m := e.movieRequest(t)
	for i := range grabs {
		g := grabs[i]
		g.RequestID = m.ID
		added, err := e.st.AddGrab(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		added.State = g.State
		if err := e.st.UpdateGrab(ctx, added); err != nil {
			t.Fatal(err)
		}
		grabs[i] = added
	}
	e.ix.search = func(indexer.Query) []indexer.Release { return slices.Clone(found) }
	return e, ci, m, grabs
}

func (e *env) setMovie(t *testing.T, id int64, state store.State) {
	t.Helper()
	if err := e.st.SetItem(ctx, id, 0, 0, state, ""); err != nil {
		t.Fatal(err)
	}
}

func (e *env) research(t *testing.T, id int64) {
	t.Helper()
	if _, err := e.svc.ResearchItem(ctx, id, 0, 0); err != nil {
		t.Fatal(err)
	}
}

const blockedFilm = "Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-FERMA"

// A copy of a torrent sent by a search is checked: it is that torrent, by
// its hash, and its row says so.
func TestCopyOfASentTorrentIsChecked(t *testing.T) {
	e, ci, m, _ := copyEnv(t, []indexer.Release{noHash("Altra", "pagina", handMovie, gibs(8)), noHash(integ, "uno", handMovie+".mkv", gibs(8))},
		map[string]string{"uno": handHash},
		store.Grab{ReleaseID: "guid:pagina", InfoHash: handHash, Title: handMovie, Size: gibs(8), Method: MethodManual, State: store.GrabImported})
	e.setMovie(t, m.ID, store.StateSent)
	e.research(t, m.ID)
	if !slices.Equal(ci.checked, []string{"uno"}) {
		t.Errorf("checked = %q, want the copy only", ci.checked)
	}
	saved := savedByGUID(t, e, m.ID)
	if f := saved["uno"]; f.InfoHash != handHash {
		t.Errorf("copy = %+v, want the hash of the grab", f)
	}
	// The row of the release sent keeps the ID its grab knows it by.
	if f := saved["pagina"]; f.ReleaseID != "guid:pagina" {
		t.Errorf("row of the grab = %+v, want its own ID", f)
	}
}

// At most MaxHashChecks in all, whatever the torrents: first the copies of
// a torrent added by hand, then of a blocked one, of one sent, of the
// replaced ones.
func TestCopiesAreCheckedInOrder(t *testing.T) {
	name := func(g string) string { return "Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-" + g }
	var found []indexer.Release
	for _, g := range []string{"TOLTA", "INVIATA", "FERMA", "MANO"} {
		found = append(found, noHash(integ, g, name(g), gibs(8)))
	}
	grab := func(g, id, hash, method string, state store.GrabState) store.Grab {
		return store.Grab{ReleaseID: id, InfoHash: hash, Title: name(g), Size: gibs(8), Method: method, State: state}
	}
	e, ci, m, _ := copyEnv(t, found, map[string]string{"TOLTA": hash40("1"), "INVIATA": hash40("2"), "FERMA": hash40("3"), "MANO": hash40("4")},
		grab("TOLTA", "guid:a", hash40("1"), MethodManual, store.GrabReplaced),
		grab("INVIATA", "guid:b", hash40("2"), MethodManual, store.GrabImported),
		grab("FERMA", "guid:c", hash40("3"), MethodManual, store.GrabStalled),
		grab("MANO", "adopted:"+hash40("4"), hash40("4"), MethodAdopted, store.GrabDownloading))
	e.setMovie(t, m.ID, store.StateSent)
	e.research(t, m.ID)
	if want := []string{"MANO", "FERMA", "INVIATA"}; !slices.Equal(ci.checked, want) {
		t.Errorf("checked = %q, want %q", ci.checked, want)
	}
	// The next search has their hashes, and goes on with the one left.
	ci.checked = nil
	e.research(t, m.ID)
	if want := []string{"TOLTA"}; !slices.Equal(ci.checked, want) {
		t.Errorf("checked again = %q, want %q", ci.checked, want)
	}
}

// A twin of a blocked download that gets its hash is left out by the hash,
// also when the discard is saved with the ID of the page only: BlockedTwin
// no longer sees it. With another hash it is a real alternative and goes.
func TestTwinOfABlockedOneByItsHash(t *testing.T) {
	for _, c := range []struct {
		name, hash string
		fail, sent bool
	}{{"the same torrent", handHash, false, false}, {"another torrent", hash40("c"), false, true}, {"not checked", "", true, false}} {
		t.Run(c.name, func(t *testing.T) {
			e, ci, m, _ := copyEnv(t, []indexer.Release{noHash(integ, "gemella", blockedFilm, gibs(8))}, map[string]string{"gemella": c.hash},
				store.Grab{ReleaseID: "guid:pagina", InfoHash: handHash, Title: blockedFilm, Size: gibs(8), Method: "torrent", State: store.GrabReplaced})
			ci.fail["gemella"] = c.fail
			if err := e.st.Discard(ctx, m.ID, "guid:pagina", blockedFilm, blockedReason+"nessun progresso"); err != nil {
				t.Fatal(err)
			}
			if _, err := e.svc.Process(ctx, m.ID, false); err != nil && !c.sent {
				t.Fatal(err)
			}
			if !slices.Equal(ci.checked, []string{"gemella"}) {
				t.Errorf("checked = %q", ci.checked)
			}
			rows := e.remembered(t, m.ID, 0, 0)
			if len(rows) != 1 || (rows[0].Status == store.FoundAccepted) != c.sent || rows[0].InfoHash != c.hash {
				t.Errorf("rows = %+v, want accepted %v", rows, c.sent)
			}
			if got := len(e.qbt.added) > 0; got != c.sent {
				t.Errorf("sent %v, want %v", got, c.sent)
			}
		})
	}
}

// The alternatives of a grab blocked now, known by its page: the twin with
// its hash is not one, the copy with another hash is.
func TestAlternativesOfABlockedOneAfterTheCheck(t *testing.T) {
	e, _, m, grabs := copyEnv(t, []indexer.Release{noHash(integ, "gemella", blockedFilm, gibs(8)), noHash(integ, "altra", blockedFilm, gibs(8))},
		map[string]string{"gemella": handHash, "altra": hash40("c")},
		store.Grab{ReleaseID: "guid:pagina", InfoHash: handHash, Title: blockedFilm, Size: gibs(8), Method: "torrent", State: store.GrabStalled})
	e.setMovie(t, m.ID, store.StateSent)
	e.research(t, m.ID)
	alts, why, err := e.svc.alternatives(ctx, grabs[0], e.svc.log())
	if err != nil {
		t.Fatal(err)
	}
	if len(alts) != 1 || alts[0].GUID != "altra" {
		t.Errorf("alternatives = %+v (%s), want the other torrent only", alts, why)
	}
}

// A copy with the hash of the grab in the library is not an upgrade of it,
// though the grab is known by the ID of its page.
func TestCopyOfTheLibraryIsNoUpgrade(t *testing.T) {
	old := store.Grab{ID: 1, ReleaseID: "guid:pagina", InfoHash: handHash, ExtraHashes: []string{hash40("e")}, Title: handMovie}
	pick := func(id string) *upgradeCandidate {
		d := scoring.Decision{Candidate: scoring.Candidate{ID: id, Name: handMovie, Size: gibs(8)}, Info: release.Parse(handMovie)}
		p, _, _ := upgradeAmong{old: old, grabs: []store.Grab{old}}.pick([]scoring.Decision{d})
		return p
	}
	for _, id := range []string{"guid:pagina", handHash, hash40("e")} {
		if p := pick(id); p != nil {
			t.Errorf("%s: picked %+v, the torrent of the library itself", id, p.d)
		}
	}
	if pick(hash40("c")) == nil {
		t.Error("another torrent is not picked")
	}
}

// A check has its own time: a site that does not answer leaves the row as
// it is and the search ends.
func TestHashCheckHasItsOwnTime(t *testing.T) {
	was := hashCheckTimeout
	hashCheckTimeout = 20 * time.Millisecond
	t.Cleanup(func() { hashCheckTimeout = was })
	e, ci, m, _ := copyEnv(t, []indexer.Release{noHash(integ, "uno", handMovie, gibs(8))}, nil,
		store.Grab{ReleaseID: "guid:pagina", InfoHash: handHash, Title: handMovie, Size: gibs(8), Method: MethodManual, State: store.GrabDownloading})
	ci.hang = true
	e.setMovie(t, m.ID, store.StateSent)
	e.research(t, m.ID)
	if f := savedByGUID(t, e, m.ID)["uno"]; len(ci.checked) != 1 || f.GUID != "uno" || f.InfoHash != "" {
		t.Errorf("checked %q, row %+v; want one try and no hash", ci.checked, f)
	}
}
