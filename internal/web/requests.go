package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// jobView is the last search by hand of a request, as the panel shows it.
type jobView struct {
	Running bool
	Failed  bool
	Note    bool // a sentence, not the outcome of a search
	Summary string
	At      string // «Ricerca delle 14:05» (view.SearchHeading)
}

// seasonRow is a season of a requested show with where it stands.
// panel is the state of a request on the page of its title: the badge, the
// downloads, the seasons and the actions. It is refreshed by itself.
type panel struct {
	Row  view.Row
	Live view.Live
	// Status is the one status of the request (view.PanelState, R11), in
	// place of the badge, the phase, the line of the downloads and its note.
	Status string
	// StatusKey is the kind of the status, the colour of its frame: the
	// same as its badge (R18b).
	StatusKey view.BadgeKey
	// Resolve is where the status «Import non riuscito», a button then, leads:
	// «Risolvi…» of the oldest grab whose import failed (message 420, U2);
	// empty for any other status.
	Resolve string
	// HasTorrent: a torrent of the request is in the Download section, which
	// «Vai al download» shows filtered on it (R19).
	HasTorrent bool
	Fast       bool // a download is in progress: the panel refreshes every second
	Seasons    []view.SeasonRow
	// Specials is the row «Speciali» (season 0), closed, when the show has
	// episodes of season 0 saved; nil otherwise. It opens into their list
	// (seasonEpisodes), loaded when it is opened.
	Specials *openSeason
	// SpecialsReading: the specials were never read and TMDB is being asked
	// in the background; the row says so until the panel refreshes with them.
	SpecialsReading bool
	// SeasonDelete: each season asked for can be deleted on its own, with
	// more than one season (the only one is «Elimina tutto»). For a show
	// followed from the season or from one before it, the page of the plan
	// asks what to do with the following (D43).
	SeasonDelete bool
	// SeasonActions: the table has the column of the actions, for «Elimina»
	// (SeasonDelete) or for «Risolvi…» of a season whose import failed.
	SeasonActions bool
	IsShow        bool
	// OnlyFollows: a show with no season asked for (a request that only
	// follows): there is nothing to search, so the panel has no row of actions;
	// the request goes with the second touch of «Segui».
	OnlyFollows bool
	// OnlyList: a show with everything already sent. A search for each season
	// would cost too much, so there is no «Cerca ora»: in «Release trovate» one
	// chooses the season to search again (message 518).
	OnlyList  bool
	Job       *jobView
	CanSearch bool
	Notice    string
	// Choose are the lines that lead to a list to choose from, of a title by
	// hand (message 684).
	Choose []chooseLine
	// Details are the notes of «Dettagli», beside the status (message 662);
	// Waiting: one of them waits for something, the amber dot.
	Details []view.TitleNote
	Waiting bool
	// DetailsFP is the fingerprint of the part with «Dettagli» and the link to
	// the downloads («panelmore»), as TableFP.
	DetailsFP string
	// Replacements are the notes of a replacement that waits or did not
	// happen, «title: note», one per grab (view.ReplacementNotes, D36).
	Replacements []string
	// TableFP is the fingerprint of the part with the table and the actions
	// («paneltable») as it is rendered with TableFP empty (data-fp): that
	// part is not swapped when it would be the same.
	TableFP string
}

