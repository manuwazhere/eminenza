package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// fakeAdopter stands for the service that links torrents. It plans what it is
// asked and says what it was asked; it changes nothing but its own record.
type fakeAdopter struct {
	mu       sync.Mutex
	st       *store.Store
	planned  []requests.AdoptRequest
	chosen   []requests.ChooseRequest
	adopted  []requests.AdoptPlan
	covered  bool   // the item has a download: planning without Replace fails
	planName string // the name of the torrent in the plans, when it is not the default
	orphans  []requests.Orphan
	orphanN  int
	countN   int
	orphErr  error
	copies   requests.CopyCheck // the comparison of the copies, as the page asks it
	adoptErr error
	// checkErr: the adoption is recorded, and its first check fails with it.
	checkErr error
	// another: a second download covers the item too (one the scheduler
	// sent after the plan was shown), so a plan that replaces lists both.
	another bool
	// filesKept and notRemoved are what Adopt says it left behind.
	filesKept  []requests.KeptFiles
	notRemoved []string
	// belowMin: the download replaced is complete and below the minimum
	// ratio of the engine (left to seed unless ForceNow).
	belowMin bool
	// imported: the download replaced is in the library (D36), with these
	// library files; its torrent is complete and below the minimum.
	imported     bool
	libraryFiles []string
	// planErr: planning with Replace fails with it.
	planErr error
	// fetchErr: the file of these releases is not had (PlanChoose fails
	// with it); limit is the time PlanChoose was given, last call.
	fetchErr map[string]error
	limit    time.Duration
	// fetchDelay: how long PlanChoose takes, as a slow indexer.
	fetchDelay time.Duration
}

func (f *fakeAdopter) plan(ar requests.AdoptRequest) (requests.AdoptPlan, error) {
	var req store.Request
	if t := ar.ForTitle; t != nil {
		// The request as it would be made: not in the store.
		req = store.Request{Kind: string(t.Kind), TMDBID: t.TMDBID, Title: "Titolo di prova", Year: 1986}
	} else {
		var err error
		if req, err = f.st.Request(context.Background(), ar.RequestID); err != nil {
			return requests.AdoptPlan{}, err
		}
	}
	tg := requests.AdoptTarget{}
	if ar.Target != nil {
		tg = *ar.Target
	}
	plan := requests.AdoptPlan{AdoptRequest: ar, Request: req, InfoHash: strings.Repeat("c", 40), Name: "Il.Nome.Della.Rosa.1986.1080p-GRP", Size: 4 << 30,
		Title: "Il.Nome.Della.Rosa.1986.1080p-GRP", Quality: "1080p"}
	plan.Target = &tg
	if f.planName != "" {
		plan.Name = f.planName
	}
	plan.InQBT = ar.Hash != ""
	if f.covered {
		if !ar.Replace {
			return plan, fmt.Errorf("%w: Vecchio.Download (in download); per sostituirlo usa -replace", requests.ErrAdoptCovered)
		}
		plan.Replaces = []requests.ReplacePlan{{Grab: store.Grab{ID: 5, Title: "Vecchio.Download", State: store.GrabDownloading}, Remove: true, Note: "torrent rimosso da qBittorrent"}}
		if f.belowMin {
			plan.Replaces[0].Seed = requests.SeedState{Seeding: true, Complete: true, Ratio: .4, MinRatio: 1, Retire: !ar.ForceNow}
			plan.Replaces[0].Note = "completo, rapporto 0,4, sotto il minimo 1: resta a seminare fino al minimo"
			if ar.ForceNow {
				plan.Replaces[0].Note = "completo, rapporto 0,4, sotto il minimo 1: tolto subito, come scelto"
			}
		}
		if f.planErr != nil && ar.Replace {
			return plan, f.planErr
		}
		if f.imported {
			plan.Replaces[0] = requests.ReplacePlan{Grab: store.Grab{ID: 5, Title: "Vecchio.Download", State: store.GrabImported}, Remove: true, Imported: true,
				LibraryFiles: f.libraryFiles, Seed: requests.SeedState{Seeding: true, Complete: true, Ratio: .4, MinRatio: 1, Retire: !ar.ForceNow},
				Note: "resta in libreria e a seminare finché il torrent nuovo non è importato; poi: torrent tolto"}
		}
		if f.another {
			plan.Replaces = append(plan.Replaces, requests.ReplacePlan{Grab: store.Grab{ID: 6, Title: "Arrivato.Dopo", State: store.GrabDownloading}, Remove: true, Note: "torrent rimosso da qBittorrent"})
		}
	}
	if ar.Payload == nil && ar.Hash == "" {
		return plan, errors.New("no source")
	}
	return plan, nil
}

func (f *fakeAdopter) PlanAdopt(_ context.Context, ar requests.AdoptRequest) (requests.AdoptPlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.planned = append(f.planned, ar)
	return f.plan(ar)
}

func (f *fakeAdopter) PlanAdoptForTitle(_ context.Context, tr requests.AdoptTitleRequest) (requests.AdoptPlan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ref := tr.Title
	ar := requests.AdoptRequest{Hash: tr.Hash, Payload: tr.Payload, Target: tr.Target, Chosen: tr.Chosen, ForTitle: &ref}
	f.planned = append(f.planned, ar)
	return f.plan(ar)
}

// AdoptForTitle makes the request when it adopts, as the real one does.
func (f *fakeAdopter) AdoptForTitle(ctx context.Context, plan requests.AdoptPlan) (requests.AdoptResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adopted = append(f.adopted, plan)
	if f.adoptErr != nil {
		return requests.AdoptResult{}, f.adoptErr
	}
	if _, err := f.plan(plan.AdoptRequest); err != nil {
		return requests.AdoptResult{}, err
	}
	var items []store.Item
	if plan.Request.Kind == string(tmdb.KindShow) {
		for _, n := range plan.ForTitle.Seasons {
			items = append(items, store.Item{Season: n})
		}
	} else {
		items = []store.Item{{}}
	}
	req, _, err := f.st.AddRequest(ctx, plan.Request, items)
	if err != nil {
		return requests.AdoptResult{}, err
	}
	return requests.AdoptResult{Grab: store.Grab{ID: 9, RequestID: req.ID, Title: plan.Title}}, f.checkErr
}

