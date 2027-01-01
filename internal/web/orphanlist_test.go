package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// D56 (B): with the embedded engine the page of the orphans lists every
// torrent that no request has, the ones added by hand included.

// suggestingAdopter is the fake adopter that can also suggest, as the real
// service does, and notes for which torrents it was asked.
type suggestingAdopter struct {
	*fakeAdopter
	smu    sync.Mutex
	asked  []string
	titles map[string]requests.Suggestion // by hash
}

func (a *suggestingAdopter) Suggest(_ context.Context, _ requests.TitleSearcher, ts []download.Torrent) ([]requests.Orphan, error) {
	a.smu.Lock()
	defer a.smu.Unlock()
	var out []requests.Orphan
	for _, t := range ts {
		a.asked = append(a.asked, t.Hash)
		out = append(out, requests.Orphan{Torrent: t, Suggestion: a.titles[t.Hash]})
	}
	return out, nil
}

// It removes orphans of the requests too (orphanActor), as the service does;
// the removal itself is tested with the real one.
func (a *suggestingAdopter) PlanOrphanRemove(context.Context, string, bool, requests.BelowMinimum) (requests.OrphanRemovePlan, error) {
	return requests.OrphanRemovePlan{}, errors.New("not here")
}

func (a *suggestingAdopter) RemoveOrphan(context.Context, requests.OrphanRemovePlan) (requests.OrphanOutcome, error) {
	return requests.OrphanOutcome{}, errors.New("not here")
}

func (a *suggestingAdopter) askedFor() []string {
	a.smu.Lock()
	defer a.smu.Unlock()
	return slices.Clone(a.asked)
}

func orphanItems() []view.DownloadItem {
	tor := func(c, name string, role download.Role, mod func(*download.Torrent)) view.DownloadItem {
		t := download.Torrent{Hash: hash40(c), Name: name, Size: 1e9, Progress: 1, State: download.StateActive, Role: role}
		if mod != nil {
			mod(&t)
		}
		return view.DownloadItem{T: t}
	}
	return []view.DownloadItem{
		tor("a", "Manuale.Film.2000.1080p", download.RoleManual, nil),
		tor("b", "Gestito.Senza.Richiesta.S01.ITA", download.RoleManaged, nil),
		tor("c", "Vecchio.In.Semina", download.RoleRetiring, nil),
		tor("d", "Manuale.Invalido", download.RoleManual, func(t *download.Torrent) { t.Invalid = true }),
		tor("e", "Manuale.In.Conflitto", download.RoleManual, func(t *download.Torrent) { t.Conflict = true }),
		tor("1", "Manuale.In.Controllo", download.RoleManual, func(t *download.Torrent) { t.Checking, t.Progress = true, .4 }),
		{T: download.Torrent{Hash: hash40("2"), Name: "Gia.Di.Una.Richiesta", Role: download.RoleManaged}, RequestID: 5, RequestTitle: "Altro"},
		tor("3", "Gestito.Invalido.Senza.Richiesta", download.RoleManaged, func(t *download.Torrent) { t.Invalid = true }),
	}
}

func orphanListEnv(t *testing.T, items []view.DownloadItem) (*env, *fakeDownloads, *suggestingAdopter) {
	t.Helper()
	f := &fakeDownloads{items: items}
	var ad *suggestingAdopter
	e := newEnvWith(t, func(o *Options) {
		ad = &suggestingAdopter{fakeAdopter: o.Adopter.(*fakeAdopter), titles: map[string]requests.Suggestion{
			hash40("b"): {Match: &requests.Candidate{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}, Target: &requests.AdoptTarget{Season: 1}},
		}}
		o.Config.Downloader = "embedded"
		o.Downloads, o.Adopter = f, ad
	})
	return e, f, ad
}

// the block of the list that belongs to a torrent
func orphanBlock(t *testing.T, page, name string) string {
	t.Helper()
	for _, li := range strings.Split(page, `<li class="orphan">`)[1:] {
		if strings.Contains(li, name) {
			return li[:strings.Index(li, "</li>")]
		}
	}
	t.Fatalf("%q is not in the list:\n%s", name, page)
	return ""
}