func (s *Server) buildPanel(ctx context.Context, id int64) (*panel, error) {
	row, lv, err := view.LoadRow(ctx, s.opt.Store, id, s.fetch, s.jobs.running(id), s.opt.Config.Scheduler, s.maxResolution)
	if err != nil {
		return nil, err
	}
	p := &panel{Row: row, Live: lv, Fast: lv.Downloading(row.Grabs), IsShow: row.Request.Kind == string(tmdb.KindShow), OnlyList: onlyList(row), CanSearch: s.canSearch()}
	st := s.requestState(row, lv)
	p.Status, p.StatusKey = st.Text, st.Key
	if g := view.FirstFailed(row.Grabs); g > 0 && st.Key == view.BadgeImportFail {
		p.Resolve = resolvePath(row.Request.ID, g)
	}
	p.HasTorrent = s.hasTorrent(ctx, row.Request.ID)
	if p.Choose, err = s.chooseLines(ctx, row, st); err != nil {
		return nil, err
	}
	p.Replacements = view.ReplacementNotes(row.Grabs)
	if p.IsShow {
		var sp *view.SeasonRow
		if p.Seasons, sp, err = s.seasonRows(ctx, row); err != nil {
			return nil, err
		}
		if sp != nil {
			p.Specials = &openSeason{RequestID: row.Request.ID, Row: *sp}
		} else {
			p.SpecialsReading = s.specialsPending(ctx, row.Request)
		}
		asked := 0
		for _, sr := range p.Seasons {
			if sr.Asked {
				asked++
			}
			p.SeasonActions = p.SeasonActions || sr.Failed > 0 || sr.ToChoose != nil
		}
		p.SeasonDelete = asked > 1
		p.SeasonActions = p.SeasonActions || p.SeasonDelete
		p.OnlyFollows = asked == 0
	}
	if jb, ok := s.jobs.get(id); ok {
		p.Job = &jobView{Running: jb.State == jobRunning, Failed: jb.State == jobFailed, Note: jb.State == jobNote, Summary: jb.Summary}
		if !jb.Finished.IsZero() {
			p.Job.At = view.SearchHeading(jb.Finished, s.opt.Now())
		}
	}
	p.Details = view.TitleNotes(row, s.opt.Now())
	p.Waiting = slices.ContainsFunc(p.Details, func(n view.TitleNote) bool { return n.Waiting })
	p.TableFP, p.DetailsFP = s.fingerprint("title", "paneltable", p), s.fingerprint("title", "panelmore", p)
	return p, nil
}

// requestStatusText is the one status of a request (view.PanelState), the same in
// its panel and on its card of «Richieste» (R16).
func (s *Server) requestStatusText(row view.Row, lv view.Live) string {
	return s.requestState(row, lv).Text
}

// requestState is the status of a request with the kind of its badge
// (view.PanelState).
func (s *Server) requestState(row view.Row, lv view.Live) view.State {
	return view.PanelState(view.PanelIn{Row: row, Live: lv, Schedules: row.Schedules, SchedulerOn: s.opt.Config.Scheduler,
		Searching: s.jobs.running(row.Request.ID), Offline: s.offlineName()})
}

// offlineName is the downloader in the words «… offline» of the status of
// a request: "motore" for the embedded engine, its name for the others
// ("qBittorrent").
func (s *Server) offlineName() string {
	if d, ok := s.opt.Torrents.(download.Describer); ok && d.Kind() == "embedded" {
		return "motore"
	}
	return download.Label(s.opt.Torrents)
}

// seasonRows is the table of the seasons of a show (view.SeasonRows), from
// the episodes, items, imports and downloads of its request, and the row of
// its specials (season 0) when it has episodes of it saved.
func (s *Server) seasonRows(ctx context.Context, row view.Row) ([]view.SeasonRow, *view.SeasonRow, error) {
	eps, err := s.opt.Store.Episodes(ctx, row.Request.ID)
	if err != nil {
		return nil, nil, err
	}
	imports, err := s.opt.Store.Imports(ctx, row.Request.ID)
	if err != nil {
		return nil, nil, err
	}
	seasons, err := s.opt.Store.Seasons(ctx, row.Request.ID)
	if err != nil {
		return nil, nil, err
	}
	rows, years := view.SeasonRows(eps, row.Items, imports, row.Grabs), view.SeasonYears(seasons, eps)
	for i := range rows {
		rows[i].Year = years[rows[i].Number]
	}
	view.MarkToChoose(rows, row.ToChoose)
	if sp, ok := view.SeasonRowOf(view.SpecialsNumber, eps, row.Items, imports, row.Grabs); ok && sp.Total > 0 {
		return rows, &sp, nil
	}
	return rows, nil, nil
}

// openSeason is a row of the table of the seasons that opens into the list
// of its episodes: «Speciali — 80 (3 in libreria)». The list is not in the
// panel: it is asked for (seasonEpisodes) when the row is opened. It is made
// for any season number; for now only the specials have it. Without a request
// (RequestID 0) it is the row of the page of a show of TMDB, TitleID its id:
// its list (titleSeasonList) has no states, only the names.
type openSeason struct {
	RequestID int64
	TitleID   int
	Row       view.SeasonRow
}

