package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// Canceller cancels the choice of a release that replaces another one (D55):
// *requests.Service.
type Canceller interface {
	PlanCancel(ctx context.Context, requestID, grabID int64) (requests.CancelPlan, error)
	CancelReplacement(ctx context.Context, requestID, grabID int64, confirmed requests.CancelPlan) (requests.CancelResult, error)
}

// canceller is the service that cancels a replacement: Options.Canceller, or
// the Adopter when it is one too; nil when there is none.
func (s *Server) canceller() Canceller {
	if s.opt.Canceller != nil {
		return s.opt.Canceller
	}
	if c, ok := s.opt.Adopter.(Canceller); ok {
		return c
	}
	return nil
}

// cancelProbeLimit is how long the list of the releases waits for the plans
// that say which choices can be cancelled (they read the downloader): past
// it, the rows are shown without «Annulla scelta». A variable only for the
// tests.
var cancelProbeLimit = 5 * time.Second

// openReplacement reports whether a grab in state st may still be the new
// one of a replacement under way: not closed (imported, partial) and not
// given up (replaced).
func openReplacement(st store.GrabState) bool {
	switch st {
	case store.GrabDownloading, store.GrabCompleted, store.GrabMissing, store.GrabImportFailed, store.GrabStalled, store.GrabHeld, store.GrabReserved:
		return true
	}
	return false
}

// cancelChoices are the choices of the item cur that can be cancelled now
// (requests.PlanCancel says so for the grab, the same way as the plan the
// button leads to) and the old grabs that wait for a replacement under way:
// replaced with their mark of removal on, named by the library replacement
// saved for a new grab not closed, or coming back in one of those plans. Only
// the grabs of the item that are not replaced are tried. An error of a plan,
// whatever it is, only means no button: the row stays as it was.
func (s *Server) cancelChoices(ctx context.Context, reqID int64, grabs []store.Grab, cur itemKey) (active []store.Grab, waiting map[int64]bool) {
	waiting = map[int64]bool{}
	replaced := map[int64]bool{}
	for _, g := range grabs {
		if g.State != store.GrabReplaced {
			continue
		}
		replaced[g.ID] = true
		if g.RemovePending {
			waiting[g.ID] = true
		}
	}
	for _, n := range grabs {
		if !openReplacement(n.State) {
			continue
		}
		rows, err := s.opt.Store.Replacements(ctx, n.ID)
		if err != nil {
			s.log.Warn("replacements of a grab not read for the list of the releases", "request", reqID, "grab", n.ID, "err", err)
			continue
		}
		for old := range rows {
			if replaced[old] {
				waiting[old] = true
			}
		}
	}
	c := s.canceller()
	if c == nil {
		return nil, waiting
	}
	ctx, cancel := context.WithTimeout(ctx, cancelProbeLimit)
	defer cancel()
	for _, g := range grabs {
		if g.Season != cur.s || g.Episode != cur.e || g.State == store.GrabReplaced || g.State == "" {
			continue
		}
		plan, err := c.PlanCancel(ctx, reqID, g.ID)
		if err != nil {
			if !requests.IsUserError(err) && !errors.Is(err, requests.ErrTorrentChecking) {
				s.log.Warn("cancel plan not made for the list of the releases", "request", reqID, "grab", g.ID, "err", err)
			}
			continue
		}
		active = append(active, g)
		for _, o := range plan.Olds {
			if o.How != requests.CancelOldBack {
				waiting[o.Grab.ID] = true
			}
		}
	}
	return active, waiting
}

// oldsLinker says which old grabs a choice replaced and is still linked to
// (requests.Service.LinkedOlds): it reads only the database.
type oldsLinker interface {
	LinkedOlds(ctx context.Context, requestID, grabID int64) ([]store.Grab, error)
}

// oldsLinker is the service that says it: the Canceller, or the Adopter,
// when one is; nil when there is none (no row of an old grab is built).
func (s *Server) oldsLinker() oldsLinker {
	if l, ok := s.opt.Canceller.(oldsLinker); ok {
		return l
	}
	if l, ok := s.opt.Adopter.(oldsLinker); ok {
		return l
	}
	return nil
}

// handGrab reports whether g is a torrent added by hand (adopted), not a
// release of a search: its release ID is "adopted:" and its hash.
func handGrab(g store.Grab) bool {
	return g.Method == requests.MethodAdopted || strings.HasPrefix(g.ReleaseID, "adopted:")
}

