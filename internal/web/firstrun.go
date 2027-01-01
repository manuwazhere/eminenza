package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
)

// The page of the first start (message 687, 2): what a new installation needs,
// asked before anything else runs. Every address leads there until «Inizia».
//
// It works without scripts: the whole page is one form, whose buttons say what
// to do in azione, and what was written is kept by the server between two
// answers (firstrun.Service.Drafts), since the key is never sent back. The
// addresses that answer in JSON do the same tries for the script, here and in
// the Settings page. The key travels only in the body of a POST.

// FirstRun is what the pages ask of the key and of the folders.
type FirstRun interface {
	State(ctx context.Context) (firstrun.State, error)
	TryKey(ctx context.Context, key string) firstrun.Answer
	CheckFolders(ctx context.Context, sent map[string]string) firstrun.FoldersAnswer
	Make(ctx context.Context, path string) firstrun.Answer
	Browse(ctx context.Context, path string) firstrun.Listing
	Keep(sent map[string]string)
	Save(ctx context.Context, sent map[string]string) (firstrun.Saved, error)
}

// The values of azione. The ones of a folder are followed by its name.
const (
	doStart   = "inizia"
	doTryKey  = "prova"
	doCheck   = "controlla"
	doMake    = "crea:"
	doBrowse  = "sfoglia:"
	doBrowsed = "scegli:"
)

// maxSetupForm is more than a key and three paths.
const maxSetupForm = 64 << 10

// welcomeFolder is a folder of the page.
type welcomeFolder struct {
	Key, Label, Value, Error string
	ToMake                   bool
	Optional                 bool // it may stay empty
}

type welcomeData struct {
	base
	State   firstrun.State
	Folders []welcomeFolder
	Key     *firstrun.Answer        // after «Prova»
	Checked *firstrun.FoldersAnswer // after the check of the folders
	Errors  map[string]string
	Notice  string
	Good    string
	Restore bool // there may be a copy to start from
}

type browseFoldersData struct {
	base
	firstrun.Listing
	Key, Label string
	Back       string // the page it was opened from
}

// restoreFolder is the «campo» of the folder a copy is looked for in.
const restoreFolder = "ripristina"

// folderLabels are the folders as the page calls them, in its order.
var folderLabels = []struct{ key, label string }{{config.DownloadDirKey, "Download"}, {config.MoviesDirKey, "Film"}, {config.TVDirKey, "Serie"}, {config.BackupDirKey, "Copia di sicurezza"}}

func folderLabel(key string) string {
	for _, f := range folderLabels {
		if f.key == key {
			return f.label
		}
	}
	return ""
}

// NewFirstRun builds the page of the first start: no store, no TMDB, no engine.
func NewFirstRun(opt Options) (*Server, error) {
	if opt.FirstRun == nil || opt.Restart == nil {
		return nil, errors.New("web: the page of the first start needs FirstRun and Restart")
	}
	s, err := newServer(opt)
	if err != nil {
		return nil, err
	}
	s.first = true
	return s, nil
}

// FirstRunHandler answers with that page and nothing else of the interface.
func (s *Server) FirstRunHandler() http.Handler {
	mux := http.NewServeMux()
	s.staticRoutes(mux)
	mux.HandleFunc("GET /benvenuto", s.welcome)
	mux.HandleFunc("POST /benvenuto", s.welcomeDo)
	mux.HandleFunc("GET /benvenuto/cartella", s.welcomeBrowse)
	mux.HandleFunc("GET /benvenuto/attesa", s.welcomeWait)
	mux.HandleFunc("GET /impostazioni/riavvia/avvio", s.restartBoot) // the script of the page that waits asks it before and after
	s.setupRoutes(mux, "/benvenuto")
	s.restoreRoutes(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch {
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			http.Error(w, "Prima va finita l'installazione: apri la pagina di Eminenza.", http.StatusServiceUnavailable)
		case isHTMX(r): // a page left open from before: whole again, not a piece
			w.Header().Set("HX-Refresh", "true")
			w.WriteHeader(http.StatusOK)
		default:
			redirect(w, r, "benvenuto")
		}
	})
	return s.hosts.guard(secure(s.hosts.sameOrigin(mux)))
}

