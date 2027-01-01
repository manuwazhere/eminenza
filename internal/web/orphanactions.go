package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/find"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// orphanActor is what the page of the orphans asks to remove an orphan of
// the requests. Found by a type assertion on the Adopter, as
// orphanLister.
type orphanActor interface {
	PlanOrphanRemove(ctx context.Context, hash string, withFiles bool, below requests.BelowMinimum) (requests.OrphanRemovePlan, error)
	RemoveOrphan(ctx context.Context, confirmed requests.OrphanRemovePlan) (requests.OrphanOutcome, error)
}

var _ orphanActor = (*requests.Service)(nil)

// orphanActTimeout bounds an action on an orphan: the downloader answers
// in a moment, a removal with files may take a few seconds.
const orphanActTimeout = 30 * time.Second

type orphanRemovePage struct {
	base
	Hash   string
	Name   string
	Plan   view.OrphanRemoveText
	Files  bool // "torrent and files" chosen
	Now    bool // below the minimum: removed now chosen
	Notice string
	Done   bool
	Failed bool
	Result []string
}

// orphanLinkPage is the first step of linking a torrent that no request has
// to a title: a search of titles, the one the name says already done. A title
// leads to the form of the torrent of that title with the hash in it, so the
// plan and the confirmation are those of any torrent linked to a title; the
// request of a title that has none is made only by the confirmation.
type orphanLinkPage struct {
	base
	Hash, Name string
	Q          string
	Results    []orphanTitle
	Searched   bool
	Failed     bool
}

type orphanTitle struct {
	Kind   tmdb.Kind
	Title  string
	Year   int
	Poster string
	Href   string
}