// liveGrab reports whether g holds its item now: recorded and not replaced.
func liveGrab(g store.Grab) bool { return g.State != store.GrabReplaced && g.State != "" }

// packUseNote is the note of the pack of several seasons of the torrent ids
// that the request uses now, from its grabs (search.UsedNote, message 595), ""
// for any other release and for a pack no season uses. of is the seasons that
// use it. A torrent that several seasons have is such a pack whatever its
// name says.
func packUseNote(title string, ids []string, grabs []store.Grab) (note string, of []int) {
	for _, g := range grabs {
		if g.Season > 0 && g.Episode == 0 && liveGrab(g) && !slices.Contains(of, g.Season) &&
			slices.ContainsFunc(g.IDs(), func(id string) bool { return id != "" && slices.Contains(ids, id) }) {
			of = append(of, g.Season)
		}
	}
	info := release.Parse(title)
	if len(of) == 0 || len(of) == 1 && !info.MultiSeason() {
		return "", of
	}
	slices.Sort(of)
	var seasons []int
	if info.MultiSeason() {
		seasons = slices.Sorted(slices.Values(info.Seasons))
	}
	return search.UsedNote(seasons, of), of
}

// linkedOlds are the old grabs the grab g replaced and is still linked to
// (LinkedOlds); none without a service that says it, or when it cannot.
func (s *Server) linkedOlds(ctx context.Context, reqID int64, g store.Grab) []store.Grab {
	l := s.oldsLinker()
	if l == nil || !liveGrab(g) {
		return nil
	}
	olds, err := l.LinkedOlds(ctx, reqID, g.ID)
	if err != nil {
		s.log.Warn("old grabs of a choice not read for the list of the releases", "request", reqID, "grab", g.ID, "err", err)
		return nil
	}
	return olds
}

// topGrabs are the grabs of a request shown at the top of the list of the
// releases of their item, built from the grab and not from the saved search
// (D55): every download that holds its item (message 595), which has a row
// there when no search has its release, and always when it was added by hand
// or is still linked to the old grabs it replaced.
func topGrabs(grabs []store.Grab) []store.Grab {
	return slices.DeleteFunc(slices.Clone(grabs), func(g store.Grab) bool { return !liveGrab(g) })
}

// releaseOfGrab reports whether the release f of a saved search is the one
// of the grab g: by its release ID, or by a hash of its torrent (the ID of a
// release may be its hash, and a release sent again may have a "guid:" ID),
// as the alternatives of the monitor are told from the grabs.
func releaseOfGrab(f store.FoundRelease, g store.Grab) bool {
	if f.ReleaseID == g.ReleaseID {
		return true
	}
	ids := g.IDs()
	return slices.Contains(ids, strings.ToLower(f.ReleaseID)) || f.InfoHash != "" && slices.Contains(ids, strings.ToLower(f.InfoHash))
}

// grabOfFound is the grab of the torrent of f (releaseOfGrab): the one
// with its release ID first, else the first with its info hash.
func grabOfFound(f store.FoundRelease, grabs []store.Grab) (store.Grab, bool) {
	if i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ReleaseID == f.ReleaseID }); i >= 0 {
		return grabs[i], true
	}
	if i := slices.IndexFunc(grabs, func(g store.Grab) bool { return releaseOfGrab(f, g) }); i >= 0 {
		return grabs[i], true
	}
	return store.Grab{}, false
}