func (f *fakeAdopter) PlanChoose(ctx context.Context, cr requests.ChooseRequest) (requests.AdoptPlan, error) {
	if f.fetchDelay > 0 {
		time.Sleep(f.fetchDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chosen = append(f.chosen, cr)
	if d, ok := ctx.Deadline(); ok {
		f.limit = time.Until(d).Round(time.Second)
	}
	if err := f.fetchErr[cr.ReleaseID]; err != nil {
		return requests.AdoptPlan{}, err
	}
	if cr.ReleaseID == "rifiutata" && !cr.Override {
		return requests.AdoptPlan{}, fmt.Errorf("%w: non italiana", requests.ErrChooseRefused)
	}
	tg := requests.AdoptTarget{Season: cr.Season}
	if cr.Episode > 0 {
		tg.Episodes = []int{cr.Episode}
	}
	return f.plan(requests.AdoptRequest{RequestID: cr.RequestID, Payload: &indexerPayload, Target: &tg, Replace: cr.Replace,
		Chosen: &requests.Chosen{ReleaseID: cr.ReleaseID, Quality: "1080p"}})
}

func (f *fakeAdopter) Adopt(_ context.Context, plan requests.AdoptPlan) (requests.AdoptResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adopted = append(f.adopted, plan)
	if f.adoptErr != nil {
		return requests.AdoptResult{}, f.adoptErr
	}
	// As the real one: the plan is made again and must match the one
	// confirmed, or nothing is done.
	if now, err := f.plan(plan.AdoptRequest); err != nil {
		return requests.AdoptResult{}, err
	} else if len(now.Replaces) != len(plan.Replaces) || now.InQBT != plan.InQBT {
		return requests.AdoptResult{}, requests.ErrAdoptChanged
	}
	res := requests.AdoptResult{Grab: store.Grab{ID: 9, Title: plan.Title}, FilesKept: f.filesKept, NotRemoved: f.notRemoved}
	for _, rp := range plan.Replaces {
		if rp.Imported {
			res.WaitingImport = append(res.WaitingImport, "aaaa")
		}
	}
	return res, f.checkErr
}

func (f *fakeAdopter) Orphans(context.Context, requests.TitleSearcher) ([]requests.Orphan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orphanN++
	return f.orphans, f.orphErr
}

func (f *fakeAdopter) OrphanTorrents(context.Context) ([]download.Torrent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.countN++
	var out []download.Torrent
	for _, o := range f.orphans {
		out = append(out, o.Torrent)
	}
	return out, f.orphErr
}

func (f *fakeAdopter) counts() (planned, chosen, adopted int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.planned), len(f.chosen), len(f.adopted)
}

var indexerPayload = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + strings.Repeat("c", 40) + "&dn=Il.Nome.Della.Rosa"}

// tokenOf reads the token of the plan out of a page.
func tokenOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	const mark = `name="piano" value="`
	i := strings.Index(body(w), mark)
	if i < 0 {
		t.Fatalf("no plan token in the page:\n%s", body(w))
	}
	rest := body(w)[i+len(mark):]
	return rest[:strings.Index(rest, `"`)]
}

// savedSearch stores a search of the movie: an accepted release, a refused one.
func (e *env) savedSearch(r store.Request) {
	e.t.Helper()
	err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "buona", Status: store.FoundAccepted, Title: "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", Indexers: "TrackerUno", Size: 4 << 30, Seeders: 12, Score: 100, Quality: "1080p BluRay", FoundAt: e.now},
		{ReleaseID: "rifiutata", Status: store.FoundRejected, Reason: "non italiana (-10000 punti)", Title: "The.Name.Of.The.Rose.1986.1080p-ENG", Indexers: "TrackerDue", Size: 3 << 30, Seeders: 50, Score: -10000, Quality: "1080p", FoundAt: e.now},
		{ReleaseID: "grande", Status: store.FoundAccepted, Title: "Il.Nome.Della.Rosa.2160p", Size: 40 << 30, Score: 100, OverLimit: true, FoundAt: e.now},
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func TestReleasesPageListsTheSavedSearch(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	mustContain(t, e.get(fmt.Sprintf("/richieste/%d/release", r.ID)), "Nessuna ricerca salvata")

	e.savedSearch(r)
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .3) // a download whose release is "rel-aaaa…", not one of these
	w := e.get(fmt.Sprintf("/richieste/%d/release", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", "TrackerUno", "accettata", "scartata", "non italiana (-10000 punti)", "sopra il limite",
		`>Usa questa<`, `>Accetta comunque<`, `name="accetta" value="1"`, `action="richieste/1/release/scegli"`, g.Title+" (in download)")
	mustNotContain(t, w, "Prowlarr non è configurato")
	// "Accetta comunque" is only on what the search refused.
	if n := strings.Count(body(w), `name="accetta"`); n != 1 {
		t.Errorf("%d releases ask to be accepted anyway, want 1", n)
	}

	// A release already sent is marked, with no button.
	e.st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, ReleaseID: "buona", InfoHash: hash40("b"), Title: "x", Method: "manual"})
	if cell := releaseCell(t, body(e.get(fmt.Sprintf("/richieste/%d/release", r.ID))), "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP"); !saysInUse(cell, "in download") || strings.Contains(cell, "<form") {
		t.Errorf("the cell of the release already sent = %q", cell)
	}

	// Without Prowlarr the buttons are off.
	e2 := newEnvWith(t, func(o *Options) { o.Searcher = nil })
	r2 := e2.addMovie()
	e2.savedSearch(r2)
	mustContain(t, e2.get(fmt.Sprintf("/richieste/%d/release", r2.ID)), "Prowlarr non è configurato", ` disabled>`)
}

