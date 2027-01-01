package web

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/titles"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// Adopter links torrents to requests and sends releases chosen by hand:
// *requests.Service, with or without Prowlarr (PlanChoose says when it is
// missing).
type Adopter interface {
	PlanAdopt(ctx context.Context, ar requests.AdoptRequest) (requests.AdoptPlan, error)
	PlanChoose(ctx context.Context, cr requests.ChooseRequest) (requests.AdoptPlan, error)
	Adopt(ctx context.Context, confirmed requests.AdoptPlan) (requests.AdoptResult, error)
	// PlanAdoptForTitle and AdoptForTitle are the same for a title with no
	// request: it is created only when the plan is confirmed, with the grab.
	PlanAdoptForTitle(ctx context.Context, tr requests.AdoptTitleRequest) (requests.AdoptPlan, error)
	AdoptForTitle(ctx context.Context, confirmed requests.AdoptPlan) (requests.AdoptResult, error)
	Orphans(ctx context.Context, ts requests.TitleSearcher) ([]requests.Orphan, error)
}

// maxUpload is the largest .torrent file taken from the form. A .torrent is
// a few hundred KB; this leaves room for the ones of big collections.
const maxUpload = 5 << 20

// ---- plans waiting for the confirmation

// pending is what was planned and is waiting for a yes. It is kept here, not
// in the page: a .torrent uploaded or fetched from an address is not sent
// back and forth through the browser, and a confirmation can only be of a
// plan this server made. The confirmation carries out this very plan, the
// one shown: Adopt makes it again and refuses if anything changed, as the
// command line does.
type pending struct {
	plan  requests.AdoptPlan // its AdoptRequest has the payload, if any
	reqID int64
	at    time.Time
	// offer is the token of the page that offers to replace a download:
	// it leads to the plan that replaces, and is no plan to confirm.
	offer bool
	// cancel is the plan of the cancel of a replacement (D55), kept in a
	// store of its own (Server.cancels): plan is empty then.
	cancel *requests.CancelPlan
	// failed is the plan of a way out of a failed import (message 389),
	// kept in the same store as cancel.
	failed *requests.FailedPlan
	// series is the plan of «Prendi la serie completa» from the list of
	// the releases (deviation 13), kept in the same store as cancel.
	series *requests.SeriesPlan
}

// plans keeps the plans that wait for a confirmation: few, short-lived, and
// each good for one confirmation.
type plans struct {
	mu   sync.Mutex
	m    map[string]pending
	used map[string]*confirmed // the confirmations of a link that arrived, by their token
	now  func() time.Time
	rand io.Reader // crypto/rand when nil
}

// secondPress is how long after a failed confirmation the same button pressed
// again is still a second press of it.
const secondPress = 10 * time.Second

const planOver = "Il piano è scaduto o è già stato usato: ricomincia dalla pagina della richiesta."

// confirmed is a confirmation that arrived: a second press of the same button
// is told how the first one went, never that nothing is there.
type confirmed struct {
	at   time.Time
	done chan struct{} // closed when the first one is over
	err  error         // read after done
	end  time.Time     // of the first one, read after done
}

const (
	planTTL  = 20 * time.Minute
	planKeep = 8
)

// put keeps a plan and returns its token. Without randomness there is no
// safe token, and no plan.
func (p *plans) put(reqID int64, plan requests.AdoptPlan, offer bool) (string, error) {
	return p.keep(pending{plan: plan, reqID: reqID, offer: offer})
}

// keep keeps what waits for a yes, from now, and returns its token.
func (p *plans) keep(v pending) (string, error) {
	var b [16]byte
	src := p.rand
	if src == nil {
		src = rand.Reader
	}
	if _, err := io.ReadFull(src, b[:]); err != nil {
		return "", fmt.Errorf("plan token: %w", err)
	}
	token := hex.EncodeToString(b[:])
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.m == nil {
		p.m = map[string]pending{}
	}
	now := p.now()
	for k, v := range p.m {
		if now.Sub(v.at) > planTTL {
			delete(p.m, k)
		}
	}
	for len(p.m) >= planKeep { // the oldest goes
		oldest, at := "", now
		for k, v := range p.m {
			if oldest == "" || v.at.Before(at) {
				oldest, at = k, v.at
			}
		}
		delete(p.m, oldest)
	}
	v.at = now
	p.m[token] = v
	return token, nil
}

// get returns a plan without using it up.
func (p *plans) get(token string) (pending, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.m[token]
	if ok && p.now().Sub(v.at) > planTTL {
		delete(p.m, token)
		ok = false
	}
	return v, ok
}

// take returns a plan and forgets it, in one step: a confirmation counts
// once, even when two arrive together.
func (p *plans) take(token string) (pending, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.m[token]
	delete(p.m, token)
	if ok && p.now().Sub(v.at) > planTTL {
		ok = false
	}
	return v, ok
}

// confirm is take for the confirmation of a link, which is remembered: over
// is told the outcome, once. When the plan was confirmed already, ok is false
// and first is that confirmation.
func (p *plans) confirm(token string) (v pending, over func(error), first *confirmed, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if c := p.used[token]; c != nil && now.Sub(c.at) <= planTTL {
		return pending{}, nil, c, false
	}
	v, ok = p.m[token]
	delete(p.m, token)
	if !ok || now.Sub(v.at) > planTTL {
		return pending{}, nil, nil, false
	}
	if v.offer { // no plan to confirm: nothing to remember
		return v, func(error) {}, nil, true
	}
	for k, c := range p.used {
		if now.Sub(c.at) > planTTL {
			delete(p.used, k)
		}
	}
	if p.used == nil {
		p.used = map[string]*confirmed{}
	}
	c := &confirmed{at: now, done: make(chan struct{})}
	p.used[token] = c
	return v, func(err error) { c.err, c.end = err, p.now(); close(c.done) }, nil, true
}

// ---- the page of a plan

// linkPage is the page of the plan to link a torrent to a request, in its
// three moments: the plan to confirm, the offer to replace what is there, and
// the outcome.
type linkPage struct {
	base
	ID      int64
	Name    string
	Stage   string // "piano", "sostituire" or "fatto"
	Plan    view.PlanText
	Token   string
	Message string // why the item is not free (stage "sostituire")
	Replace bool   // the plan replaces a download
	// Imported: one of the downloads replaced is in the library already
	// (D36): the plan lists the library files that go away.
	Imported bool
	// BelowMin: a download replaced is complete and below the minimum ratio
	// of the engine: the page offers the other choice (ForceNow: the plan
	// removes it now; otherwise it seeds to the minimum, the default).
	BelowMin bool
	ForceNow bool
	Chosen   bool // a release of a search, not a torrent from outside
	Lines    []string
	Failed   bool
	Back     string // the page of the title
	Return   string // where «Indietro» of the plan leads (returnTo)
	// NewTitle ("movie/192"): the plan is for a title with no request (ID is
	// 0), whose forms go under the address of the title.
	NewTitle string
}

// Base is the address the forms of the plan post under.
func (p linkPage) Base() string {
	if p.ID == 0 && p.NewTitle != "" {
		return "titolo/" + p.NewTitle
	}
	return fmt.Sprintf("richieste/%d", p.ID)
}

// newTitleOf is the "kind/id" of the title of a plan for a title with no
// request; empty for any other plan.
func newTitleOf(plan requests.AdoptPlan) string {
	if plan.ForTitle == nil {
		return ""
	}
	return fmt.Sprintf("%s/%d", plan.ForTitle.Kind, plan.ForTitle.TMDBID)
}

// replan plans ar again, with the call that fits it: a title with no request
// has its own.
func replan(ctx context.Context, ad Adopter, ar requests.AdoptRequest) (requests.AdoptPlan, error) {
	if ar.ForTitle != nil {
		return ad.PlanAdoptForTitle(ctx, requests.AdoptTitleRequest{By: ar.By, Title: *ar.ForTitle, Hash: ar.Hash, Payload: ar.Payload, Target: ar.Target, Chosen: ar.Chosen})
	}
	return ad.PlanAdopt(ctx, ar)
}

// adopter is the service that links torrents; nil when no downloader is set up.
func (s *Server) adopter(w http.ResponseWriter, r *http.Request) (Adopter, bool) {
	if s.opt.Adopter == nil {
		s.failWith(w, r, http.StatusServiceUnavailable, download.LabelCap(s.opt.Torrents)+" non è configurato: non posso collegare torrent.")
		return nil, false
	}
	return s.opt.Adopter, true
}

func backOf(req store.Request) string { return fmt.Sprintf("titolo/%s/%d", req.Kind, req.TMDBID) }

// failAdopt answers an error of planning or adopting: the ones that say what
// is wrong are shown as they are, the others become the generic message.
func (s *Server) failAdopt(w http.ResponseWriter, r *http.Request, err error) {
	if requests.IsUserError(err) {
		status := http.StatusBadRequest
		if errors.Is(err, requests.ErrAdoptChanged) || errors.Is(err, requests.ErrAdoptCovered) || errors.Is(err, requests.ErrAdoptImported) ||
			errors.Is(err, requests.ErrReviveMixed) || errors.Is(err, requests.ErrRevivePack) || errors.Is(err, requests.ErrReviveWaiting) ||
			errors.Is(err, requests.ErrReviveRetiring) ||
			errors.Is(err, requests.ErrReviveReplacerActive) || errors.Is(err, requests.ErrReviveSwap) {
			status = http.StatusConflict
		}
		s.failWith(w, r, status, view.AdoptErrorText(err))
		return
	}
	s.fail(w, r, err)
}