// OpenSeason is the list a season of the table opens into, under its row (D50).
func (p *panel) OpenSeason(sr view.SeasonRow) openSeason {
	return openSeason{RequestID: p.Row.Request.ID, Row: sr}
}

// SummaryText is the line of the row: «Speciali — 80 (3 in libreria)» for a
// request, «Speciali — 12 puntate» for a title with no request.
func (o openSeason) SummaryText() string {
	if o.RequestID == 0 {
		return fmt.Sprintf("%s — %d %s", view.SeasonName(o.Row.Number), o.Row.Total, plural(o.Row.Total, "puntata", "puntate"))
	}
	return o.Row.Summary()
}

// ID is the id of the row, and of its list, in the page.
func (o openSeason) ID() string { return fmt.Sprintf("stagione-%d", o.Row.Number) }

// ListID is the id of the list of the episodes.
func (o openSeason) ListID() string { return o.ID() + "-episodi" }

// Src is the address of the list of the episodes.
func (o openSeason) Src() string {
	if o.RequestID == 0 {
		return titleSeasonSrc(o.TitleID, o.Row.Number)
	}
	return fmt.Sprintf("richieste/%d/stagione/%d/episodi", o.RequestID, o.Row.Number)
}

// seasonList is the list of the episodes of a season, or its first part.
type seasonList struct {
	openSeason
	Lines []spLine
	More  int    // the episodes not shown yet
	All   string // address of the whole list, when there are more
	Empty string // what to say when there is no episode (never for a request)
}

// spLine is an episode of the list, with the address of its search in «Cerca
// torrent».
type spLine struct {
	view.EpisodeLine
	Browse string      // by the name of the episode (by its code when it has none)
	Choose *chooseLine // the list to choose its release from
	Watch  string      // how the player names its file; empty when it is not to watch
	// Delete is the address of the delete of the special (its plan page; the
	// plan of the whole request for the only special of a request); empty
	// where nothing was sent or imported, and in the list of a title with no
	// request.
	Delete string
}

// firstEpisodes is how many episodes the list shows before «Mostra tutti».
const firstEpisodes = 20

