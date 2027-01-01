package requests

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Three accepted releases, all refused for good by the engine (the tries
// are maxDownloadTries): the note says so, and that no other accepted
// release is left to try; never «nessuna release accettata», untrue with
// three accepted (fourth review of 21 November, note 6). They are
// discarded.
func TestThreeReleasesRefusedForGoodTellIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8), rel(movieC, gibs(8), 7)}
	}
	e.qbt.addErr = nil
	e.qbt.onAdd = func() error { return unsafeRefused }
	req := e.movieRequest(t)
	res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Pick != nil {
		t.Fatalf("result = %+v, %v; want nothing sent", res, err)
	}
	const want = "3 release rifiutate dal motore (solo BitTorrent v2, o file che uscirebbero dalla cartella o finirebbero sui file di un altro torrent); nessun'altra release accettata da provare"
	if res.Note != want {
		t.Errorf("note = %q, want %q", res.Note, want)
	}
	it := e.item(t, req.ID, 0, 0)
	if it.State != store.StateNotFound || it.Note != want {
		t.Errorf("item = %s %q, want %s %q", it.State, it.Note, store.StateNotFound, want)
	}
	if strings.Contains(it.Note, "nessuna release accettata") {
		t.Errorf("note %q says none was accepted", it.Note)
	}
	for _, title := range []string{movieA, movieB, movieC} {
		if !discardedFor(t, e, req.ID, title) {
			t.Errorf("%s not discarded", title)
		}
	}
}

// One release refused for good and two whose files cannot be fetched: the
// note tells both, and that the next search tries again the ones not
// fetched (they are not discarded); no next ones, none is left.
func TestRefusedAndNotFetchedTellBoth(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8), rel(movieC, gibs(8), 7)}
	}
	e.ix.failTitle = map[string]bool{movieB: true, movieC: true}
	refuseFirstUnsafe(e)
	req := e.movieRequest(t)
	res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Pick != nil {
		t.Fatalf("result = %+v, %v; want nothing sent", res, err)
	}
	const want = "1 release rifiutata dal motore (solo BitTorrent v2, o file che uscirebbero dalla cartella o finirebbero sui file di un altro torrent), 2 non scaricabili (file della release non ottenuto); alla prossima ricerca si riprovano quelle non scaricabili"
	if res.Note != want {
		t.Errorf("note = %q, want %q", res.Note, want)
	}
	if it := e.item(t, req.ID, 0, 0); it.Note != want {
		t.Errorf("item note = %q, want %q", it.Note, want)
	}
	if !discardedFor(t, e, req.ID, movieA) {
		t.Errorf("%s not discarded", movieA)
	}
	d, err := e.st.Discarded(ctx, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range e.remembered(t, req.ID, 0, 0) {
		if (f.Title == movieB || f.Title == movieC) && d[f.ReleaseID] {
			t.Errorf("%s discarded, want it tried again", f.Title)
		}
	}
}

// movieD is a fourth accepted release, after movieC.
const movieD = "Il.Nome.Della.Rosa.1986.ITA.1080p.BluRay.x264-DDD"

// The only accepted release, refused for good: the note promises no next
// ones, there are none (review of c, message 044, finding 2).
func TestOneReleaseRefusedForGoodPromisesNoNext(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(movieA, gibs(8), 9)}
	}
	e.qbt.addErr = nil
	e.qbt.onAdd = func() error { return unsafeRefused }
	req := e.movieRequest(t)
	res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Pick != nil {
		t.Fatalf("result = %+v, %v; want nothing sent", res, err)
	}
	const want = "1 release rifiutata dal motore (solo BitTorrent v2, o file che uscirebbero dalla cartella o finirebbero sui file di un altro torrent); nessun'altra release accettata da provare"
	if res.Note != want {
		t.Errorf("note = %q, want %q", res.Note, want)
	}
	if it := e.item(t, req.ID, 0, 0); it.Note != want {
		t.Errorf("item note = %q, want %q", it.Note, want)
	}
}

// Four accepted releases, all refused for good: the tries end at
// maxDownloadTries with the fourth untried, so the note says the next
// search tries the next ones; it does, and then none is left.
func TestRefusedWithNextOnesLeftTellsThem(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8), rel(movieC, gibs(8), 7), rel(movieD, gibs(8), 6)}
	}
	e.qbt.addErr = nil
	e.qbt.onAdd = func() error { return unsafeRefused }
	req := e.movieRequest(t)
	res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Pick != nil {
		t.Fatalf("result = %+v, %v; want nothing sent", res, err)
	}
	const want = "3 release rifiutate dal motore (solo BitTorrent v2, o file che uscirebbero dalla cartella o finirebbero sui file di un altro torrent); alla prossima ricerca si provano le successive"
	if res.Note != want {
		t.Errorf("note = %q, want %q", res.Note, want)
	}
	if discardedFor(t, e, req.ID, movieD) {
		t.Errorf("%s discarded, want it left for the next search", movieD)
	}
	res, err = e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Pick != nil {
		t.Fatalf("second result = %+v, %v; want nothing sent", res, err)
	}
	const next = "1 release rifiutata dal motore (solo BitTorrent v2, o file che uscirebbero dalla cartella o finirebbero sui file di un altro torrent); nessun'altra release accettata da provare"
	if res.Note != next {
		t.Errorf("second note = %q, want %q", res.Note, next)
	}
	if !discardedFor(t, e, req.ID, movieD) {
		t.Errorf("%s not discarded after its try", movieD)
	}
}

// One refused for good, two not fetched, a fourth accepted untried: the
// note tells both and promises the next ones too.
func TestRefusedAndNotFetchedWithNextOnesLeft(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.ix.search = func(indexer.Query) []indexer.Release {
		return []indexer.Release{rel(movieA, gibs(8), 9), rel(movieB, gibs(8), 8), rel(movieC, gibs(8), 7), rel(movieD, gibs(8), 6)}
	}
	e.ix.failTitle = map[string]bool{movieB: true, movieC: true}
	refuseFirstUnsafe(e)
	req := e.movieRequest(t)
	res, err := e.svc.ProcessItem(ctx, req.ID, 0, 0, false)
	if err != nil || res.Pick != nil {
		t.Fatalf("result = %+v, %v; want nothing sent", res, err)
	}
	const want = "1 release rifiutata dal motore (solo BitTorrent v2, o file che uscirebbero dalla cartella o finirebbero sui file di un altro torrent), 2 non scaricabili (file della release non ottenuto); alla prossima ricerca si riprovano quelle non scaricabili e si provano le successive"
	if res.Note != want {
		t.Errorf("note = %q, want %q", res.Note, want)
	}
}
