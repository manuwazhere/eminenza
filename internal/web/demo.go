package web

import (
	"errors"
	"net/http"
)

// downloadRoutes are the pages of the Download and Settings sections.
func (s *Server) downloadRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /download", s.downloads)
	mux.HandleFunc("GET /download/dati", s.downloadsJSON)
	mux.HandleFunc("GET /download/t/{hash}", s.downloadDetail)
	mux.HandleFunc("POST /download/azione", s.downloadAction)
	mux.HandleFunc("GET /download/elimina", s.downloadRemovePage)
	mux.HandleFunc("POST /download/elimina", s.downloadRemove)
	mux.HandleFunc("GET /download/aggiungi", s.downloadAddPage)
	mux.HandleFunc("POST /download/aggiungi", s.downloadAdd)
	mux.HandleFunc("GET /download/collega", s.downloadLinkPage)
	mux.HandleFunc("GET /download/collega/avanti", s.downloadLinkNext)
	mux.HandleFunc("GET /impostazioni", s.settings)
	mux.HandleFunc("POST /impostazioni", s.settingsSave)
	mux.HandleFunc("POST /impostazioni/porta", s.settingsPort)
	if s.opt.FirstRun != nil {
		s.setupRoutes(mux, "/impostazioni")
	}
	if s.opt.Restart != nil {
		mux.HandleFunc("GET /impostazioni/riavvia", s.restartPage)
		mux.HandleFunc("POST /impostazioni/riavvia", s.restartDo)
		mux.HandleFunc("GET /impostazioni/riavvia/attesa", s.restartWait)
		mux.HandleFunc("GET /impostazioni/riavvia/avvio", s.restartBoot)
	}
}

// NewDemo builds the prototype of the Download and Settings sections for
// cmd/uidemo: the same pages, templates and script, fed by fake data. It has
// no store and no TMDB: every other page says it is not in the prototype.
// The Host and Origin checks are those of the real server.
func NewDemo(opt Options) (*Server, error) {
	if opt.Downloads == nil || opt.Settings == nil {
		return nil, errors.New("web: the demo needs fake downloads and settings")
	}
	opt.Store, opt.TMDB = nil, nil
	s, err := newServer(opt)
	if err != nil {
		return nil, err
	}
	s.demo = true
	return s, nil
}

// DemoHandler is the handler of the prototype.
func (s *Server) DemoHandler(extra func(mux *http.ServeMux)) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.StripPrefix("/static/", noStore(http.FileServerFS(s.static))))
	for _, p := range []string{"/icona.svg", "/favicon-32.png", "/favicon.ico", "/apple-touch-icon.png", "/apple-touch-icon-precomposed.png"} {
		mux.HandleFunc("GET "+p, s.icons)
	}
	s.downloadRoutes(mux)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { redirect(w, r, "download") })
	mux.HandleFunc("GET /orfani/punto", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /ingranaggio/punto", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /cerca", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	if extra != nil {
		extra(mux)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.failWith(w, r, http.StatusNotFound, "Nel prototipo ci sono solo Download e Impostazioni.")
	})
	return s.hosts.guard(secure(s.hosts.sameOrigin(mux)))
}