// seasonEpisodes answers the list of the episodes of a season of a show (the
// specials are season 0),
// the part of the page that a closed row loads when it is opened: the first
// 20, and «Mostra tutti» (?tutti=1) for the rest. It reads names from TMDB
// (not saved) and states from the database, like the panel. Read only.
func (s *Server) seasonEpisodes(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		s.failWith(w, r, http.StatusNotFound, "Stagione non trovata.")
		return
	}
	ctx := r.Context()
	row, _, err := view.LoadRow(ctx, s.opt.Store, id, s.fetch, s.jobs.running(id), s.opt.Config.Scheduler, s.maxResolution)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if row.Request.Kind != string(tmdb.KindShow) {
		s.failWith(w, r, http.StatusNotFound, "Stagione non trovata.")
		return
	}
	eps, err := s.opt.Store.Episodes(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	imports, err := s.opt.Store.Imports(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sr, ok := view.SeasonRowOf(n, eps, row.Items, imports, row.Grabs)
	if !ok || sr.Total == 0 {
		s.failWith(w, r, http.StatusNotFound, "Stagione non trovata.")
		return
	}
	files := s.watchFiles(ctx, row.Request)
	// The names are not saved: TMDB gives them (cached). Without them the
	// list is still there, with the numbers.
	names := map[int]string{}
	if sd, err := s.opt.TMDB.Season(ctx, row.Request.TMDBID, n); err != nil {
		if ctx.Err() != nil {
			s.fail(w, r, ctx.Err())
			return
		}
		s.log.Warn("names of the episodes not read from TMDB", "request", id, "season", n, "err", err)
	} else {
		for _, e := range sd.Episodes {
			names[e.Number] = e.Name
		}
	}
	lines := view.SeasonEpisodes(n, eps, names, imports, row.Grabs, s.opt.Now())
	view.MarkEpisodesToChoose(lines, n, row.ToChoose)
	shown := make([]spLine, len(lines))
	for i := range lines {
		q := row.Request.Title + " " + lines[i].Code // an episode of a season: «Titolo S02E03»
		if n == view.SpecialsNumber {
			lines[i].Text = requests.SpecialText(row.Request.Title, lines[i].Name)
			if q = lines[i].Text; q == "" { // no name to search by: the code, as «prova come»
				q = row.Request.Title + " " + lines[i].Code
			}
		}
		shown[i] = spLine{EpisodeLine: lines[i], Browse: browseEpisodeHref(id, n, lines[i].Number, q)}
		shown[i].Choose = toChooseLine(id, lines[i].ToChoose)
		if f, ok := view.FileOf(files, n, lines[i].Number); ok {
			shown[i].Watch = f.Ref
		}
		if n == view.SpecialsNumber && requests.SpecialHasWork(row.Grabs, imports, lines[i].Number) {
			if requests.CanDeleteSpecial(row.Items, row.Grabs, imports, lines[i].Number) {
				shown[i].Delete = fmt.Sprintf("richieste/%d/elimina?speciale=%d", id, lines[i].Number)
			} else {
				// The only special of the request (PlanSpecial refuses it, ErrLastSpecial):
				// «Elimina» leads to the plan of the whole request.
				shown[i].Delete = fmt.Sprintf("richieste/%d/elimina", id)
			}
		}
	}
	l := seasonList{openSeason: openSeason{RequestID: id, Row: sr}, Lines: shown}
	if r.URL.Query().Get("tutti") != "1" && len(shown) > firstEpisodes {
		l.More = len(shown) - firstEpisodes
		l.Lines = shown[:firstEpisodes]
		l.All = l.Src() + "?tutti=1"
	}
	s.render(w, http.StatusOK, "title", "seasonlist", l)
}

// titleSeasonSrc is the address of the list of the episodes of a season of a
// show with no request: «speciali» for the specials, the general one for
// the others.
func titleSeasonSrc(tmdbID, season int) string {
	if season == view.SpecialsNumber {
		return fmt.Sprintf("titolo/tv/%d/speciali", tmdbID)
	}
	return fmt.Sprintf("titolo/tv/%d/stagione/%d/episodi", tmdbID, season)
}

// titleSpecials answers the list of the specials of a show (GET
// /titolo/tv/{id}/speciali).
func (s *Server) titleSpecials(w http.ResponseWriter, r *http.Request) {
	s.titleSeasonList(w, r, view.SpecialsNumber)
}

// titleSeason answers the list of a season of a show (GET
// /titolo/tv/{id}/stagione/{n}/episodi).
func (s *Server) titleSeason(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		s.failWith(w, r, http.StatusNotFound, "Stagione non trovata.")
		return
	}
	s.titleSeasonList(w, r, n)
}

// titleExplore answers the list of the season the menu of «Esplora le
// puntate» says (GET /titolo/tv/{id}/esplora?stagione=N): the same as the
// address of the season, which a menu cannot write by itself; with no season
// (the first entry of the menu, «Scegli una stagione») the answer is empty.
func (s *Server) titleExplore(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("stagione") == "" {
		// «Scegli una stagione»: the menu starts there, and choosing it again
		// closes the list (an empty answer takes the place of the list).
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		return
	}
	n, err := strconv.Atoi(r.URL.Query().Get("stagione"))
	if err != nil {
		s.failWith(w, r, http.StatusNotFound, "Stagione non trovata.")
		return
	}
	s.titleSeasonList(w, r, n)
}