func TestOrphanListHasManualAndManagedAndNotRetiringOrLinked(t *testing.T) {
	e, _, ad := orphanListEnv(t, orphanItems())
	w := e.get("/orfani")
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	mustContain(t, w, "Manuale.Film.2000.1080p", "Gestito.Senza.Richiesta.S01.ITA", "Manuale.In.Controllo", "Manuale.Invalido", "Manuale.In.Conflitto")
	mustNotContain(t, w, "Vecchio.In.Semina", "Gia.Di.Una.Richiesta", "Rendi manuale", "/manuale")

	// A manual one: the way to a title, and «Rimuovi» through the plan of
	// the Download section (the role of the plan); no suggestion.
	man := orphanBlock(t, page, "Manuale.Film.2000.1080p")
	mustContainStr(t, man, `href="orfani/`+hash40("a")+`/collega"`, "Collega a un titolo", `href="download/elimina?h=`+hash40("a")+`"`)
	mustNotContainStr(t, man, "Suggerimento")
	// A managed one without request: the suggestion, the way to a title and
	// its own plan of removal.
	mg := orphanBlock(t, page, "Gestito.Senza.Richiesta.S01.ITA")
	mustContainStr(t, mg, "Suggerimento: <strong>Chernobyl (2019)</strong>", `href="orfani/`+hash40("b")+`/collega"`, `href="orfani/`+hash40("b")+`/rimuovi"`)
	// TMDB is asked for the managed one that can be linked, and for no other.
	if got := ad.askedFor(); !slices.Equal(got, []string{hash40("b")}) {
		t.Errorf("suggestions asked for %v, want only the managed one", got)
	}
}

func TestOrphanListInvalidAndConflictOnlyRemoveCheckingIsLinkable(t *testing.T) {
	e, _, _ := orphanListEnv(t, orphanItems())
	page := body(e.get("/orfani"))
	for _, c := range []struct{ name, hash, note string }{
		{"Manuale.Invalido", hash40("d"), "fuori dalla cartella dei download"},
		{"Manuale.In.Conflitto", hash40("e"), "su quelli di un altro torrent"},
		{"Gestito.Invalido.Senza.Richiesta", hash40("3"), "fuori dalla cartella dei download"},
	} {
		b := orphanBlock(t, page, c.name)
		mustContainStr(t, b, c.note, "Rimuovi")
		mustNotContainStr(t, b, "/collega", "Collega a un titolo", "Suggerimento")
	}
	b := orphanBlock(t, page, "Manuale.In.Controllo")
	mustContainStr(t, b, "in controllo", `href="orfani/`+hash40("1")+`/collega"`)
	// The page of the link refuses what is blocked, what is going away and
	// what a request has.
	mustStatus(t, e.get("/orfani/"+hash40("d")+"/collega"), http.StatusConflict)
	mustStatus(t, e.get("/orfani/"+hash40("e")+"/collega"), http.StatusConflict)
	mustStatus(t, e.get("/orfani/"+hash40("c")+"/collega"), http.StatusConflict)
	mustStatus(t, e.get("/orfani/"+hash40("2")+"/collega"), http.StatusConflict)
	mustStatus(t, e.get("/orfani/"+hash40("9")+"/collega"), http.StatusNotFound)
	mustStatus(t, e.get("/orfani/"+hash40("1")+"/collega"), http.StatusOK)
}

func TestOrphanPageWithQBittorrentIsAsItWas(t *testing.T) {
	e := newEnv(t) // no Downloads
	e.orphan("Il.Nome.Della.Rosa.1986.1080p", hash40("a"), requests.Suggestion{})
	w := e.get("/orfani")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il.Nome.Della.Rosa.1986.1080p", "Nessun suggerimento")
	mustNotContain(t, w, "Collega a un titolo", "/collega", "Rendi manuale", "download/elimina", "del motore")
	mustContain(t, w, "Torrent presenti nella categoria di")
	mustStatus(t, e.get("/orfani/"+hash40("a")+"/collega"), http.StatusNotFound)
}

