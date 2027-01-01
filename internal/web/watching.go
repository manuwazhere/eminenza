package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"slices"
	"strconv"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// watchFiles are the videos of a request the player can open. A page does
// without its buttons when they cannot be read.
func (s *Server) watchFiles(ctx context.Context, req store.Request) []view.WatchFile {
	if s.opt.Player == nil {
		return nil
	}
	files, err := s.opt.Player.Files(ctx, req)
	if err != nil {
		s.log.Warn("files to watch not read", "request", req.ID, "err", err)
	}
	return files
}

// watchButton is «Guarda» on the page of a title: a film, or the episode of a
// show to go on with (view.Continue), the first one otherwise.
type watchButton struct {
	Request int64
	Ref     string
	Code    string // S01E04; empty for a film
}

func (s *Server) watchButton(ctx context.Context, req store.Request) *watchButton {
	files := s.watchFiles(ctx, req)
	f, ok := view.FirstFile(files)
	if !ok {
		return nil
	}
	if req.Kind == string(tmdb.KindMovie) {
		return &watchButton{Request: req.ID, Ref: f.Ref}
	}
	rows, err := s.opt.Store.AllWatched(ctx)
	known, kerr := s.opt.Store.Episodes(ctx, req.ID)
	if err != nil || kerr != nil {
		s.log.Warn("what was watched not read", "request", req.ID, "err", err, "episodes", kerr)
	} else if w, ok := view.Continue(watchedOf(rows, req), files, known); ok {
		f = w.File
	}
	return &watchButton{Request: req.ID, Ref: f.Ref, Code: view.ItemName(f.Season, f.First, req.Kind)}
}

// watchWait stands where the row or «Guarda» will be while the player gets ready:
// it asks for it again by itself, a little later each time, as many times as
// watchWaits has and no more. Then it is as if there was nothing to watch.
type watchWait struct {
	ID    string // of the element
	Href  string // what it asks for
	Delay int    // in seconds
}

var watchWaits = []int{2, 3, 5, 10, 20, 40}

// watchWaitFor is the wait number n (from 0); nil when the player is ready, or
// does not work, and when it was asked for often enough.
func (s *Server) watchWaitFor(id, href string, n int) *watchWait {
	if s.opt.Player == nil || n < 0 || n >= len(watchWaits) || !s.opt.Player.Status().Searching {
		return nil
	}
	return &watchWait{ID: id, Href: href + "?giro=" + strconv.Itoa(n+1), Delay: watchWaits[n]}
}

// watchTurn is which of these requests r is; 0 when it is none.
func watchTurn(r *http.Request) int {
	n, err := strconv.Atoi(r.FormValue("giro"))
	if err != nil {
		return 0
	}
	return max(n, 0)
}

func (s *Server) homeWait(n int) *watchWait { return s.watchWaitFor("continua", "home/continua", n) }

func (s *Server) titleWait(req store.Request, n int) *watchWait {
	return s.watchWaitFor("guarda", fmt.Sprintf("richieste/%d/guarda", req.ID), n)
}

func watchedOf(rows []store.Watched, req store.Request) []store.Watched {
	var out []store.Watched
	for _, w := range rows {
		if w.Kind == req.Kind && w.TMDBID == req.TMDBID {
			out = append(out, w)
		}
	}
	return out
}

// watchCard is a title of «Continua a guardare».
type watchCard struct {
	card
	Ref     string
	Words   string
	Percent int // 0: no bar
}

// watchRow is the whole row. State says what is written in it: the page sends it
// back, and has no answer to put in when it is the same.
type watchRow []watchCard

func (r watchRow) State() string {
	h := fnv.New64a()
	for _, c := range r {
		fmt.Fprintf(h, "%q %d %q %q %q %q %d\n", c.Kind, c.ID, c.Title, c.Poster, c.Ref, c.Words, c.Percent)
	}
	return strconv.FormatUint(h.Sum64(), 36)
}