// A release found through Prowlarr and by the embedded engine is named once
// (message 466), not «LagoTorrents,LagoTorrents · integrato».
func TestReleasesPageNamesAMergedReleaseOnce(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	err := e.st.ReplaceFound(context.Background(), r.ID, 0, 0, []store.FoundRelease{
		{ReleaseID: "unita", Status: store.FoundAccepted, Title: "Il.Nome.Della.Rosa.1986.1080p.ITA-AAA", Indexer: "LagoTorrents", Indexers: "LagoTorrents,LagoTorrents · integrato", Score: 100, FoundAt: e.now},
		{ReleaseID: "due", Status: store.FoundAccepted, Title: "Il.Nome.Della.Rosa.1986.1080p.ITA-BBB", Indexer: "The Pirate Bay", Indexers: "The Pirate Bay,Il Corallo Blu,The Pirate Bay · integrato", Score: 100, FoundAt: e.now},
		{ReleaseID: "sola", Status: store.FoundAccepted, Title: "Il.Nome.Della.Rosa.1986.1080p.ITA-CCC", Indexer: "Alfa · integrato", Indexers: "Alfa · integrato", Score: 100, FoundAt: e.now},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := e.get(fmt.Sprintf("/richieste/%d/release", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, ">LagoTorrents · Prowlarr e integrato<", ">The Pirate Bay · Prowlarr e integrato, Il Corallo Blu<", ">Alfa · integrato<")
	mustNotContain(t, w, "LagoTorrents,LagoTorrents")
}

func TestReleasesPageTabsForAShow(t *testing.T) {
	e := newEnv(t)
	r := e.addShow()
	ctx := context.Background()
	e.st.SetItem(ctx, r.ID, 1, 1, store.StateRequested, "")
	e.st.SetItem(ctx, r.ID, 1, 2, store.StateRequested, "")
	e.st.ReplaceFound(ctx, r.ID, 1, 1, []store.FoundRelease{{ReleaseID: "e1", Status: store.FoundAccepted, Title: "Chernobyl.S01E01.ITA", FoundAt: e.now}})
	e.st.ReplaceFound(ctx, r.ID, 1, 2, []store.FoundRelease{{ReleaseID: "e2", Status: store.FoundAccepted, Title: "Chernobyl.S01E02.ITA", FoundAt: e.now}, {ReleaseID: "e2b", Status: store.FoundFiltered, Title: "Altra.Serie.S01E02", FoundAt: e.now}})
	w := e.get(fmt.Sprintf("/richieste/%d/release", r.ID))
	mustContain(t, w, "Chernobyl.S01E01.ITA", `aria-current="page"`, "stagione=1&amp;episodio=2")
	mustNotContain(t, w, "Chernobyl.S01E02.ITA")
	w = e.get(fmt.Sprintf("/richieste/%d/release?stagione=1&episodio=2", r.ID))
	mustContain(t, w, "Chernobyl.S01E02.ITA", "esclusa", `name="episodio" value="2"`)
}

func TestChoosingAReleaseShowsThePlanAndSendsOnlyOnConfirmation(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Usare questa release?", "Torrent: Il.Nome.Della.Rosa.1986.1080p-GRP", "Assegnato a: film", "Sì, usa questa", "resta valido per 20 minuti")
	mustNotContain(t, w, "Sostituisce")
	if p, c, a := e.adopter.counts(); p != 0 || c != 1 || a != 0 {
		t.Fatalf("planned %d, chosen %d, adopted %d: opening the plan must send nothing", p, c, a)
	}
	token := tokenOf(t, w)

	// Confirming sends once; the same confirmation again does not.
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {token}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Release inviata", "Release scelta: Il.Nome.Della.Rosa.1986.1080p-GRP")
	if _, _, a := e.adopter.counts(); a != 1 || e.adopter.adopted[0].Chosen == nil || e.adopter.adopted[0].Chosen.ReleaseID != "buona" {
		t.Fatalf("adopted = %+v", e.adopter.adopted)
	}
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {token}}), http.StatusGone)
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {"inventato"}}), http.StatusGone)
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{}), http.StatusGone)
	if _, _, a := e.adopter.counts(); a != 1 {
		t.Errorf("a confirmation that was not valid adopted something: %d", a)
	}
}

func TestChoosingARefusedReleaseNeedsAcceptAnyway(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.savedSearch(r)
	path := fmt.Sprintf("/richieste/%d/release/scegli", r.ID)
	w := e.post(path, url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"rifiutata"}})
	mustStatus(t, w, http.StatusBadRequest)
	mustContain(t, w, "la ricerca ha scartato questa release: non italiana")
	w = e.post(path, url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"rifiutata"}, "accetta": {"1"}})
	mustStatus(t, w, http.StatusOK)
	if got := e.adopter.chosen; len(got) != 2 || !got[1].Override {
		t.Errorf("chosen = %+v", got)
	}
	mustStatus(t, e.post(path, url.Values{"stagione": {"0"}}), http.StatusBadRequest) // no release
}