func TestOrphanListSaysWhenTheEngineDoesNotAnswerOrIsEmpty(t *testing.T) {
	e, f, _ := orphanListEnv(t, nil)
	mustContain(t, e.get("/orfani"), "Nessun torrent orfano: tutti quelli del motore appartengono a una richiesta.")
	f.mu.Lock()
	f.err = errors.New("dial tcp 10.1.2.3:9: refused")
	f.mu.Unlock()
	e.now = e.now.Add(time.Hour)
	w := e.get("/orfani")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Non riesco a leggere i torrent")
	mustNotContain(t, w, "10.1.2.3")
}

// «Rimuovi» of a manual torrent: the plan of the Download section and its
// confirmation, as the browser sends them; the torrent goes with the role of
// the plan, and the files of another torrent stay.
type roleDownloads struct {
	*fakeDownloads
	mu    sync.Mutex
	roles map[string]download.Role
}

func (r *roleDownloads) RemoveAs(ctx context.Context, h string, role download.Role, files, incomplete bool) error {
	r.mu.Lock()
	r.roles[h] = role
	r.mu.Unlock()
	return r.fakeDownloads.RemoveAs(ctx, h, role, files, incomplete)
}

func roleEnv(t *testing.T, items []view.DownloadItem) (*env, *roleDownloads) {
	t.Helper()
	rd := &roleDownloads{fakeDownloads: &fakeDownloads{items: items}, roles: map[string]download.Role{}}
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = "embedded"
		o.Downloads = rd
	})
	return e, rd
}

var orphanRemoveLink = regexp.MustCompile(`href="(download/elimina\?h=[0-9a-f]{40})"`)

func TestRemovingAManualOrphanGoesThroughRemoveAsWithTheRoleOfThePlan(t *testing.T) {
	e, rd := roleEnv(t, []view.DownloadItem{manual('a', "Film.Manuale", "/dl/Film.Manuale", 1.5)})
	m := orphanRemoveLink.FindStringSubmatch(orphanBlock(t, body(e.get("/orfani")), "Film.Manuale"))
	if m == nil {
		t.Fatal("no «Rimuovi» of the manual torrent")
	}
	page := e.get("/" + m[1])
	mustStatus(t, page, http.StatusOK)
	mustContain(t, page, "Torrent aggiunti a mano", "Film.Manuale")
	w := confirmShown(t, e, body(page))
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "tolto con i file")
	if rd.roles[hashOf('a')] != download.RoleManual {
		t.Errorf("RemoveAs role = %q, want the role of the plan (manual)", rd.roles[hashOf('a')])
	}
	if got := rd.ran(); !slices.Equal(got, []string{"rimuovi " + hashOf('a') + " file"}) {
		t.Errorf("ran %v", got)
	}
	// The list is read again: it is not shown a second time from the cache.
	rd.fakeDownloads.mu.Lock()
	rd.items = nil
	rd.fakeDownloads.mu.Unlock()
	mustContain(t, e.get("/orfani"), "Nessun torrent orfano")
}

func TestRemovingAManualOrphanLinkedMeanwhileIsRefusedByTheRole(t *testing.T) {
	e, rd := roleEnv(t, []view.DownloadItem{manual('a', "Film.Manuale", "/dl/Film.Manuale", 1.5)})
	rd.removeErr = map[string]error{hashOf('a'): download.ErrRoleChanged}
	m := orphanRemoveLink.FindStringSubmatch(body(e.get("/orfani")))
	w := confirmShown(t, e, body(e.get("/"+m[1])))
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "nel frattempo è stato collegato a una richiesta")
	if rd.roles[hashOf('a')] != download.RoleManual {
		t.Errorf("RemoveAs role = %q, want manual", rd.roles[hashOf('a')])
	}
}