func (s *Server) orphanLink(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	if c == nil {
		s.notFound(w, r)
		return
	}
	if _, ok := s.adopter(w, r); !ok {
		return
	}
	hash := strings.ToLower(strings.TrimSpace(r.PathValue("hash")))
	if !download.ValidHash(hash) {
		s.failWith(w, r, http.StatusBadRequest, "Hash non valido.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), downloadsTimeout)
	defer cancel()
	items, err := s.dlSnap.get(ctx, c.Items, true)
	if err != nil {
		s.log.Warn("orphans: link", "err", err)
		s.failWith(w, r, http.StatusServiceUnavailable, "Il motore non ha risposto.")
		return
	}
	i := slices.IndexFunc(items, func(it view.DownloadItem) bool { return it.T.Has(hash) })
	if i < 0 {
		s.forgetOrphans()
		s.failWith(w, r, http.StatusNotFound, "Questo torrent non c'è più.")
		return
	}
	it := items[i]
	switch {
	case it.RequestID != 0:
		s.forgetOrphans()
		s.failWith(w, r, http.StatusConflict, "Il torrent è già di una richiesta: niente da collegare.")
		return
	case it.T.Role == download.RoleRetiring:
		s.failWith(w, r, http.StatusConflict, "È in semina fino al minimo, poi si toglie da solo: non si collega.")
		return
	case it.T.Invalid || it.T.Conflict:
		s.failWith(w, r, http.StatusConflict, "Questo torrent non si può collegare: si può solo rimuovere.")
		return
	}
	pg := orphanLinkPage{base: base{Title: "Collega a un titolo", Root: root(r), Nav: "orfani"}, Hash: it.T.Hash, Name: it.T.Name}
	if q, ok := r.URL.Query()["q"]; ok {
		pg.Q = strings.TrimSpace(strings.Join(q, " "))
	} else if info := release.Parse(it.T.Name); info.Title != "" {
		// What the name says, with its year: a first search that the person
		// can change.
		pg.Q = info.Title
		if info.Year > 0 {
			pg.Q += fmt.Sprintf(" %d", info.Year)
		}
	}
	if len([]rune(pg.Q)) >= 2 {
		pg.Searched = true
		f := searchForm{Raw: pg.Q, Query: find.Query{Text: pg.Q, Order: find.OrderRelevance}}
		if text, year := find.SplitYear(pg.Q, s.opt.Now()); year > 0 {
			f.Query.Text, f.Query.Year, f.Inferred = text, year, year
		}
		res, err := s.runSearch(r.Context(), &f, 1, suggestions)
		if err != nil {
			s.log.Warn("orphans: title search", "err", err)
			pg.Failed = true
		}
		for _, x := range res.Items {
			pg.Results = append(pg.Results, orphanTitle{Kind: x.Kind, Title: x.Title, Year: x.Year, Poster: x.PosterPath,
				Href: fmt.Sprintf("titolo/%s/%d/torrent?%s", x.Kind, x.ID, url.Values{"hash": {it.T.Hash}}.Encode())})
		}
	}
	s.render(w, http.StatusOK, "orphanlink", "", pg)
}

func (s *Server) orphanActor(w http.ResponseWriter, r *http.Request) (orphanActor, bool) {
	a, ok := s.opt.Adopter.(orphanActor)
	if !ok {
		s.failWith(w, r, http.StatusServiceUnavailable, download.LabelCap(s.opt.Torrents)+" non è configurato: non posso togliere torrent.")
		return nil, false
	}
	return a, true
}

func belowOf(now bool) requests.BelowMinimum {
	if now {
		return requests.RemoveNow
	}
	return requests.RetireInBackground
}

// orphanRemovePlan shows the plan of the removal of an orphan, with the
// choices (the files, and below the minimum ratio seeding to it or going
// now) given by the address: a choice changed is a plan made again.
func (s *Server) orphanRemovePlan(w http.ResponseWriter, r *http.Request) {
	a, ok := s.orphanActor(w, r)
	if !ok {
		return
	}
	hash := r.PathValue("hash")
	q := r.URL.Query()
	files, now := q.Get("file") == "si", nowChosen(q.Get("sotto"))
	_, chosen := q["file"]
	s.orphanPlanPage(w, r, a, hash, files, !chosen, now, http.StatusOK, "")
}

func (s *Server) renderOrphanPlan(w http.ResponseWriter, r *http.Request, a orphanActor, hash string, files, now bool, status int, notice string) {
	s.orphanPlanPage(w, r, a, hash, files, false, now, status, notice)
}

// orphanPlanPage makes and shows the plan. With byDefault (no choice of the
// files in the address) a torrent not complete, and not being checked, is
// planned with its files (message 416, K5): a download half done is rarely
// worth keeping. The plan shown is the one confirmed.
func (s *Server) orphanPlanPage(w http.ResponseWriter, r *http.Request, a orphanActor, hash string, files, byDefault, now bool, status int, notice string) {
	ctx, cancel := context.WithTimeout(r.Context(), orphanActTimeout)
	defer cancel()
	plan, err := a.PlanOrphanRemove(ctx, hash, files, belowOf(now))
	if err == nil && byDefault && !files && !plan.Seed.Complete && !plan.Seed.Checking {
		files = true
		plan, err = a.PlanOrphanRemove(ctx, hash, files, belowOf(now))
	}
	if err != nil {
		s.failOrphan(w, r, err)
		return
	}
	s.render(w, status, "orphanremove", "", orphanRemovePage{base: base{Title: "Rimuovi un orfano", Root: root(r), Nav: "orfani"},
		Hash: plan.Hash, Name: plan.Name, Plan: view.OrphanRemovePlanText(plan), Files: files, Now: now, Notice: notice})
}

// agree reports whether the values sent for one field are all the same.
func agree(values []string) bool {
	return !slices.ContainsFunc(values, func(v string) bool { return v != values[0] })
}

// orphanRemove carries out the plan confirmed, if it is still the plan of
// now and the torrent still an orphan.
func (s *Server) orphanRemove(w http.ResponseWriter, r *http.Request) {
	a, ok := s.orphanActor(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	hash := r.PathValue("hash")
	files, now := r.PostForm.Get("file") == "si", nowChosen(r.PostForm.Get("sotto"))
	// The page sends the choices in sight and, after them, those of the plan
	// it shows: a plan the user has not seen is never carried out.
	if !agree(r.PostForm["file"]) || !agree(r.PostForm["sotto"]) {
		s.renderOrphanPlan(w, r, a, hash, files, now, http.StatusConflict, "Hai cambiato una scelta: niente è stato tolto. Questo è il piano di adesso: controllalo e conferma.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), orphanActTimeout)
	defer cancel()
	plan, err := a.PlanOrphanRemove(ctx, hash, files, belowOf(now))
	if err != nil {
		s.failOrphan(w, r, err)
		return
	}
	if view.OrphanRemovePlanText(plan).Hash != r.PostForm.Get("piano") {
		s.renderOrphanPlan(w, r, a, hash, files, now, http.StatusConflict, "Nel frattempo qualcosa è cambiato: niente è stato tolto. Ecco il piano di adesso.")
		return
	}
	out, err := a.RemoveOrphan(ctx, plan)
	if errors.Is(err, requests.ErrTorrentChecking) {
		s.renderOrphanPlan(w, r, a, hash, files, now, http.StatusConflict, "Il torrent è in controllo: non si sa ancora se è completo, quindi niente è stato tolto. Riprova a controllo finito.")
		return
	}
	if errors.Is(err, requests.ErrOrphanChanged) {
		s.renderOrphanPlan(w, r, a, hash, files, now, http.StatusConflict, "Nel frattempo qualcosa è cambiato: niente è stato tolto. Ecco il piano di adesso.")
		return
	}
	if err != nil {
		s.failOrphan(w, r, err)
		return
	}
	s.forgetOrphans()
	var line string
	switch {
	case out.Retired:
		line = fmt.Sprintf("«%s»: resta a seminare fino al minimo di rapporto, poi il motore lo toglie con i file", plan.Name)
	case out.FilesDeleted:
		line = fmt.Sprintf("«%s»: tolto con i file", plan.Name)
	case files:
		line = fmt.Sprintf("«%s»: tolto, i file restano: %s", plan.Name, out.FilesWhy)
	default:
		line = fmt.Sprintf("«%s»: tolto, i file restano", plan.Name)
	}
	s.log.Info("orphans: removed", "hash", plan.Hash, "name", plan.Name, "retired", out.Retired, "files_deleted", out.FilesDeleted)
	s.render(w, http.StatusOK, "orphanremove", "", orphanRemovePage{base: base{Title: "Orfano tolto", Root: root(r), Nav: "orfani"},
		Hash: plan.Hash, Name: plan.Name, Done: true, Result: []string{line}})
}

// failOrphan answers an error of an action on an orphan: the ones that say
// what is wrong as they are (409 for a torrent linked meanwhile), the
// others with a generic message.
func (s *Server) failOrphan(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, download.ErrNoTorrent), errors.Is(err, download.ErrNotOurs):
		s.forgetOrphans()
		s.failWith(w, r, http.StatusNotFound, "Il torrent non è più fra gli orfani: è già stato tolto, o collegato a una richiesta.")
	case errors.Is(err, requests.ErrNotOrphan):
		s.forgetOrphans()
		s.failWith(w, r, http.StatusConflict, err.Error())
	case requests.IsUserError(err):
		s.failWith(w, r, http.StatusBadRequest, err.Error())
	default:
		s.log.Warn("orphans: action", "err", err)
		msg, _ := userMessage(err)
		s.failWith(w, r, http.StatusBadGateway, "Non è stato possibile: "+msg)
	}
}

// forgetOrphans makes the list of the orphans and their count be read again.
func (s *Server) forgetOrphans() {
	s.orph.mu.Lock()
	s.orph.data = nil
	s.orph.gen++
	s.orph.mu.Unlock()
	s.orphN.mu.Lock()
	s.orphN.at = time.Time{}
	s.orphN.mu.Unlock()
}