// grabsFor are the grabs that make a release of the list of the item cur «già
// inviata»: those of the request, without the packs of several seasons that
// another season has and this one can take (message 593, 0). They are the ones
// its list begins with (requests.FoundWithOwn), with «Usa questa»: nothing is
// sent again. An earlier grab of such a torrent does not count either.
func grabsFor(grabs []store.Grab, cur itemKey) []store.Grab {
	if cur.s <= 0 || cur.e != 0 {
		return grabs
	}
	pack := func(g store.Grab) bool {
		return g.Season > 0 && g.Season != cur.s && g.Episode == 0 && release.Parse(g.Title).MultiSeason()
	}
	var ids []string
	for _, g := range grabs {
		switch g.State {
		case store.GrabDownloading, store.GrabCompleted, store.GrabImported, store.GrabImportFailed:
			if pack(g) {
				ids = append(ids, g.IDs()...)
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(grabs), func(g store.Grab) bool {
		return pack(g) && slices.ContainsFunc(g.IDs(), func(id string) bool { return slices.Contains(ids, id) })
	})
}

// itemListPath is the list of the releases of an item, without the root.
func itemListPath(id int64, season, episode int) string {
	q := url.Values{"stagione": {strconv.Itoa(season)}, "episodio": {strconv.Itoa(episode)}}
	return fmt.Sprintf("richieste/%d/release?%s", id, q.Encode())
}

// cancelPage is the page of the cancel of a choice: its plan to confirm, and
// what was done.
type cancelPage struct {
	base
	ID     int64
	Name   string
	Stage  string // "piano" or "fatto"
	Plan   view.PlanText
	Token  string
	Notice string // the plan changed before the confirmation
	Lines  []string
	List   string // the list of the releases of the item
	Back   string // the page of the title
	Return string // where «Indietro» of the plan leads (returnTo)
}

// failCancel answers an error of the plan or of the cancel: a refusal that
// depends on the state of the downloads is a conflict, said with its words;
// any other error of the person a bad request; the rest the generic message.
func (s *Server) failCancel(w http.ResponseWriter, r *http.Request, err error) {
	for _, target := range []error{requests.ErrCancelChanged, requests.ErrCancelNothing, requests.ErrCancelSwap, requests.ErrCancelPartial,
		requests.ErrCancelImported, requests.ErrCancelOldGone, requests.ErrCancelRetiring, requests.ErrCancelSending, requests.ErrCancelBusy,
		requests.ErrTorrentChecking} {
		if errors.Is(err, target) {
			s.failWith(w, r, http.StatusConflict, view.CancelErrorText(err))
			return
		}
	}
	if requests.IsUserError(err) {
		s.failWith(w, r, http.StatusBadRequest, view.CancelErrorText(err))
		return
	}
	s.fail(w, r, err)
}

// cancelService is the service that cancels; nil after answering.
func (s *Server) cancelService(w http.ResponseWriter, r *http.Request) Canceller {
	c := s.canceller()
	if c == nil {
		s.failWith(w, r, http.StatusServiceUnavailable, "Il client dei download non è configurato: non posso annullare una scelta.")
	}
	return c
}

// cancelChoice is «Annulla scelta» on the row of a release of the list: it
// shows the plan of the cancel, kept on the server for its confirmation.
// Nothing is changed by it. Sent by htmx as «Usa questa», the plan takes the
// place of the body and goes in the history under the address of the list.
func (s *Server) cancelChoice(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	c := s.cancelService(w, r)
	if c == nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	grabID, err := strconv.ParseInt(r.PostForm.Get("grab"), 10, 64)
	if err != nil || grabID <= 0 {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	plan, err := c.PlanCancel(ctx, id, grabID)
	if err != nil {
		s.failCancel(w, r, err)
		return
	}
	s.showCancelPlan(w, r, plan, "", http.StatusOK)
}

// showCancelPlan keeps the plan and shows it, with notice when it is shown
// again because it changed.
func (s *Server) showCancelPlan(w http.ResponseWriter, r *http.Request, plan requests.CancelPlan, notice string, status int) {
	req := plan.Request
	token, err := s.cancels.keep(pending{reqID: req.ID, cancel: &plan})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list := itemListPath(req.ID, plan.Chosen.Season, plan.Chosen.Episode)
	if isHTMX(r) {
		w.Header().Set("HX-Push-Url", list)
	}
	s.render(w, status, "cancel", "", cancelPage{base: base{Title: "Annulla la scelta", Root: root(r), Nav: "richieste"}, ID: req.ID,
		Name: view.NameYear(req), Stage: "piano", Plan: view.CancelPlanText(plan), Token: token, Notice: notice, List: list, Back: backOf(req),
		Return: returnTo(r, list)})
}

// cancelConfirm carries out the plan of a cancel that was shown, once. The
// service makes it again and does nothing if it differs: then the new plan
// is shown, to read and confirm anew.
func (s *Server) cancelConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	c := s.cancelService(w, r)
	if c == nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p, ok := s.cancels.take(r.PostForm.Get("piano"))
	if !ok || p.cancel == nil || p.reqID != id {
		s.failWith(w, r, http.StatusGone, "Il piano è scaduto o è già stato usato: ricomincia dall'elenco delle release.")
		return
	}
	plan := *p.cancel
	// A closed tab must not stop it halfway: the torrent may be gone already.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	res, err := c.CancelReplacement(ctx, id, plan.Chosen.ID, plan)
	if errors.Is(err, requests.ErrCancelChanged) {
		again, perr := c.PlanCancel(ctx, id, plan.Chosen.ID)
		if perr != nil {
			s.failCancel(w, r, perr)
			return
		}
		s.showCancelPlan(w, r, again, "Nel frattempo qualcosa è cambiato: niente è stato fatto, ecco il piano aggiornato. Controllalo e conferma di nuovo.", http.StatusConflict)
		return
	}
	if err != nil {
		s.log.Warn("cancel of a replacement failed", "request", id, "grab", plan.Chosen.ID, "err", err)
		s.failCancel(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "cancel", "", cancelPage{base: base{Title: "Scelta annullata", Root: root(r), Nav: "richieste"}, ID: id,
		Name: view.NameYear(plan.Request), Stage: "fatto", Lines: view.CancelOutcomeText(res),
		List: itemListPath(id, plan.Chosen.Season, plan.Chosen.Episode), Back: backOf(plan.Request)})
}

// grabRow is the row of the list built from a grab (D55): a torrent added by
// hand, or a release no longer in the saved search. What the search said of
// it (seeders, score, status) is not known; its title, quality and size are
// the grab's.
func grabRow(g store.Grab) releaseRow {
	row := releaseRow{Title: g.Title, Quality: g.Quality, Status: "grab", FromGrab: true, Hand: handGrab(g), Indexers: view.IndexerList(g.Indexer), Label: "non più in elenco"}
	if g.Size > 0 {
		row.Size, row.bytes = requests.SizeText(g.Size), g.Size
	}
	if row.Hand {
		// The exception of the list in amber, words and frame, never a fill
		// (message 488): the fill is for the warnings.
		row.Indexers, row.Label, row.Tone = "", "a mano", "hand"
	}
	return row
}

// scoreByName gives the row of a torrent added by hand with no copy in the
// search the points, the quality (when the grab has none) and the codec
// its name has with the rules of the search: the profile, the original
// language and the Italian titles of the request (requests.AnnotateOriginal,
// through the service; message 488). Only what the page shows: nothing is
// chosen, discarded or saved with it. The limit is not said: it needs what
// only a search reads (the genres of TMDB for the animation, the episodes
// of a pack). Without the service (no indexer) the row stays with «—».
func (s *Server) scoreByName(row *releaseRow, g store.Grab, req store.Request) {
	if s.opt.TorrentBrowser == nil {
		return
	}
	b := s.opt.TorrentBrowser.Annotate(indexer.Release{Title: g.Title, Size: g.Size}, req.OriginalLanguage, requests.ItalianTitles(req))
	row.Score, row.Scored, row.Codec = b.Score, true, b.Codec
	if row.Quality == "" {
		row.Quality = b.Quality
	}
}

// oldUnavailable says why an old grab whose row is built from the grab, and
// that waits for no replacement, cannot be chosen again from the list. A
// torrent added by hand has no saved source (its magnet could only be made
// again from its hashes, without trackers: requests.GrabMagnet), and adding
// it again by hand is refused (the request has it already, ErrAdoptLinked),
// so the text does not suggest it. When the choice that replaced it is
// partly in the library (partial, mirroring the partial case of
// requests.reviveMixed, which stays the one that refuses), that is the
// reason, whatever the kind of old grab.
func oldUnavailable(g store.Grab, behindPartial bool) string {
	if behindPartial {
		return "non più disponibile: la scelta che l'ha sostituito è in libreria solo in parte (alcune puntate della stagione sono di altre release), e tornare a questa release mescolerebbe i file: decidi prima su quella dalla pagina della richiesta"
	}
	if !handGrab(g) {
		return "non più disponibile: la release non è più nell'elenco dell'ultima ricerca"
	}
	if _, err := requests.GrabMagnet(g); err != nil {
		return "non più disponibile: il torrent era stato importato a mano e dai suoi hash salvati non si rifà il magnet"
	}
	return "non più disponibile: il torrent era stato importato a mano e la sua sorgente non è salvata, da qui non si rimanda"
}

// grabOrigin is «Origine» of the row of a torrent added by hand: the
// indexers its trackers, comment or source name (message 485, A), "" when
// none or when it cannot be said (logged, the page shows the row without).
func (s *Server) grabOrigin(ctx context.Context, g store.Grab) string {
	if s.opt.Origins == nil {
		return ""
	}
	names, err := s.opt.Origins.GrabOrigins(ctx, g)
	if err != nil {
		s.log.Warn("origin of a torrent added by hand not read", "request", g.RequestID, "grab", g.ID, "err", err)
		return ""
	}
	return strings.Join(names, ", ")
}