func TestAnItemThatHasADownloadIsReplacedOnlyOnAnExplicitSecondStep(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered = true
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "La voce ha già un download", "Vecchio.Download (in download)", "Sostituisci: mostrami il piano",
		"Se la vecchia è già in libreria, resta lì finché la nuova non è importata; se è ancora in download, si ferma subito")
	mustNotContain(t, w, "-replace", "Sì, usa questa", "Sì, sostituisci", "se non è ancora in libreria")
	if _, _, a := e.adopter.counts(); a != 0 {
		t.Fatal("adopted without the second step")
	}
	// The confirmation of this step is not one of the plan: it must go to the second step first.
	token := tokenOf(t, w)

	w = e.post(fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID), url.Values{"piano": {token}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Questa scelta sostituisce il download attuale", "Sostituisce:", "Vecchio.Download (in download): torrent rimosso da qBittorrent", "Sì, sostituisci e usa questa")
	token = tokenOf(t, w)
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {token}})
	mustStatus(t, w, http.StatusOK)
	if _, _, a := e.adopter.counts(); a != 1 || !e.adopter.adopted[0].Replace || len(e.adopter.adopted[0].Replaces) != 1 {
		t.Errorf("adopted = %+v", e.adopter.adopted)
	}
}

// The confirmation carries out the plan that was shown, not one made again
// at the moment: a download that turned up after the page was shown (the
// scheduler sent a release for the same item) is never removed without
// having been shown. The adoption finds that things changed: 409.
func TestConfirmationCarriesOutThePlanShown(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered = true
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustContain(t, w, "Vecchio.Download")
	mustNotContain(t, w, "Arrivato.Dopo")
	token := tokenOf(t, w)

	e.adopter.another = true // meanwhile
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {token}})
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "la situazione è cambiata dopo il piano")
	if a := e.adopter.adopted; len(a) != 1 || len(a[0].Replaces) != 1 || a[0].Replaces[0].Grab.Title != "Vecchio.Download" {
		t.Errorf("adopted %+v, want the plan shown (replacing Vecchio.Download only)", a)
	}
}