// showPlan shows the plan of ar, or what stands in the way. Nothing is sent
// or changed by it.
func (s *Server) showPlan(w http.ResponseWriter, r *http.Request, plan requests.AdoptPlan, err error) {
	req := plan.Request
	switch {
	case err == nil:
	case errors.Is(err, requests.ErrAdoptCovered):
		// The item has a download. Say which, and offer to replace it: that
		// is a second, explicit step.
		token, terr := s.plans.put(req.ID, plan, true)
		if terr != nil {
			s.fail(w, r, terr)
			return
		}
		s.chosenPage(w, r, plan)
		s.render(w, http.StatusOK, "link", "", linkPage{base: base{Title: "Collega un torrent", Root: root(r), Nav: "richieste"}, ID: req.ID,
			Name: view.NameYear(req), Stage: "sostituire", Token: token, Message: upperFirst(requests.CoveredMessage(err)), Chosen: plan.Chosen != nil, Back: backOf(req),
			Return: returnTo(r, backOf(req))})
		return
	default:
		s.failAdopt(w, r, err)
		return
	}
	token, err := s.plans.put(req.ID, plan, false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.chosenPage(w, r, plan)
	below := slices.ContainsFunc(plan.Replaces, func(rp requests.ReplacePlan) bool { return rp.Remove && !rp.Imported && rp.Seed.BelowMinimumNow() })
	s.render(w, http.StatusOK, "link", "", linkPage{base: base{Title: "Collega un torrent", Root: root(r), Nav: "richieste"}, ID: req.ID,
		Name: view.NameYear(req), Stage: "piano", Plan: view.AdoptPlanText(plan), Token: token, Replace: len(plan.Replaces) > 0, Chosen: plan.Chosen != nil, Back: backOf(req), NewTitle: newTitleOf(plan),
		Return:   returnTo(r, backOf(req)),
		Imported: slices.ContainsFunc(plan.Replaces, func(rp requests.ReplacePlan) bool { return rp.Imported }), BelowMin: below, ForceNow: plan.ForceNow})
}

// chosenPage tells htmx, when «Usa questa» was sent by it (R23), that the page
// it takes the place of the body with (the plan, or the item that has a
// download already) is a new one in the history: it goes under the address of
// the list of the releases, as the one before it, so that Back shows the list
// again and a reload shows the list too (the plan lives only in the server,
// the address of the form takes no GET). The address has the depth of the
// page the form is on, so that the <base> of that page stays right.
func (s *Server) chosenPage(w http.ResponseWriter, r *http.Request, plan requests.AdoptPlan) {
	if isHTMX(r) && plan.Chosen != nil && w.Header().Get("HX-Push-Url") == "" { // «Cerca torrent» pushes its own
		w.Header().Set("HX-Push-Url", releaseListPath(r, plan.Request.ID))
	}
}

// releaseListPath is the list of the releases of the item «Usa questa» was
// sent from, without the root: the form carries the item.
func releaseListPath(r *http.Request, id int64) string {
	q := url.Values{"stagione": {r.PostForm.Get("stagione")}, "episodio": {r.PostForm.Get("episodio")}}
	return fmt.Sprintf("richieste/%d/release?%s", id, q.Encode())
}

// linkNow plans the replacement again with the other choice for a replaced
// download complete and below the minimum ratio: removed now (an explicit
// choice) or left to seed to the minimum (the default). The new plan is
// shown and confirmed as any other.
func (s *Server) linkNow(w http.ResponseWriter, r *http.Request) {
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p, ok := s.plans.get(r.PostForm.Get("piano"))
	if !ok || p.offer {
		s.failWith(w, r, http.StatusGone, "Il piano è scaduto: ricomincia dalla pagina della richiesta.")
		return
	}
	ar := p.plan.AdoptRequest
	// Removing now is a choice for the torrents the plan removes; for one of
	// an imported item (D36) it does not exist: it seeds on until the new
	// one is imported.
	ar.ForceNow = r.PostForm.Get("subito") == "si" &&
		slices.ContainsFunc(p.plan.Replaces, func(rp requests.ReplacePlan) bool { return rp.Remove && !rp.Imported })
	plan, err := replan(r.Context(), ad, ar)
	if err != nil {
		s.failAdopt(w, r, err)
		return
	}
	s.plans.take(r.PostForm.Get("piano"))
	s.showPlan(w, r, plan, nil)
}

// linkReplace is the second step when the item has a download: the same
// torrent, planned again with the replacement, which the page then lists.
func (s *Server) linkReplace(w http.ResponseWriter, r *http.Request) {
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p, ok := s.plans.get(r.PostForm.Get("piano"))
	if !ok {
		s.failWith(w, r, http.StatusGone, "Il piano è scaduto: ricomincia dalla pagina della richiesta.")
		return
	}
	ar := p.plan.AdoptRequest
	ar.Replace = true
	plan, err := replan(r.Context(), ad, ar)
	if err != nil {
		s.failAdopt(w, r, err)
		return
	}
	s.plans.take(r.PostForm.Get("piano"))
	s.showPlan(w, r, plan, nil)
}

// linkConfirm carries out a plan that was shown, once.
func (s *Server) linkConfirm(w http.ResponseWriter, r *http.Request) {
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p, over, first, ok := s.plans.confirm(r.PostForm.Get("piano"))
	if first != nil { // pressed twice: the browser shows this answer, not the first one
		select {
		case <-first.done:
		case <-r.Context().Done():
			return
		}
		if first.err != nil && s.plans.now().Sub(first.end) > secondPress {
			s.failWith(w, r, http.StatusGone, planOver) // not a second press: who tries again needs a new plan
			return
		}
		if first.err != nil {
			s.failAdopt(w, r, first.err)
			return
		}
		s.failWith(w, r, http.StatusGone, "Già fatto: la prima conferma è andata a buon fine, e la seconda non ha cambiato niente. Il torrent è nella pagina della richiesta.")
		return
	}
	if !ok {
		s.failWith(w, r, http.StatusGone, planOver)
		return
	}
	var err error
	defer func() { over(err) }()
	if p.offer {
		s.failWith(w, r, http.StatusConflict, "La voce ha già un download: per sostituirlo serve prima il piano della sostituzione.")
		return
	}
	// A closed tab must not stop it halfway: the torrent may be sent already.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	plan := p.plan
	var res requests.AdoptResult
	reqID := p.reqID
	if plan.ForTitle != nil {
		// The request of the title is made by this confirmation, with the grab.
		res, err = ad.AdoptForTitle(ctx, plan)
		reqID = res.Grab.RequestID
	} else {
		res, err = ad.Adopt(ctx, plan)
	}
	// The torrent may have changed hands whatever the outcome: the lists
	// of the orphans and of the downloads are read again.
	s.forgetOrphans()
	s.dlSnap.forget()
	if err != nil && res.Grab.ID != 0 {
		// It is recorded, and what it replaces is gone: only the first look at
		// it went wrong, and the monitor goes on from there.
		s.log.Warn("torrent linked, its first check failed: left to the monitor", "request", reqID, "grab", res.Grab.ID, "err", err)
		err = nil
	}
	if err != nil {
		s.log.Warn("link torrent failed", "request", p.reqID, "err", err)
		s.failAdopt(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "link", "", linkPage{base: base{Title: "Fatto", Root: root(r), Nav: "richieste"}, ID: reqID,
		Name: view.NameYear(plan.Request), Stage: "fatto", Lines: view.AdoptOutcomeText(plan, res), Chosen: plan.Chosen != nil, Back: backOf(plan.Request)})
}

// ---- the releases found by the last search

type itemTab struct {
	Label   string
	Href    string
	Count   int
	Current bool
	// New: the tab came while the page was open, less than TabNewFor ago:
	// it says «nuova».
	New bool
	key itemKey
}

// itemKey is an item of a request: a season and an episode (0: the pack or
// the movie).
type itemKey struct{ s, e int }

// TabNewFor is how long a new tab says «nuova».
const TabNewFor = time.Minute

// releaseTabs makes the tabs of the items of a request that have a saved
// search, or a download that holds them (topGrabs) even with no search, in
// order, and picks the current one: want, or the first. waiting is true
// while a search may add a tab: one of the request is running, or an item is
// asked for and has no saved search yet (a season just added).
func (s *Server) releaseTabs(ctx context.Context, req store.Request, items []store.Item, grabs []store.Grab, want [2]int) (tabs []itemTab, cur itemKey, itemName string, waiting bool, err error) {
	var withFound []itemKey
	counts := map[itemKey]int{}
	waiting = s.jobs.running(req.ID)
	for _, it := range items {
		f, err := requests.FoundWithOwn(ctx, s.opt.Store, req.ID, it.Season, it.Episode)
		if err != nil {
			return nil, itemKey{}, "", false, err
		}
		k := itemKey{it.Season, it.Episode}
		if len(f) == 0 {
			if it.State == store.StateRequested && !requests.IsSpecial(it) {
				waiting = true
			}
			continue
		}
		withFound = append(withFound, k)
		counts[k] = len(f)
	}
	// An item with no saved search but a grab at the top gets a tab of its
	// own, which counts those rows.
	searched := len(withFound)
	for _, g := range topGrabs(grabs) {
		k := itemKey{g.Season, g.Episode}
		i := slices.Index(withFound, k)
		if i < 0 {
			withFound = append(withFound, k)
			i = len(withFound) - 1
		}
		if i >= searched {
			counts[k]++
		}
	}
	sort.Slice(withFound, func(i, j int) bool {
		a, b := withFound[i], withFound[j]
		if a.s != b.s {
			return a.s < b.s
		}
		return a.e < b.e
	})
	cur = itemKey{-1, -1}
	for _, k := range withFound {
		if k == (itemKey{want[0], want[1]}) {
			cur = k
		}
	}
	if cur.s < 0 && len(withFound) > 0 {
		cur = withFound[0]
	}
	for _, k := range withFound {
		label := "Film"
		if req.Kind == string(tmdb.KindShow) {
			label = view.ScheduleItemName(req, k.s, k.e)
		}
		href := fmt.Sprintf("richieste/%d/release?stagione=%d&episodio=%d", req.ID, k.s, k.e)
		tab := itemTab{Label: label, Href: href, Count: counts[k], Current: k == cur, key: k}
		tabs = append(tabs, tab)
		if k == cur {
			itemName = label
		}
	}
	return tabs, cur, itemName, waiting, nil
}

// releaseTabsFragment is the tabs of the page of the releases, asked again
// by the page every 10 s while a search may add one (Waiting), every
// 30 s otherwise. A page
// that had no tab at all (vuota) is loaded again whole when the first one
// comes: it has no table to keep.
func (s *Server) releaseTabsFragment(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	want := [2]int{-1, -1}
	if v := q.Get("stagione"); v != "" {
		want[0], _ = strconv.Atoi(v)
		want[1], _ = strconv.Atoi(q.Get("episodio"))
	}
	if !isHTMX(r) {
		redirect(w, r, fmt.Sprintf("richieste/%d/release?stagione=%d&episodio=%d", id, want[0], want[1]))
		return
	}
	ctx := r.Context()
	req, err := s.opt.Store.Request(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.opt.Store.Items(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	grabs, err := s.opt.Store.Grabs(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pg := releasesPage{ByHand: req.ByHand, ID: id, Season: want[0], Episode: want[1]}
	if had, err := strconv.Atoi(q.Get("copie")); err == nil {
		pg.copiesNotice(s.copyCheck(id, want[0], want[1]), had)
	}
	var cur itemKey
	if pg.Tabs, cur, _, pg.Waiting, err = s.releaseTabs(ctx, req, items, grabs, want); err != nil {
		s.fail(w, r, err)
		return
	}
	if was := q.Get("attesa"); was != "" {
		// The page said a search was coming (message 429): it loads again,
		// whole, when that changes (the search ended, with or without
		// results, or the one due started by hand), and until then the tabs
		// go on asking.
		saved := false
		if cur.s >= 0 {
			cur = itemKey{want[0], want[1]}
			found, err := requests.FoundWithOwn(ctx, s.opt.Store, id, cur.s, cur.e)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			saved = len(found) > 0
		}
		now, err := s.searchComing(ctx, id, cur)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if now != was || saved {
			w.Header().Set("HX-Refresh", "true")
			w.WriteHeader(http.StatusOK)
			return
		}
		pg.Coming, pg.Waiting = now, true
	}
	if q.Get("cerca") != "" {
		// «Rifai la ricerca» was running when the page was loaded: the page
		// loads again, whole, when it ends (the list and the time at the top
		// are new), and until then the tabs go on asking.
		if !s.jobs.running(id) {
			w.Header().Set("HX-Refresh", "true")
			w.WriteHeader(http.StatusOK)
			return
		}
		pg.Refreshing = true
	}
	if q.Get("vuota") != "" && len(pg.Tabs) > 0 {
		w.Header().Set("HX-Refresh", "true")
		w.WriteHeader(http.StatusOK)
		return
	}
	pg.Seen, pg.Fresh = markNewTabs(pg.Tabs, q.Get("visti"), q.Get("nuove"), s.opt.Now())
	s.renderFragment(w, http.StatusOK, "releases", "tabs", pg)
}

// The searches that bring a saved search to a page that has none (message
// 429): one running now, or one of the automatic searches due.
const (
	comingRunning = "corso"
	comingDue     = "arrivo"
)

// searchComing says whether a search of the request is running now
// (comingRunning) or about to start (comingDue) for the item cur, or for any
// item with cur.s < 0 (the page with no tab). A search again of another
// entry (D51) does not count for cur; a whole search of the request does.
// About to start is a row of the automatic searches (SCHEDULER on), of an
// item, active and due now: the next round searches it.
func (s *Server) searchComing(ctx context.Context, id int64, cur itemKey) (string, error) {
	if s.jobs.running(id) {
		if jk, ok := s.jobs.itemOf(id); !ok || cur.s < 0 || jk == cur {
			return comingRunning, nil
		}
	}
	if !s.opt.Config.Scheduler || !s.canSearch() {
		return "", nil
	}
	rows, err := s.opt.Store.Schedules(ctx, id)
	if err != nil {
		return "", fmt.Errorf("schedule of request %d: %w", id, err)
	}
	now := s.opt.Now()
	for _, r := range rows {
		if r.State != store.ScheduleActive || r.Kind == store.ScheduleLibrary || r.NextAt.After(now) {
			continue
		}
		if cur.s < 0 || r.Season == cur.s && r.Episode == cur.e {
			return comingDue, nil
		}
	}
	return "", nil
}

// tabKeys writes the items of tabs for the address of the fragment: "3-0,4-0".
func tabKeys(keys []itemKey) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = fmt.Sprintf("%d-%d", k.s, k.e)
	}
	return strings.Join(out, ",")
}

// markNewTabs marks «nuova» the tabs that came while the page was open:
// those not in seen (the tabs of the page when it was loaded, and those
// older than TabNewFor). fresh lists the new ones with the time they came
// ("5-0@1764259200"): a tab stays «nuova» TabNewFor, then it is seen. The
// two lists go back into the address of the next request.
func markNewTabs(tabs []itemTab, seen, fresh string, now time.Time) (seenOut, freshOut string) {
	old := map[itemKey]bool{}
	for _, v := range strings.Split(seen, ",") {
		var k itemKey
		if _, err := fmt.Sscanf(v, "%d-%d", &k.s, &k.e); err == nil {
			old[k] = true
		}
	}
	since := map[itemKey]time.Time{}
	for _, v := range strings.Split(fresh, ",") {
		var k itemKey
		var at int64
		if _, err := fmt.Sscanf(v, "%d-%d@%d", &k.s, &k.e, &at); err == nil {
			since[k] = time.Unix(at, 0)
		}
	}
	var seenKeys []itemKey
	var freshParts []string
	for i, t := range tabs {
		k := t.key
		at, isFresh := since[k]
		switch {
		case old[k]:
			seenKeys = append(seenKeys, k)
		case !isFresh:
			at = now
			fallthrough
		case now.Sub(at) < TabNewFor:
			tabs[i].New = true
			freshParts = append(freshParts, fmt.Sprintf("%d-%d@%d", k.s, k.e, at.Unix()))
		default:
			seenKeys = append(seenKeys, k)
		}
	}
	return tabKeys(seenKeys), strings.Join(freshParts, ",")
}

type releaseRow struct {
	ID      string
	Title   string
	Details string // the page of the release on its indexer (indexer.DetailsURL); "" = no link
	Quality string
	Codec   string
	Size    string
	Seeders int
	// NoSeeders: the seeders could not be read (SeedersText); 0 for the order.
	NoSeeders bool
	Score     int
	Indexers  string
	Indexer   string // the one the file comes from, for the amber notice of «Usa questa»
	Status    string // accepted, rejected, filtered; grab for a row built from a grab
	Label     string // the word of its one badge, in Italian
	// Tone is the colour of the badge (view.ReleaseTone; messages 424 and
	// 426): ok, maybe or no; "" for a row built from a grab (grey).
	Tone      view.Tone
	Reason    string
	Note      string
	OverLimit bool
	Taken     string // already sent for this request, in Italian; empty if not
	// InUse: the torrent of a download the item uses now (inUse, message
	// 597): always in sight, «in uso» in the place of what the search thinks
	// of it. Use is its state in plain words («in libreria»), in the place
	// of «già inviata: …»; "" for a state with no such word.
	InUse bool
	Use   string
	// Replaced: its grab was replaced, or its import failed and asks for it (message 589) (by hand or by the monitor): «Usa questa»
	// is offered next to «già inviata: sostituito» (D40).
	Replaced bool
	// Discard: the release was discarded for the request before, and why
	// (view.RowBadge); "" when it was not.
	Discard string
	// Cancel is the grab of the active choice of the item this release is,
	// when it can be cancelled (D55): «Annulla scelta» in the place of «Usa
	// questa», and the row at the top of the list. 0: none.
	Cancel int64
	// Waiting: its grab is the old one of a replacement under way: only its
	// state, no button (it comes back by cancelling the new one).
	Waiting bool
	// InLibrary: with Waiting, the old grab is imported and stays in the
	// library until the new one is; otherwise it is still downloading.
	InLibrary bool
	// FromGrab: the row is built from a grab, not from the saved search
	// (D55); Hand: that grab is a torrent added by hand.
	FromGrab, Hand bool
	// Scored: a row built from a grab whose points are known: from its
	// copy in the search, or, for a torrent added by hand, from its name
	// with the rules of the search (scoreByName, message 488). Without, a
	// row built from a grab shows «—».
	Scored bool
	// Unavailable: an old grab that cannot be chosen again from here, and
	// why, in Italian: no button.
	Unavailable string
	// Failed is the grab of this release whose import failed: the ways out
	// (message 389, G1-4) are offered on the row. 0: none.
	Failed int64
	// Series: a pack of several seasons the search left out for this
	// request: «Prendi la serie completa» in the place of «Accetta
	// comunque» (deviation 13).
	Series bool
	// Copies are the copies of the same release this row leads, itself the
	// first (groupReleaseRows, message 470); CopiesNote says how many
	// («3 copie», «2 copie, 2 torrent diversi»), "" for a release alone.
	// CopyTaken: this one was never sent, another copy was, and which.
	Copies     []releaseRow
	CopiesNote string
	CopyTaken  string
	// Same: a copy of the torrent of the grab of the row leading it
	// (leadCopies, message 483): the same torrent already there, no button.
	Same bool
	// ofGrab: the rows of the search that are the torrent of the grab of
	// this row, when there is more than the row itself (leadCopies).
	ofGrab []releaseRow
	// Maybe: a copy with no info hash in a group where another copy was
	// sent or discarded (message 490): «forse lo stesso torrent di …». Only
	// a note: its button stays, as it is not sure to be the same torrent.
	Maybe string
	// Found: a row built from a grab whose torrent is in the search: its
	// indexers, seeders and leechers are the ones of its copies.
	Found bool
	// Leechers: nil when no indexer gave them.
	Leechers *int
	// Origin: for a torrent added by hand, the indexers whose domains its
	// trackers, comment or source name (message 485); "" when none.
	Origin string
	// what the grouping and the sort read: the size in bytes, the info
	// hash and the indexers as saved (a comma separated list)
	bytes       int64
	hash        string
	rawIndexers string
	// discardWhy: why the release was discarded, "" when it was not.
	discardWhy string
}

type releasesPage struct {
	base
	ID   int64
	Name string
	Back string
	Tabs []itemTab
	// ByHand: the person chooses the releases of the title (message 684): no
	// search sends anything, and the page asks sooner for the one that runs.
	// Empty is why the list has nothing, when the search is over.
	ByHand bool
	Empty  string
	// Waiting: a search may add a tab, so the tabs ask for themselves
	// again every 10 s, not 30 (releaseTabsFragment).
	Waiting bool
	// Seen and Fresh are the tabs the page has already shown, and the new
	// ones with when they came, for the address of the fragment (markNewTabs).
	Seen, Fresh string
	Season      int
	Episode     int
	Self        string // the address of this list, where «Indietro» of a plan opened from it leads
	ItemName    string
	Rows        []releaseRow
	Hidden      int
	All         bool
	Searched    string // when the saved search was made
	CanSend     bool   // there is a Prowlarr to fetch the release from
	// Resolves: a failed import has «Risolvi…» on its row (false without
	// a service that offers the ways out).
	Resolves bool
	// Special: the open entry is a special of a show (season 0, an
	// episode): the list can be searched again, no release can be sent yet.
	Special bool
	Current string // what the item has now, in Italian
	// Limit is the time «Usa questa» may take to have the file, in
	// seconds (INDEXER_TIMEOUT): the amber notice counts it down.
	Limit int
	// Fail: «Usa questa» could not have the file of a release; the page is
	// shown again with the red notice, to try it again or the next one.
	Fail *chooseFail

	// «Rifai la ricerca» (D51): Sends is true when the open entry has no
	// release taken (the search sends its best one; otherwise it only
	// updates the list); Searching, that a search of the request is running
	// (the button waits); Refreshing, that the one running is for this entry,
	// so the page loads again by itself when it ends; Research says how the
	// last search again of this entry went.
	Sends, Searching, Refreshing bool
	Research                     *jobView
	// Coming (message 429): with no saved search to show (no tab, or the
	// open tab has none), a search that will bring one: comingRunning when
	// a search of the request runs now, comingDue when a row of the
	// automatic searches is due; "" when none, and only then the page says
	// there is no saved search. The tabs ask with it, and the page loads
	// again when it changes.
	Coming string

	// The copies of the list, compared by hash in the background (message
	// 500): Comparing says how far it is («3 di 9»), "" when it is not
	// working; CopiesNew, that it ended and joined copies the list on the
	// page has apart. CopiesJoined is how many it had joined when the list
	// was made, which the list carries and the tabs ask with; ListHref is
	// the address of the list as it is shown.
	Comparing    string
	CopiesNew    bool
	CopiesJoined int
	ListHref     string

	// HasCancel: a row of the list has «Annulla scelta» (D55), which the
	// rows of the old ones waiting for it point to.
	HasCancel bool
	// Sort is the sort of the list in the address ("" the order of the
	// choice, message 470), Desc its direction; Heads the headings with the
	// address of their sort, ChoiceHref the list in the order of the choice.
	Sort       string
	Desc       bool
	Heads      map[string]sortHead
	ChoiceHref string
	Orders     []sortHead // the same sorts as the entries of the menu of a phone
	// SortQuery is the part of an address that keeps the sort, for the
	// forms that lead back to the list.
	SortQuery string
	// NoItem: the tab is of a grab whose key is not an item of the request
	// (S01E03-04 added by hand, D55): «Rifai la ricerca» has nothing to
	// search for it.
	NoItem bool
}

// Every is how often the tabs ask for themselves again.
func (p releasesPage) Every() string {
	switch {
	case p.ByHand && p.Coming != "":
		return "3s"
	case p.Comparing != "":
		return "4s"
	case p.Waiting:
		return "10s"
	}
	return "30s"
}

// copiesNotice sets the notice of the copies on a page whose list was made
// when had of them were joined.
func (p *releasesPage) copiesNotice(c requests.CopyCheck, had int) {
	if c.Working {
		p.Comparing = fmt.Sprintf("%d di %d", c.Done, c.Total)
	}
	p.CopiesNew = !c.Working && c.Joined > had
}

// copyCheck is how the comparison of the copies of an item goes: the zero
// value when the service does not compare them.
func (s *Server) copyCheck(id int64, season, episode int) requests.CopyCheck {
	if c, ok := s.opt.Adopter.(CopyChecker); ok {
		return c.CopyCheck(id, season, episode)
	}
	return requests.CopyCheck{}
}

// CopyChecker tells how the comparison by hash of the copies of a saved
// search goes (requests.Service).
type CopyChecker interface {
	CopyCheck(requestID int64, season, episode int) requests.CopyCheck
}

// chooseFail is a release whose file could not be had, and what to do.
type chooseFail struct {
	Message string // why, in Italian (view.FetchMessage)
	Title   string
	Retry   releaseForm  // the same release again
	Next    *releaseForm // the next accepted one of the list; nil when none
}

// releaseForm is the form of «Usa questa» for one release.
type releaseForm struct {
	ReleaseID string
	Title     string
	Indexer   string
	Accept    bool // «accetta comunque»: one the search refused
}

const releasesShown = 40

// namesakeOnly reports whether f was left out only for a namesake (message
// 420, K3).
func namesakeOnly(f store.FoundRelease) bool { return view.NamesakeOnly(f.Status, f.ReasonCode) }

func (s *Server) releases(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	want := [2]int{-1, -1}
	if v := r.URL.Query().Get("stagione"); v != "" {
		want[0], _ = strconv.Atoi(v)
		want[1], _ = strconv.Atoi(r.URL.Query().Get("episodio"))
	}
	s.releasesPage(w, r, id, want, r.URL.Query().Get("tutte") != "", nil)
}

// releaseSortOf is the sort of the list asked by the request: by the address
// of a page, by the form of «Rifai la ricerca» or «Usa questa».
func releaseSortOf(r *http.Request) (string, bool) {
	q := r.URL.Query()
	if r.Method == http.MethodPost && r.PostForm != nil {
		q = r.PostForm
		// «Usa questa» carries the list it was sent from (ritorno)
		if q.Get("ordina") == "" && safeReturn(q.Get(returnField)) {
			if u, err := url.Parse(q.Get(returnField)); err == nil {
				q = u.Query()
			}
		}
	}
	return relSortOf(q)
}

// chooseLimit is how long «Usa questa» waits for the file of a release: a
// little longer than the limit of a request to Prowlarr (INDEXER_TIMEOUT),
// so that Prowlarr's own timeout comes first and is told as it is.
func (s *Server) chooseLimit() (prowlarr, ours time.Duration) {
	prowlarr = cmp.Or(s.opt.Config.IndexerTimeout, indexer.DefaultRequestTimeout)
	return prowlarr, prowlarr + 15*time.Second
}

// releasesPage shows the saved search of the item want (the first one with
// a saved search when it has none), with fail when «Usa questa» could not
// have the file of a release (502).
func (s *Server) releasesPage(w http.ResponseWriter, r *http.Request, id int64, want [2]int, all bool, fail *chooseFail) {
	ctx := r.Context()
	req, err := s.opt.Store.Request(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.opt.Store.Items(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	grabs, err := s.opt.Store.Grabs(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	discarded, err := s.opt.Store.DiscardedReasons(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, _ := s.chooseLimit()
	pg := releasesPage{base: base{Title: "Release trovate", Root: root(r), Nav: "richieste"}, ByHand: req.ByHand, ID: id, Name: view.NameYear(req), Back: backOf(req), CanSend: s.canSearch(), All: all,
		Limit: int(limit / time.Second), Fail: fail}
	status := http.StatusOK
	if fail != nil {
		status = http.StatusBadGateway
	}

	// One tab for each item that has a saved search.
	var cur itemKey
	if pg.Tabs, cur, pg.ItemName, pg.Waiting, err = s.releaseTabs(ctx, req, items, grabs, want); err != nil {
		s.fail(w, r, err)
		return
	}
	seen := make([]itemKey, len(pg.Tabs)) // the tabs of the page as loaded: none is «nuova»
	for i, t := range pg.Tabs {
		seen[i] = t.key
	}
	pg.Seen = tabKeys(seen)
	// «Usa questa» by htmx (R23): the list again, with the red notice, takes the
	// place of the body, and the history keeps one entry for the list.
	again := func() {
		if fail != nil && isHTMX(r) {
			w.Header().Set("HX-Replace-Url", releaseListPath(r, id))
		}
	}
	if cur.s < 0 {
		if pg.Coming, err = s.searchComing(ctx, id, cur); err != nil {
			s.fail(w, r, err)
			return
		}
		pg.Waiting = pg.Waiting || pg.Coming != ""
		if req.ByHand && pg.Coming == "" {
			pg.Empty = s.emptyList(id, items)
		}
		again()
		s.render(w, status, "releases", "", pg)
		return
	}
	pg.Season, pg.Episode = cur.s, cur.e
	pg.Sort, pg.Desc = releaseSortOf(r)
	pg.SortQuery = relSortQuery(pg.Sort, pg.Desc)
	pg.Self = itemListPath(id, cur.s, cur.e) + pg.SortQuery
	listBase := itemListPath(id, cur.s, cur.e)
	if all {
		listBase += "&tutte=1"
	}
	pg.Heads, pg.ChoiceHref = releaseHeads(listBase, pg.Sort, pg.Desc), listBase
	pg.Orders = releaseOrders(pg.Heads, pg.Sort)
	pg.NoItem = !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == cur.s && it.Episode == cur.e })

	found, err := requests.FoundWithOwn(ctx, s.opt.Store, id, cur.s, cur.e)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if found, err = s.overMax(ctx, found, req); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(found) > 0 {
		pg.Searched = view.When(found[0].FoundAt)
	}
	for _, g := range grabs {
		if g.Season == cur.s && (g.Episode == cur.e || g.Episode == 0 && cur.e == 0) && g.State != store.GrabReplaced && g.State != "" {
			pg.Current = g.Title + " (" + view.GrabStateLabel(g.State) + ")"
		}
	}
	// At the top the choices of the item (D55): those that can be cancelled,
	// the torrents added by hand and the choices linked to the old grabs
	// they replaced that are not in the search, each once; right under them those old grabs; then
	// the rest of the saved search, in its order. A choice or an old grab
	// whose release is in the search takes its row from there (moved, never
	// twice); one that is not, and a torrent added by hand always, has a row
	// built from its grab, which no new search takes away.
	active, waiting := s.cancelChoices(ctx, id, grabs, cur)
	imports, err := s.opt.Store.Imports(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	inLibrary := func(g store.Grab) bool {
		return slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == g.ID })
	}
	pg.HasCancel = len(active) > 0
	isActive := func(g store.Grab) bool {
		return slices.ContainsFunc(active, func(a store.Grab) bool { return a.ID == g.ID })
	}
	var tops, olds []store.Grab
	// behindPartial are the old grabs linked to a choice that is partly in the
	// library: going back to them is refused (requests.ErrReviveMixed).
	behindPartial := map[int64]bool{}
	for _, g := range grabs {
		if g.Season != cur.s || g.Episode != cur.e || !liveGrab(g) {
			continue
		}
		// A choice of the search that cannot be cancelled now stays at its
		// place in the search, as before D55, with no old row (the probe of
		// the downloader may have found nothing).
		linked := s.linkedOlds(ctx, id, g)
		if g.State == store.GrabPartial {
			for _, o := range linked {
				behindPartial[o.ID] = true
			}
		}
		// A download the search accepted stays at its place in the list; any
		// other one, not found or left out by the search, is at the top,
		// whatever its state (messages 595 and 597): what the item uses is
		// always in sight, with the ways out of a failed import (message 389).
		inSearch := slices.ContainsFunc(found, func(f store.FoundRelease) bool {
			return releaseOfGrab(f, g) && (f.Status == store.FoundAccepted || !inUse(g))
		})
		if inSearch && !handGrab(g) && !isActive(g) {
			continue
		}
		tops = append(tops, g)
		for _, o := range linked {
			if !slices.ContainsFunc(olds, func(x store.Grab) bool { return x.ID == o.ID }) {
				olds = append(olds, o)
			}
		}
	}
	mine := grabsFor(grabs, cur)
	// The note of a pack of several seasons that is a download: who uses it
	// now. The one offered to this season keeps the words of its offer.
	useNote := func(old, title string, ids []string) string {
		note, of := packUseNote(title, ids, grabs)
		if note == "" || strings.HasPrefix(old, requests.OwnPackNote) && !slices.Contains(of, cur.s) {
			return old
		}
		return note
	}
	foundRow := func(f store.FoundRelease) releaseRow {
		row := releaseRow{ID: f.ReleaseID, Title: f.Title, Details: indexer.DetailsURL(f.Details, ""), Quality: f.Quality, Codec: f.Codec, Size: foundSize(f.Size), Seeders: f.Seeders, NoSeeders: f.NoSeeders, Leechers: f.Leechers, Score: f.Score, Scored: true,
			Indexers: view.IndexerList(f.Indexers), Indexer: f.Indexer, Status: f.Status, Reason: f.Reason, Note: f.Note, OverLimit: f.OverLimit,
			bytes: f.Size, hash: f.InfoHash, rawIndexers: f.Indexers}
		// The state of the grab of the same torrent (releaseOfGrab: its
		// release ID or its info hash, message 490): a copy of a grab sent
		// is «già inviata» too, with no button sending it again. «Usa
		// questa» back to a replaced grab (D40) stays on the row with the
		// release ID of that grab alone: one button for the torrent.
		if g, ok := grabOfFound(f, mine); ok {
			row.Taken = view.GrabStateLabel(g.State)
			row.Replaced = (g.State == store.GrabReplaced || requests.AsksToChooseAgain(g)) && g.ReleaseID == f.ReleaseID
		}
		row.Series = f.Status != store.FoundAccepted && view.TakesSeries(f.ReasonCode) && requests.IsSeriesPack(f.Title)
		why, gone := discarded[f.ReleaseID]
		if !gone && f.InfoHash != "" {
			why, gone = discarded[strings.ToLower(f.InfoHash)]
		}
		if gone {
			row.discardWhy = why
		}
		b := view.ReleaseBadge(f.Status, f.ReasonCode, gone, why, requests.FinalDiscard(why))
		row.Label, row.Tone, row.Discard = b.Word, b.Tone, b.Discard
		if !b.Reason {
			row.Reason = ""
		}
		if i := slices.IndexFunc(mine, func(g store.Grab) bool { return waiting[g.ID] && releaseOfGrab(f, g) }); i >= 0 {
			row.Waiting, row.Replaced, row.InLibrary = true, false, inLibrary(mine[i])
		}
		if i := slices.IndexFunc(grabs, func(g store.Grab) bool { return failedOfItem(g, cur) && releaseOfGrab(f, g) }); i >= 0 {
			row.Failed = grabs[i].ID
		}
		if i := slices.IndexFunc(grabs, func(g store.Grab) bool { return usedBy(g, cur) && releaseOfGrab(f, g) }); i >= 0 {
			row.InUse, row.Taken = true, view.GrabStateLabel(grabs[i].State)
			row.Replaced = requests.AsksToChooseAgain(grabs[i]) && grabs[i].ReleaseID == f.ReleaseID
		}
		row.Note = useNote(f.Note, f.Title, []string{strings.ToLower(f.ReleaseID), strings.ToLower(f.InfoHash)})
		return row
	}
	used := make([]bool, len(found))
	// take is the rows of the release of g in the search (releaseOfGrab: its
	// release ID or its info hash, never the name), marked used: the copies
	// of the torrent of g (message 483).
	take := func(g store.Grab) []releaseRow {
		var copies []releaseRow
		for i, f := range found {
			if used[i] || !releaseOfGrab(f, g) {
				continue
			}
			used[i] = true
			if row := foundRow(f); f.ReleaseID == g.ReleaseID {
				copies = slices.Insert(copies, 0, row) // the release itself leads its copies
			} else {
				copies = append(copies, row)
			}
		}
		return copies
	}
	// rowOf is the row of g: the first of its copies in the search, or one
	// built from the grab when it has none or is a torrent added by hand
	// (that one always leads its copies), or when the search only left out
	// other releases of its torrent, under names of their own.
	rowOf := func(g store.Grab) (releaseRow, bool) {
		copies := take(g)
		if len(copies) == 0 || handGrab(g) || usedBy(g, cur) && copies[0].ID != g.ReleaseID && !slices.ContainsFunc(copies, func(c releaseRow) bool { return c.Status != store.FoundFiltered }) {
			row := grabRow(g)
			if row.Hand {
				row.Origin = s.grabOrigin(ctx, g)
				if len(copies) == 0 {
					s.scoreByName(&row, g, req)
				}
			}
			return leadCopies(row, copies), false
		}
		return leadCopies(copies[0], copies), true
	}
	var rows []releaseRow
	for _, g := range tops {
		row, found := rowOf(g)
		// «Usa questa» again on a failed import (message 589).
		row.Taken, row.Replaced, row.Waiting = view.GrabStateLabel(g.State), found && requests.AsksToChooseAgain(g) && row.ID == g.ReleaseID, false
		if isActive(g) {
			row.Cancel = g.ID
		}
		if failedOfItem(g, cur) {
			row.Failed = g.ID
		}
		row.Note = useNote(row.Note, g.Title, g.IDs())
		if usedBy(g, cur) {
			s.fillInUse(ctx, &row, g, grabs, req)
		}
		rows = append(rows, row)
	}
	for _, o := range olds {
		row, ok := rowOf(o)
		if !ok {
			row.Taken = view.GrabStateLabel(o.State)
			if waiting[o.ID] {
				row.Waiting, row.InLibrary = true, inLibrary(o)
			} else {
				row.Unavailable = oldUnavailable(o, behindPartial[o.ID])
			}
		}
		rows = append(rows, row)
	}
	// The rows of the search in their order, but the ones left out only for
	// a namesake right after the accepted ones, before the others refused
	// or left out (message 422): the ones most likely taken by hand.
	group := func(f store.FoundRelease) int {
		switch {
		case f.Status == store.FoundAccepted:
			return 0
		case namesakeOnly(f):
			return 1
		}
		return 2
	}
	for g := range 3 {
		for i, f := range found {
			if used[i] || group(f) != g {
				continue
			}
			// The download in use once, with its copies, at the place of the
			// first one accepted.
			if n := slices.IndexFunc(grabs, func(g store.Grab) bool { return usedBy(g, cur) && releaseOfGrab(f, g) }); n >= 0 {
				row, _ := rowOf(grabs[n])
				row.Note = useNote(row.Note, grabs[n].Title, grabs[n].IDs())
				rows = append(rows, row)
				continue
			}
			rows = append(rows, foundRow(f))
		}
	}
	pg.Rows = groupReleaseRows(rows)
	sortReleaseRows(pg.Rows, pg.Sort, pg.Desc)
	for i := range pg.Rows {
		pg.Rows[i].sayInUse(grabs, cur)
	}
	if len(pg.Rows) > releasesShown && !pg.All {
		pg.Rows = inUseInSight(pg.Rows, releasesShown)
		pg.Hidden = len(pg.Rows) - releasesShown
		pg.Rows = pg.Rows[:releasesShown]
	}
	entryTaken, err := s.entryTaken(ctx, items, grabs, id, cur)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pg.Special = req.Kind == string(tmdb.KindShow) && cur.s == 0 && cur.e > 0
	pg.Sends, pg.Searching = !entryTaken && !pg.Special && !req.ByHand, s.jobs.running(id)
	if jk, ok := s.jobs.itemOf(id); ok && jk == cur || req.ByHand && req.Kind == string(tmdb.KindMovie) {
		// Also the first search of a film by hand: its page was opened on it.
		pg.Refreshing = pg.Searching
	}
	if len(found) == 0 {
		if pg.Coming, err = s.searchComing(ctx, id, cur); err != nil {
			s.fail(w, r, err)
			return
		}
		pg.Waiting = pg.Waiting || pg.Coming != ""
	}
	pg.Research = s.researchState(id, cur)
	pg.Resolves = s.failedResolver() != nil
	check := s.copyCheck(id, cur.s, cur.e)
	pg.CopiesJoined, pg.ListHref = check.Joined, listBase+pg.SortQuery
	pg.copiesNotice(check, check.Joined)
	again()
	s.render(w, status, "releases", "", pg)
}

// chooseRelease plans sending a release of the saved search.
func (s *Server) chooseRelease(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	season, _ := strconv.Atoi(r.PostForm.Get("stagione"))
	episode, _ := strconv.Atoi(r.PostForm.Get("episodio"))
	cr := requests.ChooseRequest{By: requests.ByPerson, RequestID: id, Season: season, Episode: episode, ReleaseID: r.PostForm.Get("release"),
		Override: r.PostForm.Get("accetta") != "", Replace: r.PostForm.Get("sostituisci") != ""}
	if cr.ReleaseID == "" || season < 0 || episode < 0 {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	_, limit := s.chooseLimit()
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	started := time.Now()
	plan, err := ad.PlanChoose(ctx, cr)
	if err == nil && plan.Chosen != nil && plan.Payload != nil {
		method := "magnet"
		if len(plan.Payload.Torrent) > 0 {
			method = "torrent"
		}
		s.log.Info("release fetched for «Usa questa»", "request", id, "release", cr.ReleaseID, "indexer", plan.Chosen.Indexer,
			"method", method, "took", time.Since(started).Round(time.Millisecond))
	}
	var fe *requests.FetchError
	if errors.As(err, &fe) && r.Context().Err() == nil {
		// The file of the release was not had: the list again, with why
		// and the buttons to try it again or the next one.
		s.log.Warn("release not fetched for «Usa questa»", "request", id, "release", cr.ReleaseID, "indexer", fe.Indexer, "err", err)
		fail, ferr := s.chooseFailure(r.Context(), cr, err)
		if ferr != nil {
			s.fail(w, r, ferr)
			return
		}
		s.releasesPage(w, r, id, [2]int{season, episode}, false, fail)
		return
	}
	s.showPlan(w, r, plan, err)
}

// chooseFailure is the red notice of a release whose file «Usa questa» could
// not have: why, the same release again, and the next accepted one of the
// saved list (requests.NextAccepted), if any.
func (s *Server) chooseFailure(ctx context.Context, cr requests.ChooseRequest, err error) (*chooseFail, error) {
	found, ferr := requests.FoundWithOwn(ctx, s.opt.Store, cr.RequestID, cr.Season, cr.Episode)
	if ferr != nil {
		return nil, ferr
	}
	req, ferr := s.opt.Store.Request(ctx, cr.RequestID)
	if ferr != nil {
		return nil, ferr
	}
	if found, ferr = s.overMax(ctx, found, req); ferr != nil {
		return nil, ferr
	}
	grabs, ferr := s.opt.Store.Grabs(ctx, cr.RequestID)
	if ferr != nil {
		return nil, ferr
	}
	discarded, ferr := s.opt.Store.Discarded(ctx, cr.RequestID)
	if ferr != nil {
		return nil, ferr
	}
	taken := map[string]bool{}
	for _, g := range grabsFor(grabs, itemKey{cr.Season, cr.Episode}) {
		taken[g.ReleaseID] = true
		for _, id := range g.IDs() {
			taken[id] = true
		}
	}
	msg, _ := view.FetchMessage(err)
	fail := &chooseFail{Message: msg}
	form := func(f store.FoundRelease) releaseForm {
		return releaseForm{ReleaseID: f.ReleaseID, Title: f.Title, Indexer: f.Indexer, Accept: f.Status != store.FoundAccepted}
	}
	for _, f := range found {
		if f.ReleaseID == cr.ReleaseID {
			fail.Title, fail.Retry = f.Title, form(f)
		}
	}
	if next := requests.NextAccepted(found, cr.ReleaseID, taken, discarded); next != "" {
		for _, f := range found {
			if f.ReleaseID == next {
				nf := form(f)
				fail.Next = &nf
			}
		}
	}
	return fail, nil
}

// ---- a torrent from outside

type torrentForm struct {
	base
	ID       int64  // 0: the title has no request yet
	ViaTitle bool   // the form of a title (that may have a request): it posts to the title, which can add a season
	Kind     string // tv or movie, for the address of the form of a title
	TMDBID   int
	Name     string
	IsShow   bool
	Seasons  []int
	Hash     string
	Season   int
	Tipo     string // "nome", "stagione", "episodi" or "speciali" (season 0)
	Episodes string
	Max      string
	Back     string
	// Choices: the torrents of the engine that belong to no request, the
	// ones nearest the title first (the third way to give the torrent, only
	// for a title with no request and only with the embedded engine);
	// ChoicesFailed: the engine did not answer.
	Choices       []torrentChoice
	ChoicesFailed bool
	// Choice is the menu «Scelta» of a title with no request, as the page of
	// the title had it (app.js puts it in the link): the request is made here.
	Choice []view.ChoiceOption
}

// torrentChoice is a torrent of the engine that can be linked to a title.
type torrentChoice struct {
	Hash  string
	Label string
	Note  string
}

// titleNearness says how near the name of a torrent is to a title: 3 the same
// title (and no other year), 2 one contains the other, 1 some word in common,
// 0 nothing. Only the names are compared: no search is made.
func titleNearness(name, title string, year int) int {
	info := release.Parse(name)
	want := titles.Key(title)
	if want == "" {
		return 0
	}
	score := 0
	for _, t := range append([]string{info.Title}, info.AltTitles...) {
		k := titles.Key(t)
		switch {
		case k == "":
		case k == want:
			score = max(score, 3)
		case strings.Contains(k, want) || strings.Contains(want, k):
			score = max(score, 2)
		default:
			for _, w := range strings.Fields(strings.ToLower(t)) {
				if len(w) > 2 && strings.Contains(strings.ToLower(title), w) {
					score = max(score, 1)
				}
			}
		}
	}
	if score == 3 && year != 0 && info.Year != 0 && info.Year != year {
		score = 2
	}
	return score
}

// torrentChoices are the torrents that belong to no request, as the choice
// of the form of a title: not the ones that go away (retiring), not the ones
// that can never be linked well (invalid, in conflict); the ones whose name
// is nearest the title first, then by name.
func torrentChoices(items []view.DownloadItem, title string, year int) []torrentChoice {
	type scored struct {
		c torrentChoice
		n int
	}
	var list []scored
	for _, it := range items {
		t := it.T
		if it.RequestID != 0 || t.Role == download.RoleRetiring || t.Invalid || t.Conflict || !download.ValidHash(t.Hash) {
			continue
		}
		c := torrentChoice{Hash: t.Hash, Label: t.Name}
		if t.Checking {
			c.Note = "in controllo"
		}
		list = append(list, scored{c, titleNearness(t.Name, title, year)})
	}
	slices.SortStableFunc(list, func(a, b scored) int {
		return cmp.Or(cmp.Compare(b.n, a.n), strings.Compare(strings.ToLower(a.c.Label), strings.ToLower(b.c.Label)))
	})
	out := make([]torrentChoice, 0, len(list))
	for _, l := range list {
		out = append(out, l.c)
	}
	return out
}

func (s *Server) torrentFormPage(w http.ResponseWriter, r *http.Request, req *store.Request, kind tmdb.Kind, tmdbID int, viaTitle bool) {
	pg := torrentForm{base: base{Title: "Aggiungi un torrent", Root: root(r), Nav: "richieste"}, Kind: string(kind), TMDBID: tmdbID, IsShow: kind == tmdb.KindShow,
		Hash: strings.TrimSpace(r.URL.Query().Get("hash")), Tipo: r.URL.Query().Get("tipo"), Episodes: r.URL.Query().Get("episodi"), Max: view.BytesText(maxUpload)}
	pg.Season, _ = strconv.Atoi(r.URL.Query().Get("stagione"))
	if pg.Tipo != "stagione" && pg.Tipo != "episodi" && pg.Tipo != "speciali" {
		pg.Tipo = "nome"
	}
	ctx := r.Context()
	var titleOf store.Request // the title and year the names are compared with
	if req != nil {
		pg.ID, pg.Name, pg.Back, pg.ViaTitle = req.ID, view.NameYear(*req), backOf(*req), viaTitle
		if pg.IsShow && viaTitle {
			// Any season of the show: one that the request does not have is
			// added by the confirmation (titleTorrent).
			// TMDB not answering is not an error of the form: it offers the
			// seasons of the request, as the form of the request does.
			if sh, err := s.opt.TMDB.Show(ctx, tmdbID); err != nil {
				s.log.Warn("seasons of the show not read: the form offers those of the request", "tmdb", tmdbID, "err", err)
			} else {
				for _, ss := range sh.Seasons {
					if ss.Number > 0 {
						pg.Seasons = append(pg.Seasons, ss.Number)
					}
				}
			}
		}
		if pg.IsShow && len(pg.Seasons) == 0 {
			items, err := s.opt.Store.Items(ctx, req.ID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			for _, it := range items { // a request of episodes only has no item of the season
				if it.Season > 0 && !slices.Contains(pg.Seasons, it.Season) {
					pg.Seasons = append(pg.Seasons, it.Season)
				}
			}
		}
	} else {
		pg.Back = fmt.Sprintf("titolo/%s/%d", kind, tmdbID)
		byHand, given, err := parseChoice(r.URL.Query().Get(choiceField))
		if err != nil || !given {
			if byHand, err = s.newByHand(ctx); err != nil {
				s.fail(w, r, err)
				return
			}
		}
		pg.Choice = view.ChoiceOptions(byHand, false)
		if kind == tmdb.KindMovie {
			m, err := s.opt.TMDB.Movie(ctx, tmdbID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			pg.Name = view.NameYear(store.Request{Title: m.Title, Year: m.Year})
			titleOf = store.Request{Title: m.Title, Year: m.Year}
		} else {
			sh, err := s.opt.TMDB.Show(ctx, tmdbID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			pg.Name = view.NameYear(store.Request{Title: sh.Title, Year: sh.Year})
			titleOf = store.Request{Title: sh.Title, Year: sh.Year}
			for _, ss := range sh.Seasons {
				if ss.Number > 0 {
					pg.Seasons = append(pg.Seasons, ss.Number)
				}
			}
		}
	}
	if req == nil && s.opt.Downloads != nil {
		dctx, dcancel := context.WithTimeout(ctx, downloadsTimeout)
		items, err := s.dlSnap.get(dctx, s.opt.Downloads.Items, true)
		dcancel()
		if err != nil {
			s.log.Warn("downloads: torrent form", "err", err)
			pg.ChoicesFailed = true
		} else {
			pg.Choices = torrentChoices(items, titleOf.Title, titleOf.Year)
		}
	}
	if pg.IsShow && len(pg.Seasons) == 0 {
		s.failWith(w, r, http.StatusConflict, "La serie non ha stagioni a cui assegnare un torrent.")
		return
	}
	sort.Ints(pg.Seasons)
	s.render(w, http.StatusOK, "torrent", "", pg)
}

// requestTorrentForm is the form of a torrent for a request.
func (s *Server) requestTorrentForm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	req, err := s.opt.Store.Request(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.torrentFormPage(w, r, &req, tmdb.Kind(req.Kind), req.TMDBID, false)
}

// titleTorrentForm is the form of a torrent for a title, which may not have a request yet.
func (s *Server) titleTorrentForm(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := s.titleParams(w, r)
	if !ok {
		return
	}
	req, err := s.opt.Store.RequestByTMDB(r.Context(), string(kind), id)
	switch {
	case err == nil:
		s.torrentFormPage(w, r, &req, kind, id, true)
	case errors.Is(err, store.ErrNotFound):
		s.torrentFormPage(w, r, nil, kind, id, true)
	default:
		s.fail(w, r, err)
	}
}

func (s *Server) titleParams(w http.ResponseWriter, r *http.Request) (tmdb.Kind, int, bool) {
	kind := tmdb.Kind(r.PathValue("kind"))
	id, err := strconv.Atoi(r.PathValue("id"))
	if !kind.Valid() || err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Titolo non trovato.")
		return "", 0, false
	}
	return kind, id, true
}

// readSource turns what was typed or uploaded into the torrent to send, or
// the hash of one already in qBittorrent. Only a magnet link, an http(s)
// address or an uploaded file are accepted: a path on this machine is not.
func (s *Server) readSource(ctx context.Context, r *http.Request) (payload *indexer.Payload, hash string, err error) {
	text := strings.TrimSpace(r.FormValue("sorgente"))
	hash = strings.ToLower(strings.TrimSpace(r.FormValue("hash")))
	// «Scegli fra i torrent in Download» is a hash given by a list, not typed:
	// it counts as one more way, so exactly one is still the rule.
	chosen := strings.ToLower(strings.TrimSpace(r.FormValue("scelto")))
	var file []byte
	if r.MultipartForm != nil {
		if fhs := r.MultipartForm.File["file"]; len(fhs) > 0 && fhs[0].Size > 0 {
			if fhs[0].Size > maxUpload {
				return nil, "", &requests.UserError{Err: fmt.Errorf("il file è troppo grande (al massimo %s)", view.BytesText(maxUpload))}
			}
			f, err := fhs[0].Open()
			if err != nil {
				return nil, "", &requests.UserError{Err: errors.New("non riesco a leggere il file caricato")}
			}
			defer f.Close()
			if file, err = io.ReadAll(io.LimitReader(f, maxUpload+1)); err != nil || len(file) > maxUpload {
				return nil, "", &requests.UserError{Err: errors.New("non riesco a leggere il file caricato")}
			}
		}
	}
	given := 0
	for _, v := range []bool{text != "", hash != "", chosen != "", len(file) > 0} {
		if v {
			given++
		}
	}
	switch {
	case given == 0:
		return nil, "", &requests.UserError{Err: errors.New("indica un magnet, un indirizzo, un file .torrent o l'hash di un torrent già fra i download")}
	case given > 1:
		return nil, "", &requests.UserError{Err: errors.New("indica una sola cosa: un magnet o indirizzo, un file .torrent, oppure un hash")}
	}
	switch {
	case chosen != "":
		return nil, chosen, nil
	case hash != "":
		return nil, hash, nil
	case len(file) > 0:
		pl := indexer.Payload{Torrent: file}
		if _, err := indexer.ReadTorrent(file); err != nil {
			return nil, "", &requests.UserError{Err: errors.New("il file non è un .torrent valido")}
		}
		if _, err := pl.Hashes(); err != nil {
			return nil, "", &requests.UserError{Err: errors.New("il file non è un .torrent valido")}
		}
		return &pl, "", nil
	}
	if !strings.HasPrefix(text, "magnet:") && !strings.HasPrefix(text, "http://") && !strings.HasPrefix(text, "https://") {
		return nil, "", &requests.UserError{Err: errors.New("scrivi un magnet o un indirizzo che inizia con http:// o https://; per un file usa «File .torrent»")}
	}
	saved, err := s.savedSettings(ctx)
	if err != nil {
		// Without them the address of the solver is not known, and it must not be asked.
		return nil, "", fmt.Errorf("read the settings: %w", err)
	}
	pl, err := indexer.FetchSource(ctx, app.SourceOptions(s.opt.Config, saved), text)
	if err != nil {
		return nil, "", &requests.UserError{Err: err}
	}
	return &pl, "", nil
}

// readTarget reads what the torrent holds from the form: nil to read it from
// its name.
func readTarget(r *http.Request) (*requests.AdoptTarget, error) {
	tipo := r.FormValue("tipo")
	if tipo == "" || tipo == "nome" {
		return nil, nil
	}
	if tipo == "speciali" { // season 0: the episodes only, never the whole of it
		eps, err := requests.ParseEpisodes(r.FormValue("episodi"))
		if err != nil {
			return nil, &requests.UserError{Err: fmt.Errorf("%w: scrivi le puntate speciali come 1,2,3 oppure 1-6", err)}
		}
		return &requests.AdoptTarget{Episodes: eps, Kind: requests.TargetSpecial}, nil
	}
	season, err := strconv.Atoi(r.FormValue("stagione"))
	if err != nil || season <= 0 {
		return nil, &requests.UserError{Err: errors.New("scegli la stagione")}
	}
	switch tipo {
	case "stagione":
		return &requests.AdoptTarget{Season: season}, nil
	case "episodi":
		eps, err := requests.ParseEpisodes(r.FormValue("episodi"))
		if err != nil {
			return nil, &requests.UserError{Err: fmt.Errorf("%w: scrivi gli episodi come 1,2,3 oppure 1-6", err)}
		}
		return &requests.AdoptTarget{Season: season, Episodes: eps}, nil
	}
	return nil, &requests.UserError{Err: errors.New("scelta non valida")}
}

// parseTorrentForm reads the form of a torrent, which may carry a file.
func (s *Server) parseTorrentForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpload+1<<20)
	err := r.ParseMultipartForm(1 << 20)
	if errors.Is(err, http.ErrNotMultipart) {
		err = r.ParseForm()
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.failWith(w, r, http.StatusRequestEntityTooLarge, "Il file è troppo grande (al massimo "+view.BytesText(maxUpload)+").")
			return false
		}
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return false
	}
	return true
}

// torrentInput is what the form of a torrent says, read and checked.
type torrentInput struct {
	target  *requests.AdoptTarget
	payload *indexer.Payload
	hash    string
	replace bool
}

// readTorrentForm reads and checks the form; false after answering. It may
// fetch an address, so it is done before anything is created.
func (s *Server) readTorrentForm(w http.ResponseWriter, r *http.Request) (torrentInput, context.CancelFunc, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	tg, err := readTarget(r)
	if err != nil {
		cancel()
		s.failAdopt(w, r, err)
		return torrentInput{}, nil, false
	}
	payload, hash, err := s.readSource(ctx, r)
	if err != nil {
		cancel()
		s.failAdopt(w, r, err)
		return torrentInput{}, nil, false
	}
	return torrentInput{target: tg, payload: payload, hash: hash, replace: r.FormValue("sostituisci") != ""}, cancel, true
}

// planTorrent makes the plan of a torrent for the request reqID; addSeason
// is a season it does not have yet, which the confirmation adds (0: none).
func (s *Server) planTorrent(w http.ResponseWriter, r *http.Request, ad Adopter, reqID int64, in torrentInput, addSeason int, fromName bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	plan, err := ad.PlanAdopt(ctx, requests.AdoptRequest{By: requests.ByPerson, RequestID: reqID, Hash: in.hash, Payload: in.payload, Target: in.target, Replace: in.replace, AddSeason: addSeason, SeasonFromName: fromName})
	if s.refuseOtherEpisode(w, r, plan, err, in.target) {
		return
	}
	s.showPlan(w, r, plan, err)
}

// refuseOtherEpisode answers, and returns true, when the torrent of a plan
// made for an episode or a special says another one (the name of the file,
// or the dn of the magnet): the files would be linked to an episode they are
// not, as in «Usa questa» of «Cerca torrent». With no target (a season, a
// whole) nothing is refused here. The plan is dropped.
func (s *Server) refuseOtherEpisode(w http.ResponseWriter, r *http.Request, plan requests.AdoptPlan, err error, target *requests.AdoptTarget) bool {
	if target == nil || !(target.IsSpecial() || len(target.Episodes) > 0) || (err != nil && !errors.Is(err, requests.ErrAdoptCovered)) {
		return false // a season or a whole season is not an episode: its torrent says what it says
	}
	// As the plan has them, in order and once each, however they were written.
	asked := *target
	asked.Episodes = slices.Clone(asked.Episodes)
	slices.Sort(asked.Episodes)
	asked.Episodes = slices.Compact(asked.Episodes)
	werr := requests.CheckBrowsedPlan(plan, asked)
	if werr == nil {
		return false
	}
	s.failWith(w, r, http.StatusConflict, "Il torrent non si può usare: "+view.AdoptErrorText(werr))
	return true
}

// requestTorrent plans a torrent from outside for a request.
func (s *Server) requestTorrent(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	if !s.parseTorrentForm(w, r) {
		return
	}
	in, cancel, ok := s.readTorrentForm(w, r)
	if !ok {
		return
	}
	defer cancel()
	s.planTorrent(w, r, ad, id, in, 0, false)
}

// titleTorrent plans a torrent from outside for a title. A title with no
// request is planned as it is (the season the torrent is for, for a show):
// the request is not made when the form is sent, nor when the plan is shown,
// nor if the plan is dropped; it is made when the plan is confirmed, with
// the grab (Adopter.AdoptForTitle). A title that has a request is planned
// against it; the season the torrent is for, when the form says what the
// torrent holds and the request does not have it, is added to the request only
// by the confirmation, with the grab (the plan says so).
func (s *Server) titleTorrent(w http.ResponseWriter, r *http.Request) {
	kind, id, ok := s.titleParams(w, r)
	if !ok {
		return
	}
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	if !s.parseTorrentForm(w, r) {
		return
	}
	in, cancel, ok := s.readTorrentForm(w, r) // everything is checked before the request is made
	if !ok {
		return
	}
	defer cancel()
	ctx := r.Context()
	req, err := s.opt.Store.RequestByTMDB(ctx, string(kind), id)
	have := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	// The season is read before anything is made, so that a mistake in the
	// form makes nothing.
	var seasons []int
	// Specials of a title with no request: the request that the confirmation
	// makes has no season (PlanAdoptForTitle sees the target of specials), and
	// the season of the menu does not count.
	specialsOnly := kind == tmdb.KindShow && !have && r.FormValue("tipo") == "speciali"
	if kind == tmdb.KindShow && !specialsOnly {
		if n, err := strconv.Atoi(r.FormValue("stagione")); err == nil && n > 0 {
			seasons = []int{n}
		} else if !have {
			s.failWith(w, r, http.StatusBadRequest, "Scegli la stagione a cui assegnare il torrent.")
			return
		}
	}
	if !have {
		ref := requests.TitleRef{Kind: kind, TMDBID: id, Seasons: seasons}
		byHand, given, err := parseChoice(r.FormValue(choiceField))
		if err != nil {
			s.failWith(w, r, http.StatusBadRequest, "Scelta non valida.")
			return
		}
		if given {
			ref.ByHand = &byHand
		}
		s.planTitleTorrent(w, r, ad, ref, in)
		return
	}
	addSeason := 0
	if len(seasons) > 0 && r.FormValue("tipo") != "" && r.FormValue("tipo") != "nome" && r.FormValue("tipo") != "speciali" {
		// The season the form says is added to the request by the
		// confirmation, not now: the plan says so, and a plan dropped leaves
		// the request as it was (PlanAdopt sees whether it has the season).
		addSeason = seasons[0]
	}
	// With "from the name" (the default of the form of the orphans) the season
	// is known only when the torrent is read: the plan adds it if the request
	// lacks it (SeasonFromName).
	fromName := kind == tmdb.KindShow && (r.FormValue("tipo") == "" || r.FormValue("tipo") == "nome")
	s.planTorrent(w, r, ad, req.ID, in, addSeason, fromName)
}

// planTitleTorrent makes the plan of a torrent for a title with no request:
// nothing is stored.
func (s *Server) planTitleTorrent(w http.ResponseWriter, r *http.Request, ad Adopter, ref requests.TitleRef, in torrentInput) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	plan, err := ad.PlanAdoptForTitle(ctx, requests.AdoptTitleRequest{By: requests.ByPerson, Title: ref, Hash: in.hash, Payload: in.payload, Target: in.target})
	if s.refuseOtherEpisode(w, r, plan, err, in.target) {
		return
	}
	s.showPlan(w, r, plan, err)
}

// failedOfItem reports whether g is a failed import of the item cur.
func failedOfItem(g store.Grab, cur itemKey) bool {
	return g.State == store.GrabImportFailed && g.Season == cur.s && g.Episode == cur.e
}
