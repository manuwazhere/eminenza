package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/view"
)

// The restart asked from the Settings page (message 682, 4): a plan, its
// confirmation, a page that waits for the program to be there again. The
// program that answers is known by bootID: that one answers means nothing, it
// may be the one that is about to close.

// Restarter starts the program again.
type Restarter interface {
	// Ready is why the program could not start again; nil when it can.
	Ready() error
	// Restart begins to close and returns at once; asked again, it does
	// nothing.
	Restart()
}

// The page that waits, with its style and its script, must reach the browser
// before the program stops answering: the stop begins restartAfterPage after
// that page is asked for, or restartAnyway after the confirmation.
const (
	restartAfterPage = time.Second
	restartAnyway    = 3 * time.Second
)

// restartReload is how often the page that waits loads again by itself, in a
// browser without scripts: once, longer than a restart takes, since one that
// found nobody would be the last.
const restartReload = 15

type restarting struct {
	mu    sync.Mutex
	asked bool
	timer *time.Timer // nil: nothing asked, or the page that waits was served
}

// begin starts the restart, once; it reports whether this is the time.
func (r *restarting) begin(restart func()) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asked {
		return false
	}
	r.asked, r.timer = true, time.AfterFunc(restartAnyway, restart)
	return true
}

func (r *restarting) going() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asked
}

// waited notes that the page that waits is being served: only the first time
// brings the stop nearer, none puts it off.
func (r *restarting) waited() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil && r.timer.Stop() {
		r.timer.Reset(restartAfterPage)
	}
	r.timer = nil
}

// restartBox is the restart at the end of the Settings page.
type restartBox struct {
	Last    string // «Ultimo riavvio: 1,4 s.»
	Waiting string // the names of the settings that wait; "" none
	Refused bool   // the settings saved are not good: the start would stop on them
}

type restartData struct {
	base
	Notice string
	Lines  []string
	Boot   string
	Hash   string // of what enters into use, as this page says it
	Stay   bool   // the settings saved are not good: no restart
	Typed  bool   // the page it comes from has values not saved: «Indietro» goes back to them
	Wait   bool
	Back   string // where the page that waits goes, with the new bootID at its end
	Where  string // and how it is called
	Reload int
}

// restartBox is nil when the program cannot start itself again.
func (s *Server) restartBox(ctx context.Context, db map[string]string) *restartBox {
	if s.opt.Restart == nil {
		return nil
	}
	b := &restartBox{}
	if s.opt.Boot != nil {
		b.Last = view.LastRestart(s.opt.Boot())
	}
	waiting, port, _, refused := s.waiting(ctx, db)
	b.Waiting, b.Refused = view.WaitingNames(waiting, port), refused
	return b
}

// waiting are the settings that a restart puts in use, and the port found on
// the router (0: none), with a hash of their values. refused: the start would refuse them.
func (s *Server) waiting(ctx context.Context, db map[string]string) (keys []string, port int, hash string, refused bool) {
	saved, err := s.opt.Settings.Environment().WithSettings(db)
	if err != nil {
		s.log.Warn("restart: the settings saved are not good", "err", err)
		return nil, 0, "", true
	}
	keys = view.SettingsWaiting(saved, s.opt.Settings.InUse(s.opt.Config))
	port = view.NextPort(s.routerNow(ctx), saved)
	h := sha256.New()
	fmt.Fprintln(h, port)
	for _, k := range keys {
		fmt.Fprintf(h, "%s=%q\n", k, saved.SettingValue(k))
	}
	return keys, port, hex.EncodeToString(h.Sum(nil)[:8]), false
}

// restartPlan reads what a restart does. What cannot be read is said, and
// stops nothing.
func (s *Server) restartPlan(ctx context.Context) (view.RestartInput, string) {
	in := view.RestartInput{Embedded: s.opt.Config.Downloader == config.DownloaderEmbedded, EngineDown: s.opt.Settings.EngineDown(), Now: s.opt.Now()}
	sctx, cancel := context.WithTimeout(ctx, settingsTimeout)
	defer cancel()
	hash := ""
	if db, err := s.opt.Settings.Settings(sctx); err != nil {
		s.log.Warn("restart: settings not read", "err", err)
		in.Unread = true
	} else {
		in.Waiting, in.Port, hash, in.Refused = s.waiting(sctx, db)
	}
	if c := s.opt.Downloads; c != nil && in.Embedded && in.EngineDown == "" {
		dctx, cancel := context.WithTimeout(ctx, downloadsTimeout)
		defer cancel()
		items, err := within(dctx, func() ([]view.DownloadItem, error) { return s.dlSnap.get(dctx, c.Items, false) })
		if err != nil {
			s.log.Warn("restart: torrents not read", "err", err)
		}
		in.Torrents, in.Counted = items, err == nil
	}
	if s.opt.Player != nil {
		if st := s.opt.Player.Status(); st.On {
			in.Player = &st
		}
	}
	if s.opt.Working != nil {
		in.Searches, in.Imports = s.opt.Working()
	}
	if in.Searches == 0 && s.jobs.anyRunning() {
		in.Searches = 1
	}
	return in, hash
}

