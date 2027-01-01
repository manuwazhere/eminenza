package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The ways to delete a request, as the command line has them.
type deleteMode struct {
	Key   string
	Label string
	Help  string
	// HelpSeason is Help for the delete of one season, HelpSpecial for one
	// special.
	HelpSeason  string
	HelpSpecial string
	Mode        requests.DeleteMode
}

var deleteModes = []deleteMode{
	{"tutto", "Elimina tutto", "La richiesta, i file in libreria, i torrent e i loro file",
		"La stagione, i suoi file in libreria, i suoi torrent e i loro file",
		"Lo speciale, i suoi file in libreria, i suoi torrent e i loro file", requests.DeleteAll},
	{"tieni-file", "Tieni i file", "Toglie la richiesta e i torrent, ma tiene i file scaricati e quelli in libreria",
		"Toglie la stagione e i suoi torrent, ma tiene i file scaricati e quelli in libreria",
		"Toglie lo speciale e i suoi torrent, ma tiene i file scaricati e quelli in libreria", requests.KeepFiles},
	{"solo-db", "Solo la richiesta", "Toglie solo la richiesta dall'elenco: torrent e file restano",
		"Toglie solo la stagione dalla richiesta: torrent e file restano",
		"Toglie solo lo speciale dalla richiesta: torrent e file restano", requests.DBOnly},
}

