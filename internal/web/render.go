package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	playerweb "github.com/manuwazhere/eminenza/internal/player/web"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// base is what every page needs for the layout.
type base struct {
	Title string
	Root  string // the <base> of the page: see root
	Nav   string // the section of the menu to mark
	Q     string // what is in the search box
	Class string // a class of <main>, for the page that needs the whole width (the home)
	Demo  bool   // the prototype with fake data (cmd/uidemo)
	// Bare: no menu and no search, there is nowhere to go yet (the page of the
	// first start).
	Bare bool
	// Script is a script of the page besides those of every page.
	Script string
}

// page names the templates of the pages and of the fragments they share.
var pageFiles = map[string][]string{
	"home":         {"home.html", "cards.html", "rows.html", "bar.html", "trailer.html"},
	"rows":         {"rows.html", "cards.html", "bar.html", "trailer.html"},
	"explore":      {"explore.html", "cards.html", "bar.html"},
	"exploreindex": {"exploreindex.html", "cards.html", "bar.html"},
	"list":         {"list.html", "cards.html", "bar.html"},
	"star":         {"cards.html", "bar.html"},
	"person":       {"person.html", "cards.html", "bar.html"},
	"search":       {"search.html", "cards.html", "bar.html"},
	"title":        {"title.html", "panel.html", "cards.html", "bar.html", "trailer.html", "rows.html"},
	"requests":     {"requests.html", "grid.html", "cards.html", "bar.html"},
	"delete":       {"delete.html"},
	"link":         {"link.html"},
	"cancel":       {"cancel.html"},
	"failed":       {"failed.html"},
	"resolve":      {"resolve.html"},
	"releases":     {"releases.html"},
	"torrent":      {"torrent.html"},
	"orphans":      {"orphans.html"},
	"orphanremove": {"orphanremove.html"},
	"orphanlink":   {"orphanlink.html"},
	"status":       {"status.html"},
	"error":        {"error.html"},
	"downloads":    {"downloads.html", "dlparts.html"},
	"dldetail":     {"dldetail.html", "dlparts.html"},
	"dlremove":     {"dlremove.html"},
	"dladd":        {"dladd.html"},
	"dlcollega":    {"dlcollega.html"},
	"settings":     {"settings.html", "copystate.html"},
	"restart":      {"restart.html"},
	"welcome":      {"welcome.html"},
	"backup":       {"backup.html", "copystate.html"},
	"refill":       {"refill.html"},
	"restore":      {"restore.html"},
	"restorecheck": {"restorecheck.html"},
	"folders":      {"folders.html"},
	"cercatorrent": {"cercatorrent.html"},
	"indexers":     {"indexers.html"},
}

// loadTemplates parses the pages. settingsOn tells whether the Settings
// page is there (Options.Settings) and browseOn whether «Cerca torrent» is
// (Options.TorrentBrowser): the menu links to them only then. now is the look
// of the moment, asked once for each page.
func loadTemplates(fsys fs.FS, now func() look, settingsOn, browseOn, indexersOn, playerOn bool) (map[string]*template.Template, error) {
	funcs := template.FuncMap{
		"cut":          view.CutValue,
		"settingsOn":   func() bool { return settingsOn },
		"browseOn":     func() bool { return browseOn },
		"indexersOn":   func() bool { return indexersOn },
		"playerOn":     func() bool { return playerOn },
		"when":         view.When,
		"units":        view.KeepUnits,
		"pieces":       view.LoadPieces,
		"percent":      view.Percent,
		"poster":       posterURL,
		"posterSet":    posterSet,
		"posterHero":   posterHeroURL,
		"backdrop":     backdropURL,
		"backdropFull": backdropFullURL,
		"profile":      profileURL,
		"kindLabel":    kindLabel,
		"itemName":     view.ItemName,
		"stateLabel":   view.StateLabel,
		"join":         strings.Join,
		"stars":        func(v float64) string { return strings.Replace(fmt.Sprintf("%.1f", v), ".", ",", 1) },
		"logo":         func(p string) string { return tmdb.ImageURL(p, "w92") },
		"year":         func(t time.Time) string { return t.Format("2006") },
		"day":          day,
		"exploreHref":  exploreHref,
		"appName":      func() string { return AppName },
		"look":         now,
		"logo2":        func(name string) string { return logoFile(fsys, name) },
		"split":        strings.Fields,
		// ixsetting is a setting of the Indexer page with the prefix of
		// its id (a page has the form of the add and one per row).
		"ixsetting":   func(id string, f view.IndexerSetting) map[string]any { return map[string]any{"ID": id, "F": f} },
		"actLabel":    actLabel,
		"relform":     relForm,
		"choosepath":  func(id int64, t *view.ToChoose) string { return itemListPath(id, t.Season, t.Episode) },
		"copyform":    copyForm,
		"copylabel":   copyLabel,
		"failedforms": failedForms,
	}
	pages := map[string]*template.Template{}
	for name, files := range pageFiles {
		t := template.New(name).Funcs(funcs)
		for _, f := range append([]string{"layout.html"}, files...) {
			body, err := fs.ReadFile(fsys, path.Join("templates", f))
			if err != nil {
				return nil, fmt.Errorf("read template %s: %w", f, err)
			}
			if _, err := t.New(f).Parse(string(body)); err != nil {
				return nil, fmt.Errorf("parse template %s: %w", f, err)
			}
		}
		if _, err := t.New("player.html").Parse(playerweb.Template()); err != nil {
			return nil, fmt.Errorf("parse the window of the player: %w", err)
		}
		pages[name] = t
	}
	return pages, nil
}