// titleSeasonList answers the list of the episodes of a season of a show of
// the page of a title, with the same two links as the panel of a request for
// each one (to «Cerca torrent», for the show and not for a request): the first
// 20, and «Mostra tutti» (?tutti=1) for the rest. Read only: the names are
// those of TMDB (cached), nothing is saved, no state is told. A season with
// no episode on TMDB says so. The row that loads it (title page) is there for
// any show with specials on TMDB: it is lazy, and may say «Nessuno speciale».
func (s *Server) titleSeasonList(w http.ResponseWriter, r *http.Request, n int) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if !s.browseOn() || err != nil || id <= 0 || n < 0 {
		s.failWith(w, r, http.StatusNotFound, "Stagione non trovata.")
		return
	}
	ctx := r.Context()
	show, err := s.opt.TMDB.Show(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sd, err := s.opt.TMDB.Season(ctx, id, n)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	eps := slices.Clone(sd.Episodes)
	slices.SortFunc(eps, func(a, b tmdb.Episode) int { return a.Number - b.Number })
	shown := make([]spLine, 0, len(eps))
	for _, e := range eps {
		l := view.EpisodeLine{Number: e.Number, Code: fmt.Sprintf("S%02dE%02d", n, e.Number), Name: e.Name}
		if !e.AirDate.IsZero() {
			l.Air = e.AirDate.Format("02/01/2006")
		}
		q := show.Title + " " + l.Code // an episode of a season: «Titolo S02E03»
		if n == view.SpecialsNumber {
			l.Text = requests.SpecialText(show.Title, l.Name)
			if q = l.Text; q == "" { // no name to search by: the code, as «prova come»
				q = show.Title + " " + l.Code
			}
		}
		shown = append(shown, spLine{EpisodeLine: l, Browse: browseTitleHref(id, n, e.Number, q)})
	}
	l := seasonList{openSeason: openSeason{TitleID: id, Row: view.SeasonRow{Number: n, Total: len(shown)}}, Lines: shown}
	if len(shown) == 0 {
		l.Empty = "Nessuna puntata."
		if n == view.SpecialsNumber {
			l.Empty = "Nessuno speciale."
		}
	}
	if r.URL.Query().Get("tutti") != "1" && len(shown) > firstEpisodes {
		l.More = len(shown) - firstEpisodes
		l.Lines = shown[:firstEpisodes]
		l.All = l.Src() + "?tutti=1"
	}
	s.render(w, http.StatusOK, "title", "seasonlist", l)
}

// ---- «Libreria», the list of the requests: the addresses and the keys of the
// filters are those of when it was «Richieste»

const (
	filterAll      = "tutte"
	filterRunning  = "in-corso"
	filterDone     = "completate"
	filterProblems = "problemi"
	filterChoose   = "da-scegliere"
)

type gridTab struct {
	Key   string
	Label string
	Count int
}

type requestsPage struct {
	base
	Grid
}

// Grid is the grid of requests with its filters.
type Grid struct {
	Filter string
	Tabs   []gridTab
	Cards  []requestCard
	// FP is the fingerprint of the grid as it is rendered with FP empty (data-fp).
	FP string
}

type requestCard struct {
	Row    view.Row
	Choose *chooseLine // what there is to choose, by hand
	Status string      // the same as in the panel of the request (R16): the title of the badge
}

func normalizeFilter(f string) string {
	switch f {
	case filterRunning, filterDone, filterProblems, filterChoose:
		return f
	}
	return filterAll
}

func (s *Server) buildGrid(r *http.Request, filter string) (Grid, error) {
	l, err := s.list(r.Context())
	if err != nil {
		return Grid{}, err
	}
	filter = normalizeFilter(filter)
	g := Grid{Filter: filter}
	counts := map[string]int{filterAll: len(l.Rows)}
	for _, row := range l.Rows {
		switch row.Group() {
		case view.GroupRunning:
			counts[filterRunning]++
		case view.GroupDone:
			counts[filterDone]++
		case view.GroupProblem:
			counts[filterProblems]++
		}
		// Across the others: a show may have a season on its way and one to choose.
		if len(row.ToChoose) > 0 {
			counts[filterChoose]++
		}
		if filter == filterAll || filter == groupFilter(row.Group()) || filter == filterChoose && len(row.ToChoose) > 0 {
			g.Cards = append(g.Cards, requestCard{Row: row, Status: s.requestStatusText(row, l.Live), Choose: toChooseLine(row.Request.ID, view.ToChooseOf(row.ToChoose))})
		}
	}
	for _, t := range []gridTab{{filterAll, "Tutti", 0}, {filterDone, "Disponibili", 0}, {filterRunning, "In arrivo", 0}, {filterProblems, "Problemi", 0}, {filterChoose, "Da scegliere", 0}} {
		if t.Key == filterChoose && counts[t.Key] == 0 && filter != filterChoose {
			continue // only for who chooses by hand
		}
		t.Count = counts[t.Key]
		g.Tabs = append(g.Tabs, t)
	}
	g.FP = s.fingerprint("requests", "grid", g)
	return g, nil
}

