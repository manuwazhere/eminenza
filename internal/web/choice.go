package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The releases that the person chooses (message 684): the menu «Scelta» of a
// title, the buttons that follow it, what there is to choose from.

// choiceField is the menu «Scelta» in a form.
const choiceField = "chisceglie"

// shownField is the choice that a button to request without its own menu shows:
// «Richiedi» or «Cerca e scegli» (view.AskButton). It is not choiceField because
// it was not chosen, only read by who pressed, on a page that may be old:
//   - by hand, by either field, always holds: nothing is sent by the program,
//     also when the settings or the request became automatic meanwhile;
//   - automatic holds only from the menu. Shown, it leaves a new title to the
//     settings, which may say by hand by now;
//   - automatic never changes a request that is there: only its menu does.
const shownField = "sceltamostrata"

// choiceWait is how long a change of the choice waits for its request, which a
// search or a sending may hold.
const choiceWait = 10 * time.Second

// newByHand reports whether the person chooses the releases of the new titles,
// as the settings say now.
func (s *Server) newByHand(ctx context.Context) (bool, error) {
	if s.opt.Settings == nil {
		return s.opt.Config.ReleaseByHand(nil), nil
	}
	db, err := s.opt.Settings.Settings(ctx)
	if err != nil {
		return false, err
	}
	return s.opt.Settings.Environment().ReleaseByHand(db), nil
}

// askButton is the button that requests a title, for the cards of a page: read
// once for all of them. With the settings not read it is the usual one, and the
// request reads them again.
func (s *Server) askButton(ctx context.Context) view.AskButton {
	byHand, err := s.newByHand(ctx)
	if err != nil {
		s.log.Warn("who chooses the releases not read", "err", err)
	}
	return view.AskButtonOf(byHand)
}

// parseChoice reads the menu «Scelta»; given is false when it was not sent.
func parseChoice(v string) (byHand, given bool, err error) {
	switch v {
	case "":
		return false, false, nil
	case config.ChoiceAuto:
		return false, true, nil
	case config.ChoiceManual:
		return true, true, nil
	}
	return false, false, fmt.Errorf("choice %q", v)
}

// formChoice is who chooses the releases for a form that makes a request.
type formChoice struct {
	New  bool // by hand for a request made now
	Hand bool // the form says by hand: a request that is there becomes so (handFirst)
}

// readChoice reads choiceField, shownField and the settings (see shownField).
// ok is false when the answer is already written.
func (s *Server) readChoice(w http.ResponseWriter, r *http.Request) (c formChoice, ok bool) {
	menu, chosen, err := parseChoice(r.PostFormValue(choiceField))
	shown, _, serr := parseChoice(r.PostFormValue(shownField))
	if err != nil || serr != nil {
		s.failWith(w, r, http.StatusBadRequest, "Scelta non valida.")
		return c, false
	}
	switch {
	case chosen:
		return formChoice{menu, menu}, true
	case shown:
		return formChoice{true, true}, true
	}
	if c.New, err = s.newByHand(r.Context()); err != nil {
		s.fail(w, r, err)
		return c, false
	}
	return c, true
}

// handFirst gives the choice of a request that is there to the person, when the
// form that adds to it says so: before anything is added or searched. False when
// the answer is already written.
func (s *Server) handFirst(w http.ResponseWriter, r *http.Request, c formChoice, kind tmdb.Kind, id int) bool {
	if !c.Hand {
		return true
	}
	req, err := s.opt.Store.RequestByTMDB(r.Context(), string(kind), id)
	if errors.Is(err, store.ErrNotFound) || err == nil && req.ByHand {
		return true
	}
	if err != nil {
		s.fail(w, r, err)
		return false
	}
	_, ok := s.saveChoice(w, r, req.ID, true, "Il titolo è occupato da una ricerca o da un invio, e adesso la scelta è automatica: non è stato chiesto niente, riprova fra poco.")
	return ok
}

// choiceSetter changes who chooses the releases of a request (requests.Service).
type choiceSetter interface {
	SetByHand(ctx context.Context, id int64, byHand bool) (store.Request, error)
}

// titleChoice saves who chooses the releases of a title that has its request
// (Service.SetByHand). Before the request the menu goes with «Richiedi».
func (s *Server) titleChoice(w http.ResponseWriter, r *http.Request) {
	kind := tmdb.Kind(r.PathValue("kind"))
	id, err := strconv.Atoi(r.PathValue("id"))
	if !kind.Valid() || err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Titolo non trovato.")
		return
	}
	byHand, given, err := parseChoice(r.PostFormValue(choiceField))
	if err != nil || !given {
		s.failWith(w, r, http.StatusBadRequest, "Scelta non valida.")
		return
	}
	req, err := s.opt.Store.RequestByTMDB(r.Context(), string(kind), id)
	if errors.Is(err, store.ErrNotFound) {
		s.failWith(w, r, http.StatusNotFound, "Il titolo non ha più la sua richiesta: ricarica la pagina.")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, ok := s.saveChoice(w, r, req.ID, byHand, "Il titolo è occupato da una ricerca o da un invio: la scelta non è stata cambiata, riprova fra poco."); !ok {
		return
	}
	if isHTMX(r) {
		s.renderTitle(w, r, kind, id, savedChoice)
		return
	}
	redirect(w, r, fmt.Sprintf("titolo/%s/%d", kind, id))
}