// seasonOf reads the season of a delete (stagione): 0, the whole request,
// for anything that is not a season.
func seasonOf(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// targetOf reads what a delete is about from the query or the form: the
// season (stagione) or the special (speciale, the episode of season 0), none
// for the whole request. Both together, or a special that is not a number
// above 0, are no target: ok is false and the page answers 400.
func targetOf(v url.Values) (season, special int, ok bool) {
	season = seasonOf(v.Get("stagione"))
	if _, has := v["speciale"]; has {
		n, err := strconv.Atoi(v.Get("speciale"))
		if err != nil || n <= 0 || v.Get("stagione") != "" {
			return 0, 0, false
		}
		special = n
	}
	return season, special, true
}

func modeOf(key string) deleteMode {
	for _, m := range deleteModes {
		if m.Key == key {
			return m
		}
	}
	return deleteModes[0]
}

type deletePage struct {
	base
	ID int64
	// Season: the delete of one season (0: the whole request); Back is
	// always the page of the title (R22d).
	Season int
	// Special: the delete of one special, the episode of season 0 (Code:
	// S00E05).
	Special int
	Code    string
	Back    string
	// Return is where «Indietro» of the plan leads (returnTo); Ret is the
	// page named by the request, carried by the links and the form of the
	// plan, empty when none was named.
	Return, Ret string
	Plan        view.PlanText
	Hash        string // the plan the person read: it must still be the plan when they confirm
	Mode        deleteMode
	Modes       []deleteMode
	Notice      string
	Done        bool
	Lines       []string // what was done
	Failed      bool
	Title2      string
	// Bare: the plan has no torrent and no file to take away (only the rows of
	// the database), so the three ways of deleting are the same one: the page
	// offers no choice among them and says what really goes.
	Bare bool
	// Below: «Elimina tutto» with a torrent complete and below the minimum
	// ratio of the engine: the page offers the choice between leaving it
	// to seed to the minimum (the default) and removing it now (Now: an
	// explicit choice, a plan of its own).
	Below bool
	Now   bool
	// Ask: the season is the last one asked for of a followed show, and no
	// choice was made yet: the page asks «Continuo a seguire le future
	// stagioni?» instead of the confirmation. After is the choice made
	// ("resta", "smetti"), carried by every link and the form.
	Ask   bool
	After string
}

// belowChoice reports whether a plan has a torrent complete and below the
// minimum ratio that «Elimina tutto» leaves to seed or removes by force.
func belowChoice(plan requests.DeletePlan) bool {
	if plan.Mode != requests.DeleteAll {
		return false
	}
	for _, tp := range plan.Torrents {
		if tp.Seeding && tp.Complete && tp.Ratio < tp.MinRatio && (tp.Retire || tp.Remove) {
			return true
		}
	}
	return false
}

// nowChosen reads the choice for the torrents below the minimum: "subito"
// removes them now, anything else leaves them to seed (the default).
func nowChosen(v string) bool { return v == "subito" }

// afterOf reads the choice for the following of a show when one of its
// seasons is deleted: "resta" keeps following the seasons to come, "smetti"
// stops following it; anything else is no choice yet.
func afterOf(v string) requests.AfterSeason {
	switch v {
	case "resta":
		return requests.AfterContinue
	case "smetti":
		return requests.AfterStop
	}
	return requests.AfterNotChosen
}

func afterKey(a requests.AfterSeason) string {
	switch a {
	case requests.AfterContinue:
		return "resta"
	case requests.AfterStop:
		return "smetti"
	}
	return ""
}

// specialQuery is the part of an address that carries the special of a delete.
func specialQuery(special int) string {
	if special > 0 {
		return fmt.Sprintf("&speciale=%d", special)
	}
	return ""
}

func sottoOf(now bool) string {
	if now {
		return "subito"
	}
	return "attendi"
}

// planHash identifies a plan, so that a confirmation only counts for the plan
// that was shown. The Live lines (the ratio of a torrent, which changes by
// the second) are not part of it: the decision they explain is, in Lines.
func planHash(pt view.PlanText) string {
	h := sha256.New()
	fmt.Fprintln(h, pt.Heading)
	for _, sec := range pt.Sections {
		fmt.Fprintln(h, sec.Title)
		for _, l := range sec.Lines {
			fmt.Fprintln(h, l)
		}
		// The groups of a show (R21d): every file and line, as shown.
		for _, g := range sec.Groups {
			fmt.Fprintln(h, g.Summary)
			for _, d := range g.Dirs {
				fmt.Fprintln(h, d.Head, d.Dir)
				for _, n := range d.Names {
					fmt.Fprintln(h, n)
				}
			}
			for _, l := range g.Lines {
				fmt.Fprintln(h, l)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (s *Server) deleter(mode requests.DeleteMode) (*requests.Deleter, error) {
	if s.opt.NewDeleter != nil {
		return s.opt.NewDeleter(mode)
	}
	return app.NewDeleter(s.opt.Config, s.opt.Store, mode, s.log)
}

// plan reads what deleting would do (the request, or its season when
// season > 0), with the choice for the torrents below the minimum (now:
// removed by force). false after answering.
func (s *Server) deletePlan(w http.ResponseWriter, r *http.Request, id int64, season, special int, m deleteMode, now bool, after requests.AfterSeason) (*requests.Deleter, requests.DeletePlan, bool) {
	d, err := s.deleter(m.Mode)
	if err != nil {
		s.fail(w, r, err)
		return nil, requests.DeletePlan{}, false
	}
	if now {
		d.BelowMinimum = requests.RemoveNow
	}
	d.After = after
	var plan requests.DeletePlan
	switch {
	case special > 0:
		plan, err = d.PlanSpecial(r.Context(), id, special, m.Mode)
	case season > 0:
		plan, err = d.PlanSeason(r.Context(), id, season, m.Mode)
	default:
		plan, err = d.Plan(r.Context(), id, m.Mode)
	}
	if requests.IsUserError(err) {
		// The only season, one not asked for, a followed show: said as it is.
		s.failWith(w, r, http.StatusConflict, err.Error())
		return nil, requests.DeletePlan{}, false
	}
	if err != nil {
		if m.Mode != requests.DBOnly && !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("delete plan failed", "request", id, "err", err)
			s.failWith(w, r, http.StatusBadGateway, "Non riesco a preparare il piano ("+download.Label(s.opt.Torrents)+" non risponde?). Con «Solo la richiesta» si toglie solo la richiesta dall'elenco.")
			return nil, requests.DeletePlan{}, false
		}
		s.fail(w, r, err)
		return nil, requests.DeletePlan{}, false
	}
	return d, plan, true
}

// planPage is the page of a plan to read and confirm.
func planPage(r *http.Request, id int64, m deleteMode, plan requests.DeletePlan, now bool) deletePage {
	pt := view.DeletePlanText(plan)
	pg := deletePage{
		base: base{Title: "Elimina richiesta", Root: root(r), Nav: "richieste"},
		ID:   id, Season: plan.Season, Special: plan.Special, Back: backOf(plan.Request), Plan: pt, Hash: planHash(pt), Mode: m, Modes: deleteModes,
		Title2: view.NameYear(plan.Request), Below: belowChoice(plan), Now: now && belowChoice(plan),
		Ask: plan.AskFollow && plan.After == requests.AfterNotChosen,
	}
	pg.Return = returnTo(r, pg.Back)
	if pg.Return != pg.Back {
		pg.Ret = pg.Return
	}
	pg.Bare = len(plan.Torrents) == 0 && len(plan.Library) == 0
	if plan.AskFollow {
		pg.After = afterKey(plan.After)
	}
	if plan.Season > 0 {
		pg.Title, pg.Title2 = "Elimina stagione", fmt.Sprintf("Stagione %d di %s", plan.Season, view.NameYear(plan.Request))
	}
	if plan.Special > 0 {
		pg.Code = requests.SpecialCode(plan.Special)
		pg.Title, pg.Title2 = "Elimina speciale", fmt.Sprintf("Speciale %s di %s", pg.Code, view.NameYear(plan.Request))
	}
	return pg
}

// changedPlan shows the plan again, as it is now, to read and confirm anew.
func (s *Server) changedPlan(w http.ResponseWriter, r *http.Request, id int64, m deleteMode, plan requests.DeletePlan, now bool) {
	pg := planPage(r, id, m, plan, now)
	pg.Notice = "Nel frattempo qualcosa è cambiato: ecco il piano aggiornato. Controllalo e conferma di nuovo."
	s.render(w, http.StatusConflict, "delete", "", pg)
}

// deletePage shows what deleting a request will do and asks. Nothing is
// removed by opening it.
func (s *Server) deletePage(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	m := modeOf(r.URL.Query().Get("modo"))
	now := nowChosen(r.URL.Query().Get("sotto"))
	season, special, ok := targetOf(r.URL.Query())
	if !ok {
		s.failWith(w, r, http.StatusBadRequest, "Indirizzo non valido: stagione e speciale non vanno insieme.")
		return
	}
	_, plan, ok := s.deletePlan(w, r, id, season, special, m, now, afterOf(r.URL.Query().Get("segui")))
	if !ok {
		return
	}
	s.render(w, http.StatusOK, "delete", "", planPage(r, id, m, plan, now))
}

// deleteDo deletes after the confirmation, and only the plan that was shown.
// A search of the request in progress is stopped by the delete itself
// (Deleter.Execute).
func (s *Server) deleteDo(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	m := modeOf(r.PostForm.Get("modo"))
	now := nowChosen(r.PostForm.Get("sotto"))
	season, special, ok := targetOf(r.PostForm)
	if !ok {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido: stagione e speciale non vanno insieme.")
		return
	}
	after := afterOf(r.PostForm.Get("segui"))
	if r.PostForm.Get("conferma") != "si" {
		redirect(w, r, fmt.Sprintf("richieste/%d/elimina?modo=%s&sotto=%s&stagione=%d&segui=%s%s", id, m.Key, sottoOf(now), season, afterKey(after), specialQuery(special)))
		return
	}
	d, plan, ok := s.deletePlan(w, r, id, season, special, m, now, after)
	if !ok {
		return
	}
	if planHash(view.DeletePlanText(plan)) != r.PostForm.Get("piano") {
		// Something changed since the person read the plan (a download
		// finished, a file appeared): they read it again.
		s.changedPlan(w, r, id, m, plan, now)
		return
	}
	// A search of the request that the delete stops is settled when the
	// delete is over, whatever it did: what is left to search for is known
	// only then (R21e).
	ends := s.jobs.deleteBegins(id)
	out, err := d.Execute(r.Context(), plan)
	ends()
	s.settleStopped(context.WithoutCancel(r.Context()), id)
	if errors.Is(err, requests.ErrFollowNotChosen) {
		// A plan without the choice was confirmed: the question again.
		s.render(w, http.StatusConflict, "delete", "", planPage(r, id, m, plan, now))
		return
	}
	if errors.Is(err, requests.ErrTorrentChecking) {
		s.failWith(w, r, http.StatusConflict, "Un torrent della richiesta è in controllo: niente è stato tolto. Riprova a controllo finito.")
		return
	}
	if errors.Is(err, requests.ErrDeleteChanged) {
		// Changed while it was being carried out: nothing was removed.
		if _, plan, ok = s.deletePlan(w, r, id, season, special, m, now, after); ok {
			s.changedPlan(w, r, id, m, plan, now)
		}
		return
	}
	page := deletePage{
		base: base{Title: "Richiesta eliminata", Root: root(r), Nav: "richieste"},
		ID:   id, Season: plan.Season, Back: backOf(plan.Request), Done: true, Lines: view.DeleteOutcomeText(out), Title2: view.NameYear(plan.Request),
	}
	if plan.Season > 0 {
		page.Title, page.Title2 = "Stagione eliminata", fmt.Sprintf("Stagione %d di %s", plan.Season, view.NameYear(plan.Request))
	}
	if plan.Special > 0 {
		page.Special, page.Code = plan.Special, requests.SpecialCode(plan.Special)
		page.Title, page.Title2 = "Speciale eliminato", fmt.Sprintf("Speciale %s di %s", page.Code, view.NameYear(plan.Request))
	}
	status := http.StatusOK
	if err != nil {
		s.log.Warn("delete failed", "request", id, "season", plan.Season, "special", plan.Special, "err", err)
		page.Failed, page.Title = true, "Eliminazione non completata"
		status = http.StatusInternalServerError
	}
	s.render(w, status, "delete", "", page)
}