func (s *Server) showRestart(w http.ResponseWriter, r *http.Request, status int, in view.RestartInput, hash, notice string) {
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, status, "restart", "", restartData{base: s.pageBase(r, "Riavvia", "impostazioni"), Notice: notice, Lines: view.RestartLines(in), Boot: s.bootID, Hash: hash, Stay: in.Refused, Typed: len(in.Typed) > 0})
}

// typedParam has the settings written in the page of the settings and not
// saved, as settings.js puts them in the links to the plan: names alone, and
// one that is not a setting is dropped.
const typedParam = "scritti"

// restartPage is the plan of the restart.
func (s *Server) restartPage(w http.ResponseWriter, r *http.Request) {
	if s.restarting.going() {
		s.toRestartWait(w, r)
		return
	}
	in, hash := s.restartPlan(r.Context())
	typed := strings.Split(r.URL.Query().Get(typedParam), ",")
	in.Typed = slices.DeleteFunc(config.SavedKeys(), func(k string) bool { return !slices.Contains(typed, k) })
	s.showRestart(w, r, http.StatusOK, in, hash, "")
}

func (s *Server) toRestartWait(w http.ResponseWriter, r *http.Request) { s.toRestartWaitFor(w, r, "") }

// backToFiles makes the page that waits go to the one of the missing files, and
// not to the settings.
const backToFiles = "file"

func (s *Server) toRestartWaitFor(w http.ResponseWriter, r *http.Request, back string) {
	q := url.Values{"da": {s.bootID}}
	if back != "" {
		q.Set("poi", back)
	}
	redirect(w, r, "impostazioni/riavvia/attesa?"+q.Encode())
}

// restartDo is the confirmation. It counts for the start of the program that
// made the plan and for the settings the plan named: sent again after the
// restart, by a second tab or by a page loaded again, it restarts nothing and
// shows the plan of now.
func (s *Server) restartDo(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return
	}
	again := func(notice string) {
		in, hash := s.restartPlan(r.Context())
		s.showRestart(w, r, http.StatusConflict, in, hash, notice)
	}
	if r.PostForm.Get("avvio") != s.bootID {
		again("Eminenza è già ripartita da quando hai aperto questa conferma: niente è stato riavviato adesso.")
		return
	}
	if s.restarting.going() {
		s.toRestartWait(w, r)
		return
	}
	in, hash := s.restartPlan(r.Context())
	if in.Refused {
		// It would close well and never start again, page included.
		s.showRestart(w, r, http.StatusConflict, in, hash, "Niente è stato riavviato.")
		return
	}
	if !in.Unread && hash != r.PostForm.Get("voci") {
		s.showRestart(w, r, http.StatusConflict, in, hash, "Nel frattempo sono cambiate le impostazioni: ecco che cosa entra in uso adesso.")
		return
	}
	if err := s.opt.Restart.Ready(); err != nil {
		s.log.Error("restart asked from the page, and not begun", "err", err)
		s.failWith(w, r, http.StatusInternalServerError, "Da qui non si può riavviare: il programma di Eminenza non è più al suo posto (vedi il log). Non si è fermato niente.")
		return
	}
	if s.restarting.begin(s.opt.Restart.Restart) {
		s.log.Info("restart confirmed from the page")
	}
	s.toRestartWait(w, r)
}

// restartWait is the page that waits. It is a page of its own, so that loading
// it again never sends the confirmation again; once the program that was to
// close is gone, whoever loads it goes to the settings.
func (s *Server) restartWait(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	page, where := "impostazioni", "alle Impostazioni"
	if r.URL.Query().Get("poi") == backToFiles && s.opt.Backup != nil && s.opt.Refill != nil {
		page, where = refillPath, "ai file della libreria"
	}
	switch {
	case r.URL.Query().Get("da") != s.bootID:
		redirect(w, r, page+"?"+url.Values{"ripartita": {s.bootID}}.Encode())
		return
	case !s.restarting.going():
		redirect(w, r, page)
		return
	}
	s.render(w, http.StatusOK, "restart", "", restartData{base: s.pageBase(r, "Riavvio in corso", "impostazioni"), Boot: s.bootID, Wait: true, Reload: restartReload,
		Back: page + "?ripartita=", Where: where})
	s.restarting.waited()
}

// restartBoot says which start of the program answers.
func (s *Server) restartBoot(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"avvio": s.bootID})
}