// onlyList reports whether a request is a show with every season asked for
// already sent.
func onlyList(row view.Row) bool {
	return row.Request.Kind == string(tmdb.KindShow) && requests.NothingToSearch(row.Request, row.Items)
}

func groupFilter(g view.Group) string {
	switch g {
	case view.GroupDone:
		return filterDone
	case view.GroupProblem:
		return filterProblems
	}
	return filterRunning
}

func (s *Server) requestList(w http.ResponseWriter, r *http.Request) {
	g, err := s.buildGrid(r, r.URL.Query().Get("filtro"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, http.StatusOK, "requests", "", requestsPage{base{Title: "Libreria", Root: root(r), Nav: "richieste"}, g})
}

func (s *Server) requestGrid(w http.ResponseWriter, r *http.Request) {
	g, err := s.buildGrid(r, r.URL.Query().Get("filtro"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if unchanged(w, r, g.FP) {
		return
	}
	s.render(w, http.StatusOK, "requests", "grid", g)
}

// requestID reads the id in the address; false after answering.
func (s *Server) requestID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Richiesta non trovata.")
		return 0, false
	}
	return id, true
}

// requestRedirect is the address of a request by its id: it goes to the page
// of its title.
func (s *Server) requestRedirect(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	req, err := s.opt.Store.Request(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, fmt.Sprintf("titolo/%s/%d", req.Kind, req.TMDBID))
}

// requestStatus is the panel of a request, asked again every few seconds.
func (s *Server) requestStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	if part := r.URL.Query().Get("parte"); part != "" && isHTMX(r) {
		s.respondPanelPart(w, r, id, part)
		return
	}
	s.respondPanel(w, r, id, "")
}

// panelParts are the parts of the panel that refresh themselves, by the
// value of «parte» in their address: the status, every second while a
// torrent downloads, «Dettagli» with the link to the downloads and the table
// with the actions, which answer 204 when they would be the same. Without «parte» the answer is the whole panel, as
// for a page that was open before the panel had parts.
var panelParts = map[string]string{"stato": "panelstate", "dettagli": "panelmore", "tabella": "paneltable"}

