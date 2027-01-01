package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/view"
)

// «Riscarica quello che manca» (message 691, B): the plan, its confirmation and
// what is going on, in one page that works without scripts. What is done is of
// requests/refill.go. While the data of a copy wait for «Riprendi», the same
// button says to go on too (backup.Service.ResumeAnd), and the program starts
// again.

const (
	refillPath = "impostazioni/copia/file"
	// lookWait is how long the files are looked at, before the page says that
	// nobody answers.
	lookWait = 30 * time.Second
)

var errFilesBusy = errors.New("the files of the library: no answer in time")

// atFiles runs f, which looks at the disks, one at a time and not beyond
// s.lookWait. A disk that hangs cannot be interrupted: f is left behind with its
// context ended, so that it starts nothing later, and until it is back nobody
// else is sent there.
func atFiles[T any](s *Server, ctx context.Context, f func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, s.lookWait)
	defer cancel()
	var zero T
	select {
	case s.looking <- struct{}{}:
	case <-ctx.Done():
		return zero, errFilesBusy
	}
	type answer struct {
		v   T
		err error
	}
	c := make(chan answer, 1)
	go func() {
		defer func() { <-s.looking }()
		v, err := f(ctx)
		c <- answer{v, err}
	}()
	late := func(a answer) (T, error) {
		if errors.Is(a.err, context.DeadlineExceeded) || errors.Is(a.err, backup.ErrStuck) {
			a.err = errFilesBusy
		}
		return a.v, a.err
	}
	select {
	case a := <-c:
		return late(a)
	case <-ctx.Done():
	}
	select { // it may just have ended
	case a := <-c:
		return late(a)
	case <-time.After(200 * time.Millisecond):
		return zero, errFilesBusy
	}
}

func refillError(err error) string {
	if errors.Is(err, errFilesBusy) {
		return "Nessuna risposta in tempo: di solito è un disco bloccato, o che si sta svegliando. Niente è partito: riprova fra poco."
	}
	return "Non si riesce a guardare i file (vedi il log). Niente è partito."
}

type refillData struct {
	base
	Notice  string
	Stuck   string // the files could not be looked at
	Started bool   // comes from the confirmation
	Waiting bool   // the data of a copy wait for «Riprendi»
	Missing int    // the files missing by the count of «Riprendi»
	Halted  bool   // after «Riprendi», with a restart still to be done by hand
	Plan    view.Refill
}

// Button is what the confirmation is called.
func (d refillData) Button() string {
	switch {
	case d.Waiting && (d.Plan.Download || !d.Plan.Do):
		return "Riprendi e riscarica quello che manca"
	case d.Waiting:
		return "Riprendi e rimetti in libreria"
	case d.Plan.Download:
		return "Riscarica quello che manca"
	}
	return "Rimetti in libreria"
}

// Confirm reports whether there is something to confirm. With the data of a copy
// that wait, what was confirmed by a start that ended halfway is enough.
func (d refillData) Confirm() bool {
	return d.Plan.Blocked == "" && (d.Plan.Do || d.Waiting && len(d.Plan.Going) > 0)
}

func (s *Server) refillRoutes(mux *http.ServeMux) {
	if s.opt.Refill == nil {
		return
	}
	mux.HandleFunc("GET /"+refillPath, func(w http.ResponseWriter, r *http.Request) { s.showRefill(w, r, http.StatusOK, "") })
	mux.HandleFunc("POST /"+refillPath, s.refillDo)
}

// showRefill is the plan of now. It changes nothing.
func (s *Server) showRefill(w http.ResponseWriter, r *http.Request, status int, notice string) {
	if s.restarting.going() {
		s.toRestartWaitFor(w, r, backToFiles)
		return
	}
	type look struct {
		p requests.RefillPlan
		w backup.Waits
	}
	l, err := atFiles(s, r.Context(), func(ctx context.Context) (l look, err error) {
		if s.opt.Restored {
			if l.w, err = s.opt.Backup.Waits(ctx); err != nil {
				return l, err
			}
		}
		l.p, err = s.opt.Refill.PlanRefill(ctx)
		return l, err
	})
	d := refillData{Notice: notice, Started: r.URL.Query().Has("avviato")}
	if err != nil {
		s.log.Warn("missing files: no plan", "err", err)
		d.Notice, d.Stuck = "", refillError(err)
		if status == http.StatusOK || errors.Is(err, errFilesBusy) {
			status = http.StatusServiceUnavailable
		}
	} else {
		d.Plan, d.Waiting, d.Missing = view.RefillOf(l.p), l.w.Waiting, l.w.Missing
		d.Halted = s.opt.Restored && !l.w.Waiting
	}
	s.renderRefill(w, r, status, d)
}

func (s *Server) renderRefill(w http.ResponseWriter, r *http.Request, status int, d refillData) {
	w.Header().Set("Cache-Control", "no-store")
	d.base = base{Title: "I file della libreria", Root: root(r), Nav: "copia"}
	s.render(w, status, "refill", "", d)
}

// refillDo is the confirmation of the plan that was shown. Once it is taken it
// goes on to its end even when the browser goes away.
func (s *Server) refillDo(w http.ResponseWriter, r *http.Request) {
	token, sure := r.PostFormValue("piano"), r.PostFormValue("sicuro") == "si"
	if token == "" {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	missing, err := strconv.Atoi(r.PostFormValue("mancano"))
	if err != nil {
		missing = -1 // of a page from before a restore: it does not count
	}
	resumed, err := atFiles(s, s.ctx, func(ctx context.Context) (resumed bool, _ error) {
		if s.restarting.going() { // pressed twice
			return true, nil
		}
		asked := false
		start := func(ctx context.Context) error {
			asked = true
			p, err := s.opt.Refill.StartRefill(ctx, token, sure)
			if (errors.Is(err, requests.ErrRefillChanged) || errors.Is(err, requests.ErrRefillNothing)) && p.Nothing() && len(p.Going) > 0 {
				return nil // confirmed already: pressed twice, or a start that ended halfway
			}
			return err
		}
		if s.opt.Restored {
			if err := s.opt.Backup.ResumeAnd(ctx, missing, start); err != nil {
				return false, err
			}
			if asked {
				s.beginRestart()
				return true, nil
			}
		}
		return false, start(ctx)
	})
	switch {
	case errors.Is(err, requests.ErrRefillChanged), errors.Is(err, backup.ErrPlanChanged):
		s.showRefill(w, r, http.StatusConflict, "Nel frattempo è cambiato qualcosa, e niente è partito: guarda il piano di adesso, poi conferma.")
	case errors.Is(err, requests.ErrRefillSure):
		s.showRefill(w, r, http.StatusConflict, "Niente è partito: prima rispondi alla domanda qui sotto.")
	case errors.Is(err, requests.ErrRefillBlocked):
		s.showRefill(w, r, http.StatusConflict, "Niente è partito.")
	case errors.Is(err, requests.ErrRefillNothing):
		s.showRefill(w, r, http.StatusConflict, "Niente è partito: non c'è più niente da rimettere a posto.")
	case err != nil:
		s.log.Warn("missing files: not started", "err", err)
		s.renderRefill(w, r, http.StatusServiceUnavailable, refillData{Stuck: refillError(err)})
	case resumed:
		s.resumed(w, r, backToFiles)
	default:
		redirect(w, r, refillPath+"?avviato=1")
	}
}