// After a replacement the page of the outcome warns about what was left
// behind: a torrent not removed, and the files of a removed one kept on disk,
// the same way (where they are, why, to remove them by hand). Before, the
// kept files were told in the events only, which no page shows.
func TestTheOutcomeWarnsAboutFilesKept(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered = true
	e.adopter.filesKept = []requests.KeptFiles{{Hash: "aaaa", Path: "/downloads/Vecchio.Download", Shared: true}}
	e.adopter.notRemoved = []string{"bbbb"}
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<li>ATTENZIONE: il torrent sostituito bbbb NON è stato tolto`)
	mustContain(t, w, `<li>ATTENZIONE: il torrent sostituito aaaa è stato tolto, ma i suoi file sono conservati in /downloads/Vecchio.Download perché coincidono con quelli del torrent nuovo: toglili a mano se non servono.</li>`)
}

// The page that offers to replace has a token for the second step only: it
// cannot be confirmed as it is.
func TestTheOfferToReplaceIsNotAPlanToConfirm(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered = true
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustStatus(t, w, http.StatusConflict)
	if _, _, a := e.adopter.counts(); a != 0 {
		t.Errorf("adopted from the offer to replace: %+v", e.adopter.adopted)
	}
}

func TestAnAdoptionThatFailsOrChangedSaysSo(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	e.adopter.adoptErr = requests.ErrAdoptChanged
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "la situazione è cambiata dopo il piano")

	// An error that is not one to show stays generic.
	e.adopter.adoptErr = errors.New("dial tcp 10.1.2.3:8080: secret-looking detail")
	w = e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustStatus(t, w, http.StatusInternalServerError)
	mustNotContain(t, w, "10.1.2.3", "secret-looking")
}

// The torrent is linked and what it replaces is gone, but the first look at it
// fails (a long copy, the database busy): the page says what was done, and not
// that it failed; the monitor goes on. For a title with no request too, which
// has one now.
func TestAnAdoptionRecordedIsSaidThoughItsFirstCheckFails(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered, e.adopter.checkErr = true, context.DeadlineExceeded
	e.adopter.notRemoved = []string{"bbbb"}
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Release scelta", "il torrent sostituito bbbb NON è stato tolto", "Il monitor lo seguirà dal prossimo giro.")

	e = newEnv(t)
	e.adopter.checkErr = context.DeadlineExceeded
	w = e.post("/titolo/tv/87108/torrent", url.Values{"tipo": {"stagione"}, "stagione": {"1"}, "hash": {hash40("a")}})
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	w = e.post(confirm, form)
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Torrent adottato")
}

// A request of episodes only has no season of its own, and its page has the
// button too: the form offers the seasons of its episodes, once each.
func TestTorrentFormOfARequestOfEpisodesOnly(t *testing.T) {
	e := newEnv(t)
	r, _, err := e.st.AddRequest(context.Background(), store.Request{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019},
		[]store.Item{{Season: 2, Episode: 1}, {Season: 1, Episode: 2}, {Season: 1, Episode: 3}, {Episode: 4}})
	if err != nil {
		t.Fatal(err)
	}
	w := e.get(fmt.Sprintf("/richieste/%d/torrent", r.ID))
	mustStatus(t, w, http.StatusOK)
	got := regexp.MustCompile(`<option value="(\d+)"`).FindAllStringSubmatch(body(w), -1)
	if len(got) != 2 || got[0][1] != "1" || got[1][1] != "2" {
		t.Errorf("seasons offered = %v, want 1 and 2", got)
	}
}

func TestPlansExpireAndAreFew(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.savedSearch(r)
	choose := func() string {
		return tokenOf(t, e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}}))
	}
	old := choose()
	e.now = e.now.Add(planTTL + time.Minute)
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {old}}), http.StatusGone)

	first := choose()
	for i := 0; i < planKeep; i++ {
		e.now = e.now.Add(time.Second)
		choose()
	}
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {first}}), http.StatusGone)
}

// ---- a torrent from outside

func multipartBody(t *testing.T, fields map[string]string, file []byte) (*bytes.Buffer, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	if file != nil {
		fw, err := mw.CreateFormFile("file", "x.torrent")
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(file)
	}
	mw.Close()
	return &b, mw.FormDataContentType()
}

func (e *env) postMultipart(target string, fields map[string]string, file []byte) *httptest.ResponseRecorder {
	e.t.Helper()
	b, ct := multipartBody(e.t, fields, file)
	return e.do(http.MethodPost, target, nil, map[string]string{"Content-Type": ct, "_body": b.String()})
}

func torrentFile(name string) []byte {
	return []byte(fmt.Sprintf("d4:infod6:lengthi1e4:name%d:%s12:piece lengthi16384e6:pieces20:%see", len(name), name, strings.Repeat("a", 20)))
}

func TestTorrentFormsOfARequestAndOfATitle(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	w := e.get(fmt.Sprintf("/richieste/%d/torrent", r.ID))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `enctype="multipart/form-data"`, `name="sorgente"`, `type="file"`, `name="hash"`, `name="sostituisci"`, "Mostra il piano", "5,0 MiB",
		"Se la voce ha già un download, sostituiscilo. Se il vecchio è già in libreria, resta lì finché il nuovo non è importato")
	mustNotContain(t, w, "non ancora in libreria")
	mustNotContain(t, w, "Se poi annulli") // the request exists: the sentence is of the form of a title without one
	mustNotContain(t, w, `name="tipo"`)    // a movie holds no season

	s := e.addShow()
	w = e.get(fmt.Sprintf("/richieste/%d/torrent?hash=%s&stagione=1&tipo=stagione", s.ID, hash40("d")))
	mustContain(t, w, `name="tipo"`, `value="`+hash40("d")+`"`, `value="stagione" checked`, `<option value="1" selected>`)

	// A title with no request offers it too, with the seasons TMDB lists.
	w = e.get("/titolo/tv/1399/torrent")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "non è ancora tra le richieste", `action="titolo/tv/1399/torrent"`, `<option value="2"`)
	mustContain(t, w, "Se poi annulli, non resta nessuna richiesta.")
	mustNotContain(t, w, "resta nell'elenco")
	w = e.get("/titolo/movie/7/torrent")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "non è ancora tra le richieste", "Se poi annulli, non resta nessuna richiesta.")
	mustContain(t, e.get("/titolo/movie/7"), `href="titolo/movie/7/torrent"`)
	mustContain(t, e.get("/titolo/movie/192"), `href="richieste/1/torrent"`, `href="richieste/1/release"`)
	mustStatus(t, e.get("/richieste/999/torrent"), http.StatusNotFound)
	mustStatus(t, e.get("/titolo/book/1/torrent"), http.StatusNotFound)
}

func TestTorrentFromAMagnetAndFromAFileGivesAPlan(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	path := fmt.Sprintf("/richieste/%d/torrent", r.ID)

	w := e.post(path, url.Values{"sorgente": {"magnet:?xt=urn:btih:" + hash40("e") + "&dn=Il.Nome.Della.Rosa"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Collegare questo torrent?", "Sì, collega")
	if got := e.adopter.planned; len(got) != 1 || got[0].Payload == nil || !strings.HasPrefix(got[0].Payload.Magnet, "magnet:") || got[0].Replace {
		t.Fatalf("planned = %+v", got)
	}
	if _, _, a := e.adopter.counts(); a != 0 {
		t.Fatal("the plan adopted")
	}

	w = e.postMultipart(path, map[string]string{"sostituisci": "1"}, torrentFile("Il.Nome.Della.Rosa.1986.1080p-GRP"))
	mustStatus(t, w, http.StatusOK)
	got := e.adopter.planned
	if len(got) != 2 || got[1].Payload == nil || len(got[1].Payload.Torrent) == 0 || !got[1].Replace {
		t.Fatalf("planned = %+v", got)
	}

	// An hash of a torrent already in qBittorrent.
	w = e.post(path, url.Values{"hash": {" " + strings.ToUpper(hash40("a")) + " "}})
	mustStatus(t, w, http.StatusOK)
	if got := e.adopter.planned; got[len(got)-1].Hash != hash40("a") {
		t.Errorf("hash = %q", got[len(got)-1].Hash)
	}
}

func TestTorrentFormRefusesWhatIsNotATorrentSource(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	path := fmt.Sprintf("/richieste/%d/torrent", r.ID)
	for name, c := range map[string]struct {
		form url.Values
		want string
	}{
		"nothing":       {url.Values{}, "indica un magnet"},
		"a local path":  {url.Values{"sorgente": {"/etc/passwd"}}, "scrivi un magnet o un indirizzo"},
		"a file:// url": {url.Values{"sorgente": {"file:///etc/passwd"}}, "scrivi un magnet o un indirizzo"},
		"two sources":   {url.Values{"sorgente": {"magnet:?xt=urn:btih:" + hash40("e")}, "hash": {hash40("a")}}, "una sola cosa"},
		"bad magnet":    {url.Values{"sorgente": {"magnet:?dn=senza-hash"}}, "magnet non valido"},
		"bad episodes":  {url.Values{"hash": {hash40("a")}, "tipo": {"episodi"}, "stagione": {"1"}, "episodi": {"uno"}}, "episodio non valido"},
		"no season":     {url.Values{"hash": {hash40("a")}, "tipo": {"stagione"}}, "scegli la stagione"},
	} {
		w := e.post(path, c.form)
		if w.Code != http.StatusBadRequest || !strings.Contains(body(w), c.want) {
			t.Errorf("%s: status %d, want 400 with %q:\n%s", name, w.Code, c.want, body(w))
		}
	}
	if p, _, _ := e.adopter.counts(); p != 0 {
		t.Errorf("%d plans were made from invalid forms", p)
	}
	// A file that is not a torrent, and one that is too big.
	w := e.postMultipart(path, nil, []byte("non sono un torrent"))
	mustStatus(t, w, http.StatusBadRequest)
	mustContain(t, w, "non è un .torrent valido")
	w = e.postMultipart(path, nil, append(torrentFile("x"), make([]byte, maxUpload)...))
	if w.Code != http.StatusBadRequest && w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a file over the limit: status %d", w.Code)
	}
	mustContain(t, w, "troppo grande")
	if p, _, _ := e.adopter.counts(); p != 0 {
		t.Errorf("%d plans were made from invalid files", p)
	}
}

func TestTorrentForATitleWithoutARequestMakesItOnlyForAGoodForm(t *testing.T) {
	e := newEnv(t)
	// A bad form makes nothing.
	mustStatus(t, e.post("/titolo/movie/192/torrent", url.Values{}), http.StatusBadRequest)
	if requestCount(t, e.st) != 0 {
		t.Fatal("a refused form made a request")
	}
	// A show needs the season.
	mustStatus(t, e.post("/titolo/tv/87108/torrent", url.Values{"hash": {hash40("a")}}), http.StatusBadRequest)
	if requestCount(t, e.st) != 0 {
		t.Fatal("a form without a season made a request")
	}

	w := e.post("/titolo/movie/192/torrent", url.Values{"sorgente": {"magnet:?xt=urn:btih:" + hash40("e")}})
	mustStatus(t, w, http.StatusOK)
	// The plan is made for the title: no request is made by it.
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan made a request")
	}
	if got := e.adopter.planned; len(got) != 1 || got[0].RequestID != 0 || got[0].ForTitle == nil || got[0].ForTitle.TMDBID != 192 {
		t.Errorf("planned = %+v", got)
	}

	w = e.post("/titolo/tv/87108/torrent", url.Values{"hash": {hash40("a")}, "stagione": {"2"}, "tipo": {"stagione"}})
	mustStatus(t, w, http.StatusOK)
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan of a show made a request")
	}
	if got := e.adopter.planned; got[len(got)-1].ForTitle == nil || !slices.Equal(got[len(got)-1].ForTitle.Seasons, []int{2}) {
		t.Errorf("planned = %+v, want a plan for the title with season 2", got[len(got)-1])
	}
	// The request is made by the confirmation, with season 2 only.
	action, form := formWithAction(t, body(w), "/collega/conferma")
	mustStatus(t, e.post(action, form), http.StatusOK)
	sr, err := e.st.RequestByTMDB(context.Background(), "tv", 87108)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := e.st.Items(context.Background(), sr.ID)
	if len(items) != 1 || items[0].Season != 2 {
		t.Errorf("items = %+v, want season 2", items)
	}
	// The same title again, with another season: the plan is for the request,
	// the season is added by the confirmation (not by the plan).
	e.post("/titolo/tv/87108/torrent", url.Values{"hash": {hash40("b")}, "stagione": {"1"}, "tipo": {"episodi"}, "episodi": {"1-3"}})
	if items, _ = e.st.Items(context.Background(), sr.ID); len(items) != 1 {
		t.Errorf("items = %+v, want season 2 only until the confirmation", items)
	}
	if got := e.adopter.planned; got[len(got)-1].AddSeason != 1 || got[len(got)-1].RequestID != sr.ID || got[len(got)-1].Target == nil || len(got[len(got)-1].Target.Episodes) != 3 {
		t.Errorf("planned = %+v, want season 1 to add to request %d", got[len(got)-1], sr.ID)
	}
}

func TestNoAdopterMeansNoLinking(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Adopter = nil })
	r := e.addMovie()
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/torrent", r.ID), url.Values{"hash": {hash40("a")}}), http.StatusServiceUnavailable)
	mustStatus(t, e.get("/orfani"), http.StatusServiceUnavailable)
	mustStatus(t, e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {"x"}}), http.StatusServiceUnavailable)
}

// ---- orphans

func (e *env) orphan(name, hash string, sg requests.Suggestion) {
	e.adopter.orphans = append(e.adopter.orphans, requests.Orphan{Torrent: download.Torrent{Hash: hash, Name: name, Size: 4 << 30, Progress: .5}, Suggestion: sg})
}

func TestOrphansPageSuggestsAndNeverLinks(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	rosa := &requests.Candidate{Kind: tmdb.KindMovie, TMDBID: 192, Title: "Il nome della rosa", Year: 1986}
	e.orphan("Il.Nome.Della.Rosa.1986.1080p", hash40("a"), requests.Suggestion{Match: rosa, Request: &r})
	e.orphan("Chernobyl.S01.ITA", hash40("b"), requests.Suggestion{Match: &requests.Candidate{Kind: tmdb.KindShow, TMDBID: 87108, Title: "Chernobyl", Year: 2019}, Target: &requests.AdoptTarget{Season: 1}})
	e.orphan("Serie.Senza.Stagione", hash40("c"), requests.Suggestion{Match: &requests.Candidate{Kind: tmdb.KindShow, TMDBID: 1399, Title: "Serie in corso"}})
	e.orphan("Boh.2001", hash40("d"), requests.Suggestion{Candidates: []requests.Candidate{{Kind: tmdb.KindMovie, TMDBID: 7, Title: "Boh", Year: 2001}}, Note: "ricerca TMDB non riuscita (vedi il log)"})
	e.orphan("Niente", hash40("e"), requests.Suggestion{})

	w := e.get("/orfani")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il.Nome.Della.Rosa.1986.1080p", "Suggerimento: <strong>Il nome della rosa (1986)</strong>", "richiesta 1", "Collega a questa richiesta…",
		fmt.Sprintf(`action="richieste/%d/torrent"`, r.ID),
		"Richiedi e collega…", `action="titolo/tv/87108/torrent"`, `name="tipo" value="stagione"`, "il nome dice S01 (stagione intera)",
		"Scegli la stagione e collega…", `href="titolo/tv/1399/torrent?hash=`+hash40("c")+`"`,
		"Candidato:", `href="titolo/movie/7"`, "ricerca TMDB non riuscita", "Nessun suggerimento")
	mustContain(t, w, `aria-current="page"`)
	// Opening the page links nothing and creates nothing.
	if p, c, a := e.adopter.counts(); p+c+a != 0 || requestCount(t, e.st) != 1 {
		t.Errorf("planned %d chosen %d adopted %d, requests %d", p, c, a, requestCount(t, e.st))
	}

	// A second opening within the lifetime of the list does not ask again.
	e.get("/orfani")
	if e.adopter.orphanN != 1 {
		t.Errorf("orphans asked %d times", e.adopter.orphanN)
	}
	e.now = e.now.Add(orphanTTL + time.Second)
	e.get("/orfani")
	if e.adopter.orphanN != 2 {
		t.Errorf("after the lifetime: asked %d times", e.adopter.orphanN)
	}
}

func TestOrphansPageWhenThereAreNoneOrQBittorrentFails(t *testing.T) {
	e := newEnv(t)
	mustContain(t, e.get("/orfani"), "Nessun torrent orfano: tutti quelli della categoria appartengono a una richiesta.")
	e.now = e.now.Add(time.Hour)
	e.adopter.orphErr = errors.New("dial tcp 10.1.2.3:8080: refused")
	w := e.get("/orfani")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Non riesco a leggere i torrent da qBittorrent")
	mustNotContain(t, w, "10.1.2.3")
}

// ---- status

func TestStatusPage(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Config.Scheduler = true })
	r := e.addMovie()
	e.upcoming = scheduler.Report{Now: e.now, Entries: []scheduler.Entry{
		{Request: r, Row: store.Schedule{RequestID: r.ID, NextAt: e.now.Add(3 * time.Hour), State: store.ScheduleActive}},
		{Request: r, Row: store.Schedule{RequestID: r.ID, Season: 0, NextAt: e.now.Add(time.Hour), State: store.ScheduleSuspended}},
	}}
	e.rounds.RecordMonitor(view.Round{At: e.now, Summary: "2 download seguiti"})
	e.rounds.RecordScheduler(view.Round{At: e.now, Summary: "TMDB non risponde", Failed: true})
	w := e.get("/stato")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Connessioni", "TMDB", "token valido", "risponde", "non risponde", "non configurato", "Prowlarr",
		"Giri automatici", "2 download seguiti", "TMDB non risponde", "Prossime ricerche", "Il nome della rosa (1986)", "Configurazione in uso", "QBT_CATEGORY", `aria-current="page"`)
	// A suspended item is not a next search.
	if n := strings.Count(body(w), `href="richieste/1"`); n != 1 {
		t.Errorf("%d upcoming rows, want 1", n)
	}
	// Nothing secret, and nothing technical from a failed check.
	mustNotContain(t, w, secretToken, secretPass, secretKey, "10.0.0.5")
	mustContain(t, w, "TMDB_READ_TOKEN", "impostato")
}

func TestStatusPageWithoutRoundsOrScheduler(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Upcoming = nil; o.Rounds = nil })
	w := e.get("/stato")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "ancora nessun giro da quando l'app è partita", "Le ricerche automatiche sono spente")
	e2 := newEnv(t)
	mustContain(t, e2.get("/stato"), "Niente in programma")
}

func TestMenuHasMainEntriesAndGearHasOrphansAndStatus(t *testing.T) {
	e := newEnv(t)
	w := e.get("/")
	main := body(w)[strings.Index(body(w), `aria-label="Principale"`):]
	main = main[:strings.Index(main, "</nav>")]
	for _, want := range []string{">Home<", ">Esplora<", ">Libreria<", ">Lista<"} {
		if !strings.Contains(main, want) {
			t.Errorf("main menu lacks %q", want)
		}
	}
	if strings.Contains(main, "Orfani") || strings.Contains(main, "Stato") {
		t.Errorf("Orfani and Stato are in the gear, not in the main menu: %s", main)
	}
	mustContain(t, w, `id="gear-btn"`, `aria-haspopup="menu"`, `aria-expanded="false"`, `aria-controls="gear-menu"`,
		`role="menu"`, `<a role="menuitem" href="orfani">Orfani<span id="orph-dot" hx-get="orfani/punto" hx-trigger="load" hx-swap="innerHTML"></span></a>`, `<a role="menuitem" href="stato">Stato</a>`,
		`<span id="gear-dot" hx-get="ingranaggio/punto"`)
	// The Settings page is not connected (no SettingsBackend): no link to it.
	mustNotContain(t, w, `href="impostazioni"`)
	w = newEnvWith(t, func(o *Options) { o.Settings = &memSettings{} }).get("/")
	mustContain(t, w, `<a role="menuitem" href="impostazioni">Impostazioni</a>`)
	// No inline script and no inline handler: the CSP allows none.
	mustNotContain(t, w, "<script>", " onclick=", " onkeydown=")
}

func TestOrphanDot(t *testing.T) {
	e := newEnv(t)
	// Nothing to show: no content, the header stays as it is.
	mustStatus(t, e.get("/orfani/punto"), http.StatusNoContent)
	e.orphan("Boh.2001", hash40("d"), requests.Suggestion{})
	e.now = e.now.Add(orphanCountTTL + time.Second)
	w := e.get("/orfani/punto")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `class="navdot"`, "Ci sono torrent orfani")
	// The number is kept for a while and asks qBittorrent only (no TMDB).
	e.get("/orfani/punto")
	if e.adopter.countN != 2 || e.adopter.orphanN != 0 {
		t.Errorf("asked qBittorrent %d times, TMDB suggestions %d times", e.adopter.countN, e.adopter.orphanN)
	}
	// A failure leaves the header alone.
	e.now = e.now.Add(time.Hour)
	e.adopter.orphErr = errors.New("refused")
	mustStatus(t, e.get("/orfani/punto"), http.StatusNoContent)
}

func TestNoAdopterMeansNoDot(t *testing.T) {
	e := newEnvWith(t, func(o *Options) { o.Adopter = nil })
	mustStatus(t, e.get("/orfani/punto"), http.StatusNoContent)
}

// A token counts once even when the confirmations arrive together (a double
// click): only one of them reaches the adoption, the others are told the
// plan was used.
func TestATokenIsTakenOnceByConcurrentConfirmations(t *testing.T) {
	var p plans
	p.now = time.Now
	for round := 0; round < 300; round++ {
		token, err := p.put(1, requests.AdoptPlan{}, false)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var taken atomic.Int32
		start := make(chan struct{})
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if _, ok := p.take(token); ok {
					taken.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if n := taken.Load(); n != 1 {
			t.Fatalf("round %d: the token was taken %d times", round, n)
		}
	}
}

// memSettings keeps the settings in memory, over the environment env.
type memSettings struct {
	m   map[string]string
	env config.Config
	dns []string // of the system
}

func (s *memSettings) Environment() config.Config { return s.env }

func (s *memSettings) Settings(context.Context) (map[string]string, error) { return s.m, nil }
func (s *memSettings) SaveSettings(_ context.Context, set map[string]string, unset []string) error {
	if s.m == nil {
		s.m = map[string]string{}
	}
	for k, v := range set {
		s.m[k] = v
	}
	for _, k := range unset {
		delete(s.m, k)
	}
	return nil
}
func (s *memSettings) InUse(start config.Config) config.Config            { return start }
func (s *memSettings) EngineDown() string                                 { return "" }
func (s *memSettings) DNS(context.Context) ([]string, bool)               { return s.dns, true }
func (s *memSettings) ApplySettings(context.Context, config.Config) error { return nil }

// A download replaced, complete and below the minimum ratio of the engine:
// the plan says it seeds on to the minimum (the default), and offers the
// other choice as a plan of its own, shown before the yes; going back is
// offered too. The confirmation carries the choice of the plan shown. With
// nothing below the minimum, no choice is offered.
func TestReplaceBelowTheMinimumOffersTheChoice(t *testing.T) {
	e := newEnv(t)
	e.adopter.covered, e.adopter.belowMin = true, true
	r := e.addMovie()
	e.savedSearch(r)
	w := e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "resta a seminare fino al minimo", fmt.Sprintf(`action="richieste/%d/collega/subito"`, r.ID), `name="subito" value="si"`, "Toglilo subito invece")
	mustNotContain(t, w, "Lascialo seminare fino al minimo (consigliato)")

	w = e.post(fmt.Sprintf("/richieste/%d/collega/subito", r.ID), url.Values{"piano": {tokenOf(t, w)}, "subito": {"si"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "tolto subito, come scelto", "Hai scelto di togliere subito", `name="subito" value="no"`, "Lascialo seminare fino al minimo (consigliato)")
	w = e.post(fmt.Sprintf("/richieste/%d/collega/conferma", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustStatus(t, w, http.StatusOK)
	if got := e.adopter.adopted; len(got) != 1 || !got[0].ForceNow || got[0].Replaces[0].Seed.Retire {
		t.Errorf("adopted = %+v, want the plan that removes now", got)
	}

	e.adopter.belowMin = false
	w = e.post(fmt.Sprintf("/richieste/%d/release/scegli", r.ID), url.Values{"stagione": {"0"}, "episodio": {"0"}, "release": {"buona"}})
	w = e.post(fmt.Sprintf("/richieste/%d/collega/sostituisci", r.ID), url.Values{"piano": {tokenOf(t, w)}})
	mustNotContain(t, w, "collega/subito")
}

// «Aggiungi un torrent…» for an episode or a special refuses a torrent whose
// name says another episode, as «Usa questa» of «Cerca torrent» does: the
// plan is not shown. A season, a whole season or a name that says nothing is
// planned as it always was.
func TestAddATorrentForAnEpisodeRefusesAnotherEpisode(t *testing.T) {
	for _, c := range []struct {
		name, torrent string
		form          url.Values
		status        int
	}{
		{"another episode", "Serie.S01E05.1080p-GRP", url.Values{"tipo": {"episodi"}, "stagione": {"1"}, "episodi": {"1-3"}}, http.StatusConflict},
		{"the episodes asked", "Serie.S01E01-E03.1080p-GRP", url.Values{"tipo": {"episodi"}, "stagione": {"1"}, "episodi": {"1-3"}}, http.StatusOK},
		{"the episodes asked in another order", "Serie.S01E01-E03.1080p-GRP", url.Values{"tipo": {"episodi"}, "stagione": {"1"}, "episodi": {"3,1,2"}}, http.StatusOK},
		{"the episodes asked twice", "Serie.S01E01-E03.1080p-GRP", url.Values{"tipo": {"episodi"}, "stagione": {"1"}, "episodi": {"1,1-3"}}, http.StatusOK},
		{"others, in another order", "Serie.S01E01-E03.1080p-GRP", url.Values{"tipo": {"episodi"}, "stagione": {"1"}, "episodi": {"4,1"}}, http.StatusConflict},
		{"a season asked: not an episode", "Serie.S01E05.1080p-GRP", url.Values{"tipo": {"stagione"}, "stagione": {"1"}}, http.StatusOK},
		{"a special that says a season", "Serie.S02.1080p-GRP", url.Values{"tipo": {"speciali"}, "episodi": {"1"}}, http.StatusConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.adopter.planName = c.torrent
			c.form.Set("hash", hash40("a"))
			w := e.post("/titolo/tv/87108/torrent", c.form)
			mustStatus(t, w, c.status)
			if c.status == http.StatusConflict {
				mustContain(t, w, "Il torrent non si può usare", "dice")
				mustNotContain(t, w, "/collega/conferma")
			}
		})
	}
}

func (a *fakeAdopter) CopyCheck(int64, int, int) requests.CopyCheck {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.copies
}