func TestRemovingAManualOrphanNeverDeletesFilesAnotherTorrentShares(t *testing.T) {
	e, rd := roleEnv(t, []view.DownloadItem{
		manual('a', "Film.Manuale", "/dl/Film.Manuale", 1.5),
		manual('b', "Film.Manuale.Copia", "/dl/Film.Manuale", 1.5),
	})
	m := orphanRemoveLink.FindStringSubmatch(orphanBlock(t, body(e.get("/orfani")), "Film.Manuale.Copia"))
	page := body(e.get("/" + m[1]))
	mustContainStr(t, page, "i file restano")
	w := confirmShown(t, e, page)
	mustStatus(t, w, http.StatusOK)
	if got := rd.ran(); !slices.Equal(got, []string{"rimuovi " + hashOf('b')}) {
		t.Errorf("ran %v, want the torrent removed with no files", got)
	}
}

func mustContainStr(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("lacks %q:\n%s", p, s)
		}
	}
}

func mustNotContainStr(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(s, p) {
			t.Errorf("has %q:\n%s", p, s)
		}
	}
}

// The dot of the gear counts the torrents of the requests left without
// request, not the ones added by hand.
func TestOrphanDotIgnoresTorrentsAddedByHand(t *testing.T) {
	cfg := engineConfig(t)
	eng, st := openEngine(t, cfg)
	ctx := context.Background()
	hash := seedFile(t, eng, cfg.DownloadDir, "film.mkv", 1<<20)
	log := slog.New(slog.DiscardHandler)
	svc, _, err := app.NewBareServiceWith(cfg, st, nil, eng, log)
	if err != nil {
		t.Fatal(err)
	}
	dls, _ := app.NewDownloads(eng, st, log)
	e := newEnvWith(t, func(o *Options) {
		o.Config.Downloader = config.DownloaderEmbedded
		o.Store, o.Adopter, o.Downloads = st, svc, dls
	})
	// A torrent added by hand: in the list, not in the dot.
	list := e.get("/orfani")
	mustContain(t, list, "film.mkv", "Collega a un titolo", "download/elimina?h="+hash)
	mustStatus(t, e.get("/orfani/punto"), http.StatusNoContent)
	// Made one of the requests, with no request: in the list and in the dot.
	if err := eng.Adopt(ctx, hash); err != nil {
		t.Fatal(err)
	}
	e.forgetOrphansForTest()
	e.now = e.now.Add(orphanCountTTL + time.Second)
	mustContain(t, e.get("/orfani/punto"), `class="navdot"`)
	mustContain(t, e.get("/orfani"), "film.mkv", `href="orfani/`+hash+`/rimuovi"`)
}

func (e *env) forgetOrphansForTest() {
	e.srv.forgetOrphans()
	e.srv.dlSnap.forget()
}

// From a torrent of the page of the orphans to a title: the search, the form
// of the title, the plan and the confirmation, each page as the server writes
// it and each form as the browser sends it. A title with no request gets it
// only with the confirmation, and a season goes to the request the same way.
var (
	orphanCollegaHref = regexp.MustCompile(`href="(orfani/[0-9a-f]{40}/collega)"`)
	hashFieldValue    = regexp.MustCompile(`name="hash" value="([0-9a-f]{40})"`)
)

func linkEnv(t *testing.T, name, hash string) (*env, *fakeDownloads, *cancelClient) {
	t.Helper()
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	client.put(hash, name, download.StateActive, .2)
	f := &fakeDownloads{items: []view.DownloadItem{{T: download.Torrent{Hash: hash, Name: name, Size: 1e9, Progress: .2, State: download.StateActive, Role: download.RoleManual}}}}
	e := newEnvWith(t, func(o *Options) {
		o.Adopter = &requests.Service{Store: o.Store, TMDB: o.TMDB, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.DiscardHandler)}
		o.Canceller = nil
		o.Config.Downloader = config.DownloaderEmbedded
		o.Downloads = f
	})
	return e, f, client
}