// saveChoice is Service.SetByHand with a limit to its wait: busy is the answer
// (409) when the request stays taken. ok is false when the answer is written.
func (s *Server) saveChoice(w http.ResponseWriter, r *http.Request, id int64, byHand bool, busy string) (req store.Request, ok bool) {
	ctx, cancel := context.WithTimeout(r.Context(), s.choiceWait)
	defer cancel()
	var svc choiceSetter = &requests.Service{Store: s.opt.Store, TMDB: s.opt.TMDB, Now: s.opt.Now, Log: s.log}
	if own, ok := s.opt.Adopter.(choiceSetter); ok {
		svc = own // the one of the application, which wakes its monitor
	}
	req, err := svc.SetByHand(ctx, id, byHand)
	switch {
	case err == nil:
		return req, true
	case errors.Is(err, context.DeadlineExceeded) && r.Context().Err() == nil:
		s.failWith(w, r, http.StatusConflict, busy)
	default:
		s.fail(w, r, err)
	}
	return req, false
}

// The menus of a title that renderTitle says were just saved.
const (
	savedQuality = "qualita"
	savedChoice  = "scelta"
)

// afterAsking is where a request just made leads, when its releases are chosen
// by hand: the list of the releases of its only item, which fills by itself;
// "" for a show with more seasons, or with no search started.
func afterAsking(req store.Request, seasons []int, searching bool) string {
	switch {
	case !req.ByHand || !searching || len(seasons) > 1:
		return ""
	case len(seasons) == 1:
		return itemListPath(req.ID, seasons[0], 0)
	}
	return itemListPath(req.ID, 0, 0)
}

// seasonOut reports whether a season of a show has episodes out. One that comes
// later has no list to wait for (message 687): the search just started has
// nothing to look for. With TMDB not read it is taken as out.
func (s *Server) seasonOut(ctx context.Context, id, season int) bool {
	show, err := s.opt.TMDB.Show(ctx, id)
	if err != nil {
		return true
	}
	for _, c := range view.SeasonChoices(show, s.opt.Now(), func(n int) (tmdb.Season, error) { return s.opt.TMDB.Season(ctx, id, n) }) {
		if c.Number == season {
			return c.Aired > 0
		}
	}
	return true
}

// chooseLine is a line of the panel or of a card that leads to a list to choose
// from.
type chooseLine struct {
	ID     string // of the link, that keeps the focus when the panel refreshes
	Text   string
	Href   string
	Button string
	Main   bool // the thing to do now
	Beside bool // on the line of the status, which says «Da scegliere»
}

const chooseButton = "Scegli…"

// toChooseLine is what there is to choose, nil when nothing is.
func toChooseLine(id int64, t *view.ToChoose) *chooseLine {
	if t == nil {
		return nil
	}
	return &chooseLine{ID: "scegli-release", Text: t.Text, Href: itemListPath(id, t.Season, t.Episode), Button: chooseButton, Main: true}
}

// chooseLines are the lines of the panel of a title by hand: what there is to
// choose, a download that stopped, or a search with nothing that fits, whose
// list opens all the same.
func (s *Server) chooseLines(ctx context.Context, row view.Row, st view.State) ([]chooseLine, error) {
	id := row.Request.ID
	if !row.Request.ByHand {
		return nil, nil
	}
	var out []chooseLine
	if l := toChooseLine(id, view.ToChooseOf(row.ToChoose)); l != nil {
		if st.Key != view.BadgeToChoose {
			l.Text = "Da scegliere: " + l.Text
		}
		l.Beside = st.Key == view.BadgeToChoose
		out = append(out, *l)
	}
	if l := toChooseLine(id, view.StoppedByHand(row.Request, row.Grabs)); l != nil {
		l.ID, l.Button = "scegli-altra", "Scegli un'altra…"
		out = append(out, *l)
	}
	if len(out) > 0 || st.Key != view.BadgeNotFound {
		return out, nil
	}
	n, first := 0, itemKey{}
	for _, it := range row.Items {
		if it.State == store.StateSent || requests.IsSpecial(it) {
			continue
		}
		found, err := s.opt.Store.Found(ctx, id, it.Season, it.Episode)
		if err != nil {
			return nil, err
		}
		if len(found) > 0 && n == 0 {
			first = itemKey{it.Season, it.Episode}
		}
		n += len(found)
	}
	if n > 0 {
		out = append(out, chooseLine{ID: "scegli-scartata", Href: itemListPath(id, first.s, first.e), Button: "Vedi l'elenco…",
			Text: fmt.Sprintf("%d %s lo stesso.", n, plural(n, "release trovata, nessuna adatta: puoi sceglierla", "release trovate, nessuna adatta: puoi sceglierne una"))})
	}
	return out, nil
}

// emptyList says why the list of a title by hand has nothing.
func (s *Server) emptyList(id int64, items []store.Item) string {
	if jb, ok := s.jobs.get(id); ok && jb.State == jobFailed {
		return "La ricerca non è riuscita: " + jb.Summary
	}
	for _, it := range items {
		if it.State == store.StateNotFound {
			return "La ricerca è finita e non ha trovato nessuna release. " + s.againText()
		}
	}
	return ""
}

func (s *Server) againText() string {
	if s.opt.Config.Scheduler {
		return "Eminenza ricerca da sola più avanti; per farlo subito usa «Cerca ora» nella pagina del titolo."
	}
	return "Per cercare di nuovo usa «Cerca ora» nella pagina del titolo."
}