// setupRoutes are the tries, in JSON, under prefix.
func (s *Server) setupRoutes(mux *http.ServeMux, prefix string) {
	mux.HandleFunc("POST "+prefix+"/chiave", s.setupPost(func(r *http.Request) any {
		return s.opt.FirstRun.TryKey(r.Context(), r.PostForm.Get(config.TMDBKey))
	}))
	mux.HandleFunc("POST "+prefix+"/cartelle", s.setupPost(func(r *http.Request) any {
		return s.opt.FirstRun.CheckFolders(r.Context(), setupSent(r))
	}))
	mux.HandleFunc("POST "+prefix+"/crea", s.setupPost(func(r *http.Request) any {
		return s.opt.FirstRun.Make(r.Context(), r.PostForm.Get("percorso"))
	}))
	mux.HandleFunc("GET "+prefix+"/sfoglia", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, s.opt.FirstRun.Browse(r.Context(), r.URL.Query().Get("percorso")))
	})
}

func (s *Server) setupPost(f func(r *http.Request) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.setupForm(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, f(r))
	}
}

func (s *Server) setupForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxSetupForm)
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
		return false
	}
	return true
}

// setupSent are the fields of the page that were sent.
func setupSent(r *http.Request) map[string]string {
	out := map[string]string{}
	for _, k := range firstrun.Keys {
		if v, ok := r.PostForm[k]; ok && len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out
}

func (s *Server) welcome(w http.ResponseWriter, r *http.Request) {
	if s.restarting.going() {
		s.toWelcomeWait(w, r)
		return
	}
	s.showWelcome(w, r, http.StatusOK, welcomeData{})
}

func (s *Server) showWelcome(w http.ResponseWriter, r *http.Request, status int, d welcomeData) {
	w.Header().Set("Cache-Control", "no-store")
	st, err := s.opt.FirstRun.State(r.Context())
	if err != nil {
		s.log.Warn("first run: read", "err", err)
		http.Error(w, "Le impostazioni non si possono leggere (vedi il log).", http.StatusServiceUnavailable)
		return
	}
	if d.Checked != nil && d.Errors == nil {
		d.Errors = d.Checked.Fields
	}
	d.base = base{Title: "Benvenuto", Root: root(r), Bare: true, Class: "welcome"}
	if d.State, d.Restore = st, s.opt.Restore != nil; d.Restore && d.Notice == "" {
		d.Notice = s.opt.Restore.Failure()
	}
	for _, f := range folderLabels {
		if f.key == config.DownloadDirKey && !st.Embedded {
			continue
		}
		wf := welcomeFolder{Key: f.key, Label: f.label, Value: st.Folders[f.key], Error: d.Errors[f.key], Optional: f.key == config.BackupDirKey}
		if d.Checked != nil {
			for _, k := range d.Checked.ToMake {
				wf.ToMake = wf.ToMake || k == f.key
			}
		}
		d.Folders = append(d.Folders, wf)
	}
	s.render(w, status, "welcome", "", d)
}

// welcomeDo is every button of the page.
func (s *Server) welcomeDo(w http.ResponseWriter, r *http.Request) {
	if !s.setupForm(w, r) {
		return
	}
	if s.restarting.going() {
		s.toWelcomeWait(w, r)
		return
	}
	first, ctx := s.opt.FirstRun, r.Context()
	sent, do := setupSent(r), r.PostForm.Get("azione")
	if key, ok := strings.CutPrefix(do, doBrowsed); ok && folderLabel(key) != "" {
		sent = map[string]string{key: r.PostForm.Get("percorso")} // from the page of the folders: the rest is kept
		first.Keep(sent)
		redirect(w, r, "benvenuto#f-"+key)
		return
	}
	first.Keep(sent)
	makeKey, isMake := strings.CutPrefix(do, doMake)
	browseKey, isBrowse := strings.CutPrefix(do, doBrowse)
	switch {
	case do == doTryKey:
		a := first.TryKey(ctx, sent[config.TMDBKey])
		s.showWelcome(w, r, http.StatusOK, welcomeData{Key: &a})
	case do == doCheck:
		a := first.CheckFolders(ctx, sent)
		s.showWelcome(w, r, http.StatusOK, welcomeData{Checked: &a})
	case isMake && folderLabel(makeKey) != "":
		if a := first.Make(ctx, sent[makeKey]); !a.OK {
			s.showWelcome(w, r, http.StatusUnprocessableEntity, welcomeData{Errors: map[string]string{makeKey: a.Text}})
			return
		}
		a := first.CheckFolders(ctx, sent)
		s.showWelcome(w, r, http.StatusOK, welcomeData{Checked: &a})
	case isBrowse && folderLabel(browseKey) != "":
		redirect(w, r, "benvenuto/cartella?"+url.Values{"campo": {browseKey}, "percorso": {sent[browseKey]}}.Encode())
	case do == doStart:
		s.welcomeStart(w, r, sent)
	default:
		s.failWith(w, r, http.StatusBadRequest, "Richiesta non valida.")
	}
}

// welcomeStart saves everything and starts the program again.
func (s *Server) welcomeStart(w http.ResponseWriter, r *http.Request, sent map[string]string) {
	saved, err := s.opt.FirstRun.Save(r.Context(), sent)
	if err != nil {
		s.log.Warn("first run: save", "err", err)
		s.showWelcome(w, r, http.StatusInternalServerError, welcomeData{Notice: "Niente è stato salvato (vedi il log)."})
		return
	}
	if len(saved.Fields) > 0 {
		d := welcomeData{Errors: saved.Fields, Notice: "Manca ancora qualcosa: guarda le voci segnate."}
		if len(sent) > 0 { // which of them can be made
			a := s.opt.FirstRun.CheckFolders(r.Context(), sent)
			d.Checked = &a
		}
		s.showWelcome(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	if err := s.opt.Restart.Ready(); err != nil {
		s.log.Error("first run: saved, and the restart not begun", "err", err)
		s.showWelcome(w, r, http.StatusInternalServerError, welcomeData{Notice: "Salvato, ma da qui non si può riavviare: riavvia Eminenza a mano."})
		return
	}
	if s.restarting.begin(s.opt.Restart.Restart) {
		s.log.Info("first run: finished, restarting")
	}
	s.toWelcomeWait(w, r)
}

func (s *Server) toWelcomeWait(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "benvenuto/attesa?"+url.Values{"da": {s.bootID}}.Encode())
}

func (s *Server) welcomeWait(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("da") != s.bootID || !s.restarting.going() {
		redirect(w, r, "benvenuto")
		return
	}
	s.render(w, http.StatusOK, "restart", "", restartData{base: base{Title: "Si parte", Root: root(r), Bare: true, Class: "welcome", Script: "static/settings.js"},
		Boot: s.bootID, Wait: true, Reload: restartReload, Back: "?avviata=", Where: "alla pagina iniziale"})
	s.restarting.waited()
}

// welcomeBrowse is «Sfoglia…» without the script: a page whose links go through
// the folders, and a button that takes the one shown.
func (s *Server) welcomeBrowse(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key, at := q.Get("campo"), q.Get("percorso")
	d := browseFoldersData{base: base{Title: "Scegli la cartella", Root: root(r), Bare: true, Class: "welcome"}, Key: key, Label: folderLabel(key), Back: "benvenuto"}
	if key == restoreFolder && s.opt.Restore != nil { // where the copies are: not a setting
		d.Label, d.Back = "Copie", "benvenuto/ripristina"
		if v := strings.TrimSpace(q.Get("cartella")); v != "" {
			at = v
		}
	}
	if d.Label == "" {
		redirect(w, r, "benvenuto")
		return
	}
	d.Listing = s.opt.FirstRun.Browse(r.Context(), at)
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, http.StatusOK, "folders", "", d)
}