// toTheFormOfTheTitle walks from the list to the form of the torrent of the
// title whose address has titlePath, and returns the page of the form and the
// hash it carries.
func toTheFormOfTheTitle(t *testing.T, e *env, hash, titlePath string) (string, string) {
	t.Helper()
	m := orphanCollegaHref.FindStringSubmatch(body(e.get("/orfani")))
	if m == nil || !strings.Contains(m[1], hash) {
		t.Fatalf("no «Collega a un titolo» for %s", hash)
	}
	search := e.get("/" + m[1])
	mustStatus(t, search, http.StatusOK)
	mustContain(t, search, `name="q"`)
	var link string
	for _, l := range regexp.MustCompile(`href="(titolo/[a-z]+/\d+/torrent\?[^"]*)"`).FindAllStringSubmatch(body(search), -1) {
		if strings.HasPrefix(l[1], titlePath+"/torrent?") {
			link = l[1]
		}
	}
	if link == "" {
		t.Fatalf("no result for %s in:\n%s", titlePath, body(search))
	}
	form := e.get("/" + link)
	mustStatus(t, form, http.StatusOK)
	h := hashFieldValue.FindStringSubmatch(body(form))
	if h == nil {
		t.Fatalf("the form does not carry the hash:\n%s", body(form))
	}
	return body(form), h[1]
}

func TestLinkingAnOrphanToATitleWithNoRequestMakesTheRequestOnlyAtConfirmation(t *testing.T) {
	hash := hash40("a")
	e, f, _ := linkEnv(t, "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", hash)
	mustContain(t, e.get("/orfani"), "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP") // cached now
	page, carried := toTheFormOfTheTitle(t, e, hash, "titolo/movie/192")
	if carried != hash {
		t.Fatalf("the form carries %s", carried)
	}
	if requestCount(t, e.st) != 0 {
		t.Fatal("the search or the form made a request")
	}
	w := e.post(torrentFormOf(t, page), url.Values{"hash": {carried}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Verrà creata la richiesta per", "Il nome della rosa (1986)")
	if requestCount(t, e.st) != 0 {
		t.Fatal("the plan made a request")
	}
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	mustStatus(t, e.get("/orfani"), http.StatusOK)
	if requestCount(t, e.st) != 0 {
		t.Fatal("leaving the plan made a request")
	}
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	r, err := e.st.RequestByTMDB(context.Background(), "movie", 192)
	if err != nil {
		t.Fatalf("the confirmation made no request: %v", err)
	}
	if gs, _ := e.st.Grabs(context.Background(), r.ID); len(gs) != 1 || gs[0].InfoHash != hash {
		t.Errorf("grabs = %+v", gs)
	}
	// What the list showed is not shown again: the torrent is the request's.
	f.mu.Lock()
	f.items[0].RequestID, f.items[0].T.Role = r.ID, download.RoleManaged
	f.mu.Unlock()
	mustContain(t, e.get("/orfani"), "Nessun torrent orfano")
}

// A show that has a request: the form of the title, read after the request
// exists, posts to the title and offers every season of the show; a season
// the request does not have is added only by the confirmation.
func TestLinkingAnOrphanToAShowWithARequestAddsTheSeasonOnlyAtConfirmation(t *testing.T) {
	hash := hash40("b")
	e, _, _ := linkEnv(t, "Chernobyl.S02.ITA.1080p-GRP", hash)
	r := e.addShow() // season 1 only
	page, carried := toTheFormOfTheTitle(t, e, hash, "titolo/tv/87108")
	action := torrentFormOf(t, page)
	if action != "/titolo/tv/87108/torrent" {
		t.Fatalf("the form posts to %q", action)
	}
	mustContainStr(t, page, `<option value="1"`, `<option value="2"`)
	w := e.post(action, url.Values{"hash": {carried}, "tipo": {"stagione"}, "stagione": {"2"}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Verrà aggiunta la stagione 2 a", "Chernobyl (2019)")
	if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1}) {
		t.Fatalf("seasons = %v after the plan, want [1]", got)
	}
	confirm, form := formWithAction(t, body(w), "/collega/conferma")
	mustStatus(t, e.post(confirm, form), http.StatusOK)
	if got := seasonsOfRequest(t, e, r.ID); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("seasons = %v after the confirmation, want [1 2]", got)
	}
	if gs, _ := e.st.Grabs(context.Background(), r.ID); len(gs) != 1 || gs[0].Season != 2 || gs[0].InfoHash != hash {
		t.Errorf("grabs = %+v", gs)
	}
}

// The form of a request keeps its own address and its own seasons.
func TestTheFormOfARequestStaysTheFormOfTheRequest(t *testing.T) {
	e, _, _ := linkEnv(t, "Chernobyl.S02.ITA.1080p-GRP", hash40("b"))
	r := e.addShow()
	page := body(e.get(fmt.Sprintf("/richieste/%d/torrent", r.ID)))
	if action := torrentFormOf(t, page); action != fmt.Sprintf("/richieste/%d/torrent", r.ID) {
		t.Errorf("posts to %q", action)
	}
	mustNotContainStr(t, page, `<option value="2"`)
}

func TestOrphanLinkPageStartsFromTheNameAndTakesAnotherSearch(t *testing.T) {
	hash := hash40("a")
	e, _, _ := linkEnv(t, "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", hash)
	w := e.get("/orfani/" + hash + "/collega")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `value="Il Nome Della Rosa 1986"`, `<span class="name" title="Il nome della rosa">Il nome della rosa</span><span class="sub">Film · 1986</span>`, `href="titolo/movie/192/torrent?hash=`+hash+`"`)
	e.tmdb.pages = func(tmdb.Kind, string, tmdb.SearchOptions) tmdb.SearchPage {
		return tmdb.SearchPage{Page: 1, TotalPages: 1}
	}
	mustContain(t, e.get("/orfani/"+hash+"/collega?q=zzz"), "Nessun risultato", `action="orfani/`+hash+`/collega"`)
}