// respondPanelPart answers the poll of one part of the panel of a request.
func (s *Server) respondPanelPart(w http.ResponseWriter, r *http.Request, id int64, part string) {
	block, ok := panelParts[part]
	if !ok {
		s.failWith(w, r, http.StatusBadRequest, "Parte del pannello sconosciuta.")
		return
	}
	pn, err := s.buildPanel(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if block == "paneltable" && unchanged(w, r, pn.TableFP) || block == "panelmore" && unchanged(w, r, pn.DetailsFP) {
		return
	}
	s.render(w, http.StatusOK, "title", block, pn)
}

// respondPanel answers an action on a request: its panel, or the page of the
// title for a plain form.
func (s *Server) respondPanel(w http.ResponseWriter, r *http.Request, id int64, notice string) {
	if !isHTMX(r) {
		req, err := s.opt.Store.Request(r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		redirect(w, r, fmt.Sprintf("titolo/%s/%d", req.Kind, req.TMDBID))
		return
	}
	pn, err := s.buildPanel(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pn.Notice = notice
	s.render(w, http.StatusOK, "title", "panel", pn)
}

// requestSearchNow starts the search of a request in the background: a
// search asks every indexer and takes minutes.
func (s *Server) requestSearchNow(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requestID(w, r)
	if !ok {
		return
	}
	req, err := s.opt.Store.Request(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.canSearch() {
		s.failWith(w, r, http.StatusServiceUnavailable, "Prowlarr non è configurato: non si può cercare.")
		return
	}
	if req.Kind == string(tmdb.KindMovie) {
		items, err := s.opt.Store.Items(r.Context(), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if requests.NothingToSearch(req, items) {
			// Already taken: the list is made again, nothing is sent or replaced (message 518).
			s.startResearch(id, itemKey{}, "Film", req.ByHand, true)
			s.respondPanel(w, r, id, "")
			return
		}
	}
	how := summaryOf{auto: s.opt.Config.Scheduler,
		byHand: req.ByHand, waitsNew: req.Kind == string(tmdb.KindShow) && req.Followed && !view.ShowEnded(req.TMDBStatus)}
	s.startSearch(id, func(ctx context.Context) searchEnd {
		res, err := s.opt.Searcher.Search(ctx, id)
		if errors.Is(err, requests.ErrSearchStopped) {
			s.log.Info("search by hand from the web stopped by a delete of the request", "request", id)
			return searchEnd{stopped: true, sent: sentOf(res)}
		}
		if err != nil {
			msg, _ := userMessage(err)
			s.log.Warn("search by hand from the web failed", "request", id, "err", err)
			return searchEnd{summary: msg}
		}
		return searchEnd{summary: searchSummary(res, how), ok: true}
	})
	s.respondPanel(w, r, id, "")
}

// summaryOf is what the summary of a search by hand needs to know besides
// its result (R20g): whether the automatic searches run (auto: only then a
// sentence promises a search by itself, otherwise it says «Cerca ora»), and
// whether the request is a show followed and not over, waiting for new
// episodes.
type summaryOf struct {
	auto     bool
	waitsNew bool
	byHand   bool // the person chooses the releases (message 684)
}

// searchSummary says in a sentence what a search did, and which packs were
// found and not fetched (requests.Outcome.NotFetched): never «Nessuna
// release trovata» for them.
func searchSummary(res requests.Result, how summaryOf) string {
	if len(res.Outcomes) == 0 {
		switch {
		case how.waitsNew && how.auto:
			return "Niente da cercare ora: gli episodi nuovi si cercano quando escono."
		case how.waitsNew:
			return "Niente da cercare ora: quando escono episodi nuovi, usa «Cerca ora»."
		}
		return "Niente da cercare: tutto è già stato inviato."
	}
	text, none := sentSummary(res, how)
	if nf := notFetchedSummary(res, how); nf != "" {
		if none {
			return nf
		}
		return text + " " + nf
	}
	return text
}

// byHand is the end of a sentence that would promise a search by itself
// when the automatic searches are off (SCHEDULER=false).
const byHand = "riprova con «Cerca ora»."

// notFetchedSummary says which packs were accepted and not fetched, and
// when they are tried again (with the automatic searches off: «Cerca
// ora»); "" when none.
func notFetchedSummary(res requests.Result, how summaryOf) string {
	n := 0
	var from []string
	var at time.Time
	for _, o := range res.Outcomes {
		if o.NotFetched == 0 {
			continue
		}
		n += o.NotFetched
		for _, f := range o.From {
			if !slices.Contains(from, f) {
				from = append(from, f)
			}
		}
		if at.IsZero() || o.RetryAt.Before(at) {
			at = o.RetryAt
		}
	}
	if n == 0 {
		return ""
	}
	then := "si riprova alle " + at.Local().Format("15:04") + "."
	if !how.auto {
		then = byHand
	}
	return fmt.Sprintf("%d %s, ma %s %s dato il file: %s", n, plural(n, "pacchetto accettato", "pacchetti accettati"),
		requests.FromText(from), requests.NotGiven(len(from)), then)
}

// sentSummary says what a search sent; none reports that it found nothing.
// sentOf is how many releases a search sent.
func sentOf(res requests.Result) int {
	n := 0
	for _, o := range res.Outcomes {
		for _, p := range o.Picks {
			if p.Grab != nil {
				n++
			}
		}
	}
	return n
}

func sentSummary(res requests.Result, how summaryOf) (text string, none bool) {
	var sent, chosen int
	for _, o := range res.Outcomes {
		for _, p := range o.Picks {
			if p.Grab != nil {
				sent++
			} else {
				chosen++
			}
		}
	}
	choose := 0
	for _, o := range res.Outcomes {
		choose += o.ToChoose
	}
	switch {
	case choose > 0 && sent == 0 && chosen == 0:
		return fmt.Sprintf("%d %s da scegliere, non è stato inviato niente.", choose, plural(choose, "release adatta", "release adatte")), false
	case how.byHand && sent == 0 && chosen == 0:
		then := "si ricerca da sola più avanti"
		if !how.auto {
			then = "riprova con «Cerca ora»"
		}
		return "Nessuna release adatta: " + then + ". Le scartate, se ce ne sono, si possono scegliere da «Release trovate».", true
	case sent > 0 && chosen > 0:
		return fmt.Sprintf("%d %s; %d trovate e non inviate (vedi «Release trovate»).", sent, plural(sent, "release inviata", "release inviate"), chosen), false
	case sent > 0:
		return fmt.Sprintf("%d %s.", sent, plural(sent, "release inviata", "release inviate")), false
	case chosen > 0:
		then := "si riprova al prossimo giro."
		if !how.auto {
			then = byHand
		}
		return fmt.Sprintf("%d %s, ma l'invio non è riuscito: %s", chosen, plural(chosen, "release trovata", "release trovate"), then), false
	}
	if !how.auto {
		return "Nessuna release trovata: " + byHand, true
	}
	return "Nessuna release trovata: si riprova da sola più avanti.", true
}

func plural(n int, one, many string) string { return view.Plural(n, one, many) }

func (s *Server) requestFollow(follow bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.requestID(w, r)
		if !ok {
			return
		}
		svc := &requests.Service{Store: s.opt.Store, TMDB: s.opt.TMDB, Now: s.opt.Now, Log: s.log}
		var req store.Request
		var err error
		if follow {
			req, err = svc.SetFollowed(r.Context(), id, true)
		} else {
			// The second touch: a request that only follows goes away whole.
			req, _, err = svc.StopFollowing(r.Context(), id)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.respondFollow(w, r, req)
	}
}

// respondFollow answers «Segui la serie» and «Non seguire più» (R20b, R22b).
// From the page of the title, by htmx (the box asks for itself: its target
// is the form of the seasons), the answer is the page of the title again,
// of which the browser takes the box, the panel and the actions of the
// title, so that the page stays where it was (R22b); without htmx, the page
// of the title again, on the box of the following, with a 303, so that box
// and panel say the new state together. A request of htmx from a page of
// before (still open) gets the page reloaded.
func (s *Server) respondFollow(w http.ResponseWriter, r *http.Request, req store.Request) {
	if isHTMX(r) {
		if askedByTheBox(r) {
			s.renderTitle(w, r, tmdb.Kind(req.Kind), req.TMDBID, "")
			return
		}
		w.Header().Set("HX-Refresh", "true")
		w.WriteHeader(http.StatusOK)
		return
	}
	redirect(w, r, followBoxPath(req.TMDBID))
}

// followBox is the id of the form of the seasons of a show, the target of the
// requests of htmx of the box «Segui la serie» (R22b).
const followBox = "stagioni"

// askedByTheBox reports whether the request of htmx comes from the box
// «Segui la serie» of the page of a title: its target is the form of the
// seasons (htmx sends the id of the target in HX-Target).
func askedByTheBox(r *http.Request) bool { return r.Header.Get("HX-Target") == followBox }

// followBoxPath is the page of a show, on the box of the following.
func followBoxPath(tmdbID int) string { return fmt.Sprintf("titolo/tv/%d#stagioni", tmdbID) }

// hasTorrent reports whether a torrent of the request is in the list of the
// Download section: from the shared reading of that list (one a second),
// whose torrents already carry their request; never with qBittorrent, whose
// torrents that section does not list.
func (s *Server) hasTorrent(ctx context.Context, id int64) bool {
	c := s.opt.Downloads
	if c == nil {
		return false
	}
	items, err := s.dlSnap.get(ctx, c.Items, false)
	if err != nil {
		return false
	}
	for _, it := range items {
		if it.RequestID == id {
			return true
		}
	}
	return false
}
