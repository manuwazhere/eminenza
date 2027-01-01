package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/view"
)

// SeriesTaker is «Prendi la serie completa» from the list of the releases
// (deviation 13): *requests.Service.
type SeriesTaker interface {
	PlanSeries(ctx context.Context, sr requests.SeriesRequest) (requests.SeriesPlan, error)
	TakeSeries(ctx context.Context, confirmed requests.SeriesPlan) (requests.SeriesResult, error)
}

// seriesTaker is the Adopter when it is one; nil after answering.
func (s *Server) seriesTaker(w http.ResponseWriter, r *http.Request) SeriesTaker {
	if t, ok := s.opt.Adopter.(SeriesTaker); ok {
		return t
	}
	s.failWith(w, r, http.StatusServiceUnavailable, "Il client dei download non è configurato: non posso prendere la serie completa.")
	return nil
}

// seriesPlan is «Prendi la serie completa» on a release of the list: it
// shows the plan, kept on the server for its confirmation. Nothing is
// changed by it.
func (s *Server) seriesPlan(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	t := s.seriesTaker(w, r)
	if t == nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	season, _ := strconv.Atoi(r.PostForm.Get("stagione"))
	episode, _ := strconv.Atoi(r.PostForm.Get("episodio"))
	sr := requests.SeriesRequest{By: requests.ByPerson, RequestID: id, Season: season, Episode: episode, ReleaseID: r.PostForm.Get("release")}
	if sr.ReleaseID == "" || season < 0 || episode < 0 {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	_, limit := s.chooseLimit()
	ctx, cancel := context.WithTimeout(r.Context(), limit)
	defer cancel()
	plan, err := t.PlanSeries(ctx, sr)
	if err != nil {
		s.failSeries(w, r, err)
		return
	}
	s.showSeriesPlan(w, r, plan, "", http.StatusOK)
}

// failSeries answers an error of a plan of «Prendi la serie completa» or of
// its confirmation.
func (s *Server) failSeries(w http.ResponseWriter, r *http.Request, err error) {
	if msg, ok := view.FetchMessage(err); ok {
		s.failWith(w, r, http.StatusBadGateway, msg)
		return
	}
	if errors.Is(err, requests.ErrNoIndexer) {
		s.failWith(w, r, http.StatusServiceUnavailable, view.FailedErrorText(err))
		return
	}
	s.failFailed(w, r, err)
}

// showSeriesPlan keeps the plan and shows it.
func (s *Server) showSeriesPlan(w http.ResponseWriter, r *http.Request, plan requests.SeriesPlan, notice string, status int) {
	req := plan.Request
	list := itemListPath(req.ID, plan.Season, plan.Episode)
	pg := failedPage{base: base{Title: view.SeriesTitle, Root: root(r), Nav: "richieste"}, ID: req.ID, Name: view.NameYear(req),
		Stage: "piano", Plan: view.SeriesPlanText(plan), Confirm: "release/serie/conferma", Notice: notice, List: list, Back: backOf(req),
		Return: returnTo(r, list)}
	if plan.Problem == "" {
		token, err := s.cancels.keep(pending{reqID: req.ID, series: &plan})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		pg.Button, pg.Token = view.SeriesLabel, token
	}
	if isHTMX(r) {
		w.Header().Set("HX-Push-Url", list)
	}
	s.render(w, status, "failed", "", pg)
}

// seriesConfirm carries out a plan that was shown, once. The service makes
// it again and does nothing if it differs: then the new plan is shown.
func (s *Server) seriesConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	t := s.seriesTaker(w, r)
	if t == nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p, ok := s.cancels.take(r.PostForm.Get("piano"))
	if !ok || p.series == nil || p.reqID != id {
		s.failWith(w, r, http.StatusGone, "Il piano è scaduto o è già stato usato: ricomincia dall'elenco delle release.")
		return
	}
	plan := *p.series
	// A closed tab must not stop it halfway: the torrent may be sent already.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	res, err := t.TakeSeries(ctx, plan)
	if errors.Is(err, requests.ErrSeriesChanged) {
		again, perr := t.PlanSeries(ctx, plan.SeriesRequest)
		if perr != nil {
			s.failSeries(w, r, perr)
			return
		}
		s.showSeriesPlan(w, r, again, "Nel frattempo qualcosa è cambiato: niente è stato fatto, ecco il piano aggiornato. Controllalo e conferma di nuovo.", http.StatusConflict)
		return
	}
	if err != nil {
		s.log.Warn("series pack not taken", "request", id, "release", plan.ReleaseID, "err", err)
		s.failSeries(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "failed", "", failedPage{base: base{Title: view.SeriesTitle, Root: root(r), Nav: "richieste"}, ID: id,
		Name: view.NameYear(plan.Request), Stage: "fatto", Lines: append(res.Lines, view.ReplacedOutcomeLines(res.Replaced)...),
		List: itemListPath(id, plan.Season, plan.Episode), Back: backOf(plan.Request)})
}