// The form of a title that has a request does not fail when TMDB does not
// answer: it offers the seasons of the request.
func TestTheFormOfATitleWithARequestOffersItsSeasonsWhenTMDBFails(t *testing.T) {
	e, _, _ := linkEnv(t, "Chernobyl.S02.ITA.1080p-GRP", hash40("b"))
	r := e.addShow()
	e.tmdb.detailErr = errors.New("tmdb down")
	w := e.get(fmt.Sprintf("/titolo/tv/%d/torrent", r.TMDBID))
	mustStatus(t, w, http.StatusOK)
	page := body(w)
	if action := torrentFormOf(t, page); action != fmt.Sprintf("/titolo/tv/%d/torrent", r.TMDBID) {
		t.Errorf("posts to %q", action)
	}
	mustContain(t, w, `<option value="1"`)
	mustNotContainStr(t, page, `<option value="2"`)
}

// The list of the orphans is read without the mutex of its cache: the engine
// and TMDB (the suggestions) are waited for with nothing held.
type lockProbeAdopter struct {
	*suggestingAdopter
	srv    *Server
	locked bool
}

func (a *lockProbeAdopter) Suggest(ctx context.Context, ts requests.TitleSearcher, tors []download.Torrent) ([]requests.Orphan, error) {
	if a.srv.orph.mu.TryLock() {
		a.srv.orph.mu.Unlock()
	} else {
		a.locked = true
	}
	return a.suggestingAdopter.Suggest(ctx, ts, tors)
}

func TestOrphanListIsReadWithoutTheMutexOfTheCache(t *testing.T) {
	f := &fakeDownloads{items: orphanItems()}
	var probe *lockProbeAdopter
	e := newEnvWith(t, func(o *Options) {
		ad := &suggestingAdopter{fakeAdopter: o.Adopter.(*fakeAdopter), titles: map[string]requests.Suggestion{}}
		probe = &lockProbeAdopter{suggestingAdopter: ad}
		o.Config.Downloader = "embedded"
		o.Downloads, o.Adopter = f, probe
	})
	probe.srv = e.srv
	mustStatus(t, e.get("/orfani"), http.StatusOK)
	if len(probe.askedFor()) == 0 {
		t.Fatal("Suggest was not called")
	}
	if probe.locked {
		t.Error("the mutex of the cache was held while TMDB was asked")
	}
}

