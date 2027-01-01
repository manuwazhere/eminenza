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

// FailedResolver offers the ways out of a failed import (message 389, G1-4):
// *requests.Service.
type FailedResolver interface {
	ChoicesFailed(ctx context.Context, requestID, grabID int64) (requests.FailedChoices, error)
	PlanFailed(ctx context.Context, requestID, grabID int64, action requests.FailedAction) (requests.FailedPlan, error)
	DoFailed(ctx context.Context, confirmed requests.FailedPlan) (requests.FailedResult, error)
}

// failedResolver is Options.Failed, or the Adopter when it is one too; nil
// when there is none.
func (s *Server) failedResolver() FailedResolver {
	if s.opt.Failed != nil {
		return s.opt.Failed
	}
	if f, ok := s.opt.Adopter.(FailedResolver); ok {
		return f
	}
	return nil
}

// failedPage is the page of a way out of a failed import: its plan to
// confirm, and what was done.
type failedPage struct {
	base
	ID     int64
	Name   string
	Stage  string // "piano" or "fatto"
	Plan   view.PlanText
	Button string // the label of the confirmation; empty: nothing to confirm
	Danger bool
	Token  string
	// Confirm is where the confirmation goes, under richieste/{id}/.
	Confirm string
	Notice  string
	Lines   []string
	List    string
	Back    string
	// Return is where «Indietro» of the plan leads: the page it was opened
	// from (returnTo), carried by the confirmation for a plan shown again.
	Return string
}

// failFailed answers an error of a plan or of its confirmation.
func (s *Server) failFailed(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, requests.ErrNotFailed), errors.Is(err, requests.ErrFailedChanged), errors.Is(err, requests.ErrFailedInLibrary),
		errors.Is(err, requests.ErrFailedSwap), errors.Is(err, requests.ErrTorrentChecking), errors.Is(err, requests.ErrCancelBusy),
		errors.Is(err, requests.ErrReplacementChanged), errors.Is(err, requests.ErrSeriesChanged), errors.Is(err, requests.ErrChooseGone):
		s.failWith(w, r, http.StatusConflict, view.FailedErrorText(err))
	case errors.Is(err, requests.ErrFailedAction), requests.IsUserError(err):
		s.failWith(w, r, http.StatusBadRequest, view.FailedErrorText(err))
	default:
		s.fail(w, r, err)
	}
}

// failedService is the service of the ways out; nil after answering.
func (s *Server) failedService(w http.ResponseWriter, r *http.Request) FailedResolver {
	f := s.failedResolver()
	if f == nil {
		s.failWith(w, r, http.StatusServiceUnavailable, "Il client dei download non è configurato: non posso fare niente per questo download.")
	}
	return f
}

// resolvePage is the page «Risolvi…» of a failed import: the ways out, each
// explained, each a button towards its plan.
type resolvePage struct {
	base
	ID    int64
	Grab  int64
	Name  string
	Title string // the title of the release
	Note  string // why the import failed
	Ways  []view.ResolveWay
	List  string
	Back  string
	Self  string // the address of this page, where «Indietro» of a way leads
}

// failedChoices is «Risolvi…» on the row of a failed import: the page of its
// ways out. Nothing is changed by it.
func (s *Server) failedChoices(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	f := s.failedService(w, r)
	if f == nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	// From the form of the row, or from the address of the page itself
	// (GET), where «Indietro» of a plan leads back.
	grabID, err := strconv.ParseInt(r.Form.Get("grab"), 10, 64)
	if err != nil || grabID <= 0 {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ch, err := f.ChoicesFailed(ctx, id, grabID)
	if err != nil {
		s.failFailed(w, r, err)
		return
	}
	req, g := ch.Request, ch.Grab
	list := itemListPath(req.ID, g.Season, g.Episode)
	pg := resolvePage{base: base{Title: "Risolvi l'import", Root: root(r), Nav: "richieste"}, ID: req.ID, Grab: g.ID, Name: view.NameYear(req),
		Title: g.Title, Note: g.Note, List: list, Back: backOf(req), Self: resolvePath(req.ID, g.ID)}
	pg.Ways = view.ResolveWays(ch)
	if isHTMX(r) {
		w.Header().Set("HX-Push-Url", list)
	}
	s.render(w, http.StatusOK, "resolve", "", pg)
}

// failedPlan is one of the buttons of a failed import in the list of the
// releases: it shows the plan, kept on the server for its confirmation.
// Nothing is changed by it.
func (s *Server) failedPlan(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	f := s.failedService(w, r)
	if f == nil {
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
	plan, err := f.PlanFailed(ctx, id, grabID, requests.FailedAction(r.PostForm.Get("azione")))
	if err != nil {
		s.failFailed(w, r, err)
		return
	}
	s.showFailedPlan(w, r, plan, "", http.StatusOK)
}

// showFailedPlan keeps the plan and shows it.
func (s *Server) showFailedPlan(w http.ResponseWriter, r *http.Request, plan requests.FailedPlan, notice string, status int) {
	req := plan.Request
	list := itemListPath(req.ID, plan.Grab.Season, plan.Grab.Episode)
	pg := failedPage{base: base{Title: view.FailedTitle(plan.Action), Root: root(r), Nav: "richieste"}, ID: req.ID, Name: view.NameYear(req),
		Stage: "piano", Plan: view.FailedPlanText(plan), Confirm: "import/conferma", Notice: notice, List: list, Back: backOf(req),
		Return: returnTo(r, list)}
	pg.Button, pg.Danger = view.FailedButton(plan)
	if pg.Button != "" {
		token, err := s.cancels.keep(pending{reqID: req.ID, failed: &plan})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		pg.Token = token
	}
	if isHTMX(r) {
		w.Header().Set("HX-Push-Url", list)
	}
	s.render(w, status, "failed", "", pg)
}

// failedConfirm carries out a plan that was shown, once. The service makes
// it again and does nothing if it differs: then the new plan is shown.
func (s *Server) failedConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	f := s.failedService(w, r)
	if f == nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p, ok := s.cancels.take(r.PostForm.Get("piano"))
	if !ok || p.failed == nil || p.reqID != id {
		s.failWith(w, r, http.StatusGone, "Il piano è scaduto o è già stato usato: ricomincia dall'elenco delle release.")
		return
	}
	plan := *p.failed
	plan.By = requests.ByPerson
	// A closed tab must not stop it halfway: the torrent may be gone already.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 90*time.Second)
	defer cancel()
	res, err := f.DoFailed(ctx, plan)
	if errors.Is(err, requests.ErrFailedChanged) {
		again, perr := f.PlanFailed(ctx, id, plan.Grab.ID, plan.Action)
		if perr != nil {
			s.failFailed(w, r, perr)
			return
		}
		s.showFailedPlan(w, r, again, "Nel frattempo qualcosa è cambiato: niente è stato fatto, ecco il piano aggiornato. Controllalo e conferma di nuovo.", http.StatusConflict)
		return
	}
	if err != nil {
		s.log.Warn("way out of a failed import failed", "request", id, "grab", plan.Grab.ID, "action", plan.Action, "err", err)
		s.failFailed(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "failed", "", failedPage{base: base{Title: view.FailedTitle(plan.Action), Root: root(r), Nav: "richieste"}, ID: id,
		Name: view.NameYear(plan.Request), Stage: "fatto", Lines: append(res.Lines, view.ReplacedOutcomeLines(res.Replaced)...),
		List: itemListPath(id, plan.Grab.Season, plan.Grab.Episode), Back: backOf(plan.Request)})
}