// day is a date as people read it in Italy.
func day(t time.Time) string { return t.Format("02/01/2006") }

func posterURL(p string) string { return tmdb.ImageURL(p, "w342") }

// posterHeroURL is the poster for the hero on a phone, which has three pixels to a point.
func posterHeroURL(p string) string { return tmdb.ImageURL(p, "w780") }

// posterSet lists the sizes of a poster for the browser to pick from.
func posterSet(p string) string {
	if p == "" {
		return ""
	}
	return fmt.Sprintf("%s 185w, %s 342w, %s 500w", tmdb.ImageURL(p, "w185"), tmdb.ImageURL(p, "w342"), tmdb.ImageURL(p, "w500"))
}

func backdropURL(p string) string { return tmdb.ImageURL(p, "w1280") }

// backdropFullURL is the picture as TMDB has it, for the hero on a screen wider than 1280 px.
func backdropFullURL(p string) string { return tmdb.ImageURL(p, "original") }
func profileURL(p string) string      { return tmdb.ImageURL(p, "w185") }

func kindLabel(k any) string {
	switch fmt.Sprint(k) {
	case string(tmdb.KindMovie):
		return "Film"
	case string(tmdb.KindShow):
		return "Serie"
	}
	return ""
}

// render writes a page, or a named fragment of it when block is not empty.
// The page is built first, so that an error in a template never leaves half
// a page written.
func (s *Server) render(w http.ResponseWriter, status int, page, block string, data any) {
	pages := s.pages
	if pages == nil { // development: the files as they are now
		var err error
		if pages, err = loadTemplates(s.files, s.look, s.opt.Settings != nil, s.opt.TorrentBrowser != nil, s.opt.Indexers != nil, s.opt.Player != nil); err != nil {
			s.log.Error("parse templates", "err", err)
			http.Error(w, "Errore nei template: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}
	t := pages[page]
	name := "layout"
	if block != "" {
		name = block
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Error("render", "page", page, "block", block, "err", err)
		http.Error(w, "Errore nella pagina.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// fingerprint is the short hash of a fragment as it is rendered with an empty
// fingerprint (the FP field of its data): the block that polls itself carries
// it (data-fp), sends it back with every poll (fp), and the server answers 204
// when what it would render is what the page already shows. It is "" if the
// fragment cannot be rendered (then there is no 204, only the plain answer).
func (s *Server) fingerprint(page, block string, data any) string {
	pages := s.pages
	if pages == nil { // development: the files as they are now
		var err error
		if pages, err = loadTemplates(s.files, s.look, s.opt.Settings != nil, s.opt.TorrentBrowser != nil, s.opt.Indexers != nil, s.opt.Player != nil); err != nil {
			return ""
		}
	}
	var buf bytes.Buffer
	if err := pages[page].ExecuteTemplate(&buf, block, data); err != nil {
		s.log.Error("fingerprint", "page", page, "block", block, "err", err)
		return ""
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:8])
}

// unchanged answers 204 (nothing to swap) when the poll carries the
// fingerprint of the fragment that is rendered now; false otherwise.
func unchanged(w http.ResponseWriter, r *http.Request, fp string) bool {
	if fp == "" || r.URL.Query().Get("fp") != fp {
		return false
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

// userMessage is the sentence the person reads for an error and the status
// of the answer. The technical detail (URLs, paths) goes to the log only, and
// nothing in it can carry a secret.
func userMessage(err error) (string, int) {
	switch {
	case errors.Is(err, tmdb.ErrNoToken):
		return "TMDB_READ_TOKEN non è impostato.", http.StatusServiceUnavailable
	case errors.Is(err, tmdb.ErrNotFound):
		return "Titolo non trovato su TMDB.", http.StatusNotFound
	case errors.Is(err, store.ErrNotFound):
		return "Richiesta non trovata.", http.StatusNotFound
	case errors.Is(err, requests.ErrNotShow):
		return "Si seguono solo le serie.", http.StatusBadRequest
	}
	if msg, ok := view.FetchMessage(err); ok {
		return msg, http.StatusBadGateway
	}
	if msg, ok := app.EngineDownMessage(err); ok {
		return msg, http.StatusBadGateway
	}
	if msg, ok := svcerr.Message(err); ok {
		return msg, http.StatusBadGateway
	}
	return "Errore imprevisto (vedi il log).", http.StatusInternalServerError
}

// fail answers an error: a page, or for htmx a notice at the top of the
// page, so that the fragment being updated is left as it is. A request the
// browser left (a new click, the page closed) is not an error of ours: an
// INFO line, and nothing written to nobody.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil && errors.Is(err, context.Canceled) {
		s.log.Info("web request left by the client", "path", r.URL.Path, "err", err)
		return
	}
	msg, status := userMessage(err)
	if status >= 500 {
		s.log.Warn("web request failed", "path", r.URL.Path, "err", err)
	}
	s.failWith(w, r, status, msg)
}

func (s *Server) failWith(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "#avvisi")
		w.Header().Set("HX-Reswap", "innerHTML")
		w.Header().Set("HX-Reselect", ".notice") // not the hx-select of the button that asked, which looks for its own box (R22b)
		s.renderFragment(w, status, "error", "notice", msg)
		return
	}
	s.render(w, status, "error", "", errorPage{base: base{Title: "Errore", Root: root(r), Bare: s.first}, Message: msg, Status: status, Back: s.titleOf(r)})
}

// errorPage is the page of an error. Back is the page of the title the
// request was about, when it is known: the page leads there as well as home
// (R22c).
type errorPage struct {
	base
	Message string
	Status  int
	Back    string
}

// titleOf is the address of the page of the title a request is about, when
// it is known: from the address of the title itself (/titolo/{kind}/{id}…) or
// from the request (/richieste/{id}/…); "" when it is not, and on a page that
// is about none.
func (s *Server) titleOf(r *http.Request) string {
	if kind := tmdb.Kind(r.PathValue("kind")); kind.Valid() {
		if id, err := strconv.Atoi(r.PathValue("id")); err == nil && id > 0 {
			return fmt.Sprintf("titolo/%s/%d", kind, id)
		}
	}
	if s.opt.Store == nil || !strings.HasPrefix(r.URL.Path, "/richieste/") {
		return ""
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return ""
	}
	req, err := s.opt.Store.Request(r.Context(), id)
	if err != nil {
		return ""
	}
	return backOf(req)
}

func (s *Server) renderFragment(w http.ResponseWriter, status int, page, block string, data any) {
	s.render(w, status, page, block, data)
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.failWith(w, r, http.StatusNotFound, "Pagina non trovata.")
}

// logoFile is the address of a logo that was put in static/ (logo-NAME.svg,
// .png or .webp), or "" while there is none: the pages leave a place for it
// and show it when the file arrives, without any change to the code.
func logoFile(fsys fs.FS, name string) string {
	for _, ext := range []string{".svg", ".png", ".webp"} {
		file := "static/logo-" + name + ext
		if st, err := fs.Stat(fsys, file); err == nil && !st.IsDir() {
			return file
		}
	}
	return ""
}

// relFormData is what the template "relform" of the page of the releases
// needs: the page (address, item, limit), the release and the label.
type relFormData struct {
	Page  releasesPage
	Form  releaseForm
	Label string
}

// copyForm is the form of «Usa questa» of one copy of a group (message
// 470): that copy, not the first one of the group.
func copyForm(r releaseRow) releaseForm {
	return releaseForm{ReleaseID: r.ID, Title: r.Title, Indexer: r.Indexer, Accept: r.Status != "accepted"}
}

// copyLabel is the label of the button of a copy.
func copyLabel(r releaseRow) string {
	if r.Status == "accepted" {
		return "Usa questa copia"
	}
	return "Accetta comunque questa copia"
}

// relForm builds the data of a form of «Usa questa» outside the table: the
// red notice of a release not fetched (Riprova, Prova la successiva).
func relForm(p releasesPage, f any, label string) relFormData {
	d := relFormData{Page: p, Label: label}
	switch f := f.(type) {
	case releaseForm:
		d.Form = f
	case *releaseForm:
		d.Form = *f
	}
	return d
}

// failedFormsData is what the template "failedforms" needs: the page and the
// grab of the failed import of the row (message 389, G1-4).
type failedFormsData struct {
	Page releasesPage
	Grab int64
}

// failedForms builds the data of the ways out of the failed import of row.
func failedForms(p releasesPage, row releaseRow) failedFormsData {
	return failedFormsData{Page: p, Grab: row.Failed}
}