// continuing are the titles to go on with, the last watched first. Only from
// the database and the disk: TMDB is not asked anything. The home does without
// the row when it cannot be read.
func (s *Server) continuing(ctx context.Context) watchRow {
	if s.opt.Player == nil {
		return nil
	}
	rows, err := s.opt.Store.AllWatched(ctx)
	if err != nil || len(rows) == 0 {
		if err != nil {
			s.log.Warn("what was watched not read", "err", err)
		}
		return nil
	}
	reqs, err := s.opt.Store.Requests(ctx)
	if err != nil {
		s.log.Warn("requests of what was watched not read", "err", err)
		return nil
	}
	type title struct {
		req  store.Request
		rows []store.Watched
		last int64
	}
	var titles []title
	for _, req := range reqs {
		if of := watchedOf(rows, req); len(of) > 0 {
			t := title{req: req, rows: of}
			for _, w := range of {
				t.last = max(t.last, w.WatchedAt.Unix())
			}
			titles = append(titles, t)
		}
	}
	slices.SortStableFunc(titles, func(a, b title) int { return cmp.Compare(b.last, a.last) })
	var out watchRow
	for _, t := range titles {
		if len(out) == rowLength {
			break
		}
		w, ok := s.goesOn(ctx, t.req, t.rows)
		if !ok || w.Hidden {
			continue
		}
		out = append(out, watchCard{card: card{Kind: tmdb.Kind(t.req.Kind), ID: t.req.TMDBID, Title: t.req.Title, Poster: t.req.PosterPath},
			Ref: w.File.Ref, Words: w.Words(t.req.Kind), Percent: w.Percent()})
	}
	return out
}

// goesOn is what a title goes on with, by the rows of what was watched of it.
func (s *Server) goesOn(ctx context.Context, req store.Request, rows []store.Watched) (w view.ToWatch, ok bool) {
	files := s.watchFiles(ctx, req)
	if len(files) == 0 {
		return w, false
	}
	known, err := s.opt.Store.Episodes(ctx, req.ID)
	if err != nil {
		s.log.Warn("episodes of what was watched not read", "request", req.ID, "err", err)
		return w, false
	}
	return view.Continue(rows, files, known)
}

// nothingLeft is the answer to the ▶ of a page of before.
const nothingLeft = "Qui non c'è più niente da continuare: la puntata dopo non è in libreria, o il file non c'è più."

// homeContinueNow is what the ▶ of a title opens, at the moment of the click.
func (s *Server) homeContinueNow(w http.ResponseWriter, r *http.Request) {
	var a struct {
		Ref  string `json:"ref"`
		Text string `json:"text"`
	}
	id, _ := strconv.Atoi(r.FormValue("id"))
	req, err := s.opt.Store.RequestByTMDB(r.Context(), r.FormValue("tipo"), id)
	var rows []store.Watched
	if err == nil {
		rows, err = s.opt.Store.AllWatched(r.Context())
	}
	code := http.StatusOK
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Error("what to go on with not read", "err", err)
		code, a.Text = http.StatusInternalServerError, "Non riesco a leggere da dove continuare."
	} else if on, ok := s.goesOn(r.Context(), req, watchedOf(rows, req)); err == nil && ok {
		a.Ref = on.File.Ref
	} else {
		a.Text = nothingLeft
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(a)
}

// homeContinue is the row alone: the page asks for it when a film is closed, and
// while it is seen; no content when it has it already.
func (s *Server) homeContinue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if n := watchTurn(r); n > 0 {
		if wait := s.homeWait(n); wait != nil {
			s.render(w, http.StatusOK, "rows", "watchwait", wait)
			return
		}
	}
	row := s.continuing(r.Context())
	if r.Method == http.MethodGet && r.FormValue("stato") == row.State() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.render(w, http.StatusOK, "rows", "continue", row)
}

// homeContinueHide is the × of a title of the row.
func (s *Server) homeContinueHide(w http.ResponseWriter, r *http.Request) {
	kind := tmdb.Kind(r.PostFormValue("tipo"))
	id, err := strconv.Atoi(r.PostFormValue("id"))
	if !kind.Valid() || err != nil || id <= 0 {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	if err := s.opt.Store.HideWatched(r.Context(), string(kind), id, s.opt.Now()); err != nil {
		s.fail(w, r, err)
		return
	}
	if isHTMX(r) {
		s.homeContinue(w, r)
		return
	}
	redirect(w, r, "./")
}

// requestWatch is «Guarda» of the page of a title alone, asked for when a film
// is closed: the episode may be another one. Empty takes the button away.
func (s *Server) requestWatch(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w, r)
		return
	}
	req, err := s.opt.Store.Request(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if n := watchTurn(r); n > 0 {
		if wait := s.titleWait(req, n); wait != nil {
			s.render(w, http.StatusOK, "title", "watchwait", wait)
			return
		}
	}
	b := s.watchButton(r.Context(), req)
	if b != nil && r.FormValue("stato") == b.Ref {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.render(w, http.StatusOK, "title", "watchbutton", b)
}