// An action that lands while the list is being read forgets the list: the
// read that was under way is not kept, the next page reads again.
type forgetMidReadAdopter struct {
	*suggestingAdopter
	srv   *Server
	calls int
}

func (a *forgetMidReadAdopter) Suggest(ctx context.Context, ts requests.TitleSearcher, tors []download.Torrent) ([]requests.Orphan, error) {
	a.calls++
	if a.calls == 1 {
		a.srv.forgetOrphans()
	}
	return a.suggestingAdopter.Suggest(ctx, ts, tors)
}

func TestOrphanListReadBeforeAnActionIsNotKept(t *testing.T) {
	f := &fakeDownloads{items: orphanItems()}
	var fm *forgetMidReadAdopter
	e := newEnvWith(t, func(o *Options) {
		ad := &suggestingAdopter{fakeAdopter: o.Adopter.(*fakeAdopter), titles: map[string]requests.Suggestion{}}
		fm = &forgetMidReadAdopter{suggestingAdopter: ad}
		o.Config.Downloader = "embedded"
		o.Downloads, o.Adopter = f, fm
	})
	fm.srv = e.srv
	mustStatus(t, e.get("/orfani"), http.StatusOK)
	mustStatus(t, e.get("/orfani"), http.StatusOK)
	if fm.calls != 2 {
		t.Errorf("Suggest called %d times, want 2: the list read before the action was kept", fm.calls)
	}
	mustStatus(t, e.get("/orfani"), http.StatusOK)
	if fm.calls != 2 {
		t.Errorf("Suggest called %d times after the third page, want 2: the list read after the action is cached", fm.calls)
	}
}

// Each result is a card with a poster (a neutral box when there is none), the
// title, the year and the kind, and a «Scegli» button: the button as the
// browser gets it leads to the form of the torrent of the title.
func TestOrphanLinkResultsAreCardsWithAChooseButton(t *testing.T) {
	hash := hash40("a")
	e, _, _ := linkEnv(t, "Il.Nome.Della.Rosa.1986.1080p.ITA-GRP", hash)
	e.tmdb.pages = func(k tmdb.Kind, _ string, _ tmdb.SearchOptions) tmdb.SearchPage {
		if k == tmdb.KindShow {
			return tmdb.SearchPage{Page: 1, TotalPages: 1, Results: []tmdb.SearchResult{
				{ID: 87108, Kind: tmdb.KindShow, Title: "Chernobyl", Year: 2019, VoteCount: 50},
			}}
		}
		return tmdb.SearchPage{Page: 1, TotalPages: 1, Results: []tmdb.SearchResult{
			{ID: 192, Kind: tmdb.KindMovie, Title: "Il nome della rosa", Year: 1986, PosterPath: "/rosa.jpg"},
		}}
	}
	page := body(e.get("/orfani/" + hash + "/collega?q=rosa"))
	li := regexp.MustCompile(`(?s)<li class="pick">.*?</li>`).FindAllString(page, -1)
	if len(li) != 2 {
		t.Fatalf("%d cards in:\n%s", len(li), page)
	}
	var withP, without string
	for _, c := range li {
		if strings.Contains(c, "/torrent?") && strings.Contains(c, "titolo/movie/192") {
			withP = c
		} else {
			without = c
		}
	}
	mustContainStr(t, withP, `<img src=`, `<span class="sub">Film · 1986</span>`)
	mustNotContainStr(t, withP, "noposter")
	mustContainStr(t, without, `<span class="noposter" aria-hidden="true">Chernobyl</span>`, `<span class="sub">Serie`)
	mustNotContainStr(t, without, "<img")
	btn := regexp.MustCompile(`<a class="btn primary" href="([^"]+)"[^>]*>Scegli</a>`).FindStringSubmatch(withP)
	if btn == nil {
		t.Fatalf("no «Scegli» button in %s", withP)
	}
	form := e.get("/" + html.UnescapeString(btn[1]))
	mustStatus(t, form, http.StatusOK)
	if h := hashFieldValue.FindStringSubmatch(body(form)); h == nil || h[1] != hash {
		t.Errorf("the form does not carry the hash:\n%s", body(form))
	}
}
