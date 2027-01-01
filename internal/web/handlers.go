package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/find"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// fetch reads qBittorrent for the downloads still in progress, through the
// reading shared by every page.
func (s *Server) fetch(ctx context.Context, pending []store.Grab) view.Live {
	if s.live == nil || !view.AnyPending(pending) {
		return view.Live{Now: s.opt.Now}
	}
	return s.live.Get(ctx)
}

func (s *Server) list(ctx context.Context) (view.List, error) {
	return view.LoadList(ctx, s.opt.Store, s.fetch, s.jobs.running, s.opt.Config.Scheduler, s.maxResolution)
}

func (s *Server) canSearch() bool { return s.opt.Searcher != nil }

// card is a title as a poster in a grid, a row or the results of a search.
type card struct {
	Kind      tmdb.Kind
	ID        int
	Title     string
	Year      int
	Poster    string
	Rating    float64
	Badge     *view.Badge
	RequestID int64
	Bar       view.Bar // the download in progress, if any
	Listed    bool     // on the list of the person
	Unlist    bool     // the star takes the card off the page (the page of the list)
	OOB       bool     // the list button is an out-of-band swap
}

// cardCtx is what is known about titles from the person's side: the badge of
// the ones requested and which ones are on the list.
type cardCtx struct {
	Badges map[string]view.Badge
	Listed map[string]bool
}

// cardCtx reads the requests and the list once, for the cards of a page. What
// cannot be read is left out: the cards show without badge or star state.
func (s *Server) cardCtx(ctx context.Context) cardCtx {
	cc := cardCtx{}
	if l, err := s.list(ctx); err == nil {
		cc.Badges = badgeMap(l)
	}
	cc.Listed = s.listedSet(ctx)
	return cc
}

func cardOf(r tmdb.SearchResult, cc cardCtx) card {
	c := card{Kind: r.Kind, ID: r.ID, Title: r.Title, Year: r.Year, Poster: r.PosterPath, Rating: r.VoteAverage}
	key := badgeKey(string(r.Kind), r.ID)
	if b, ok := cc.Badges[key]; ok {
		c.Badge = &b
	}
	c.Listed = cc.Listed[key]
	return c
}

func badgeKey(kind string, id int) string { return kind + ":" + strconv.Itoa(id) }

func badgeMap(l view.List) map[string]view.Badge {
	m := map[string]view.Badge{}
	for _, row := range l.Rows {
		m[badgeKey(row.Request.Kind, row.Request.TMDBID)] = row.Badge
	}
	return m
}

func rowCard(row view.Row) card {
	b := row.Badge
	return card{Kind: tmdb.Kind(row.Request.Kind), ID: row.Request.TMDBID, Title: row.Request.Title, Year: row.Request.Year,
		Poster: row.Request.PosterPath, Badge: &b, RequestID: row.Request.ID, Bar: row.Bar}
}

// ---- home

// homePage is the home page: the person's own downloads and requests on top,
// then the showcase, whose rows each load by themselves.
type homePage struct {
	base
	Mine     mineData
	Watching watchRow
	Wait     *watchWait // in its place while the player gets ready
	Seed     uint32     // of this load: the hero and the rows agree on what is taken
	List     []listCard
	Rows     []rowData
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	m, err := s.mine(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pg := homePage{base: base{Title: "Home", Root: root(r), Nav: "home", Class: "home"}, Mine: m, Wait: s.homeWait(0), Watching: s.continuing(r.Context())}
	if cards, _, err := s.listCards(r.Context(), listLength, true); err != nil {
		s.log.Warn("watchlist not read", "err", err)
	} else {
		pg.List = cards
	}
	pg.Seed = rand.Uint32()
	for _, spec := range s.staticRows() {
		pg.Rows = append(pg.Rows, rowData{Key: spec.Key, Title: spec.Title, Seed: pg.Seed})
	}
	s.render(w, http.StatusOK, "home", "", pg)
}

// ---- search

const (
	suggestions   = 8  // titles in the box under the search field
	resultsWanted = 20 // titles the page tries to have before it stops reading pages of TMDB
	resultsPages  = 3  // pages of TMDB read at most for each kind
)

// option is a choice of a filter.
type option struct {
	Value    string
	Label    string
	Selected bool
}

// searchForm is the search as the page shows it back: the words and the
// filters in use, in one form that goes back to the same address.
type searchForm struct {
	Raw       string // what the person typed
	Query     find.Query
	Inferred  int    // a year taken out of the text; 0 if none
	NoYear    string // address that gives the year back to the text
	Reset     string // address of the same words with no filter
	Kinds     []option
	Langs     []option
	Orders    []option
	From, To  string
	ExactYear string // a year given in the address: the form carries it along
}

// parseSearch reads the search from the address. A year at the end of the
// text is a filter unless the person gave the year (or its absence) with the
// `anno` field.
func parseSearch(r *http.Request, now time.Time) searchForm {
	v := r.URL.Query()
	f := searchForm{Raw: strings.TrimSpace(v.Get("q"))}
	q := find.Query{Text: f.Raw, Order: v.Get("ordine")}
	switch v.Get("tipo") {
	case "film":
		q.Kind = tmdb.KindMovie
	case "serie":
		q.Kind = tmdb.KindShow
	}
	switch l := v.Get("lingua"); l {
	case find.LangIt, find.LangEn, find.LangOther:
		q.Lang = l
	}
	switch q.Order {
	case find.OrderPopularity, find.OrderNewest, find.OrderRating:
	default:
		q.Order = find.OrderRelevance
	}
	num := func(key string) int {
		n, err := strconv.Atoi(strings.TrimSpace(v.Get(key)))
		if err != nil || n < 1850 || n > 2200 {
			return 0
		}
		return n
	}
	q.Year, q.YearFrom, q.YearTo = num("anno"), num("da"), num("a")
	if q.Year > 0 {
		q.YearFrom, q.YearTo = 0, 0
		f.ExactYear = strconv.Itoa(q.Year)
	}
	if !v.Has("anno") && q.YearFrom == 0 && q.YearTo == 0 {
		if text, year := find.SplitYear(f.Raw, now); year > 0 {
			q.Text, q.Year, f.Inferred = text, year, year
		}
	}
	f.Query = q
	if q.YearFrom > 0 {
		f.From = strconv.Itoa(q.YearFrom)
	}
	if q.YearTo > 0 {
		f.To = strconv.Itoa(q.YearTo)
	}
	kind := ""
	switch q.Kind {
	case tmdb.KindMovie:
		kind = "film"
	case tmdb.KindShow:
		kind = "serie"
	}
	mk := func(current string, opts [][2]string) []option {
		out := make([]option, 0, len(opts))
		for _, o := range opts {
			out = append(out, option{Value: o[0], Label: o[1], Selected: o[0] == current})
		}
		return out
	}
	f.Kinds = mk(kind, [][2]string{{"", "Tutti"}, {"film", "Film"}, {"serie", "Serie"}})
	f.Langs = mk(q.Lang, [][2]string{{"", "Tutte"}, {find.LangIt, "Italiano"}, {find.LangEn, "Inglese"}, {find.LangOther, "Altra"}})
	f.Orders = mk(q.Order, [][2]string{{find.OrderRelevance, "Rilevanza"}, {find.OrderPopularity, "Popolarità"}, {find.OrderNewest, "Più recenti"}, {find.OrderRating, "Voto"}})
	f.Reset = "cerca?" + url.Values{"q": {f.Raw}}.Encode()
	if f.Inferred > 0 {
		// The year was taken out of the words: this gives it back.
		out := url.Values{}
		for k, vs := range v {
			out[k] = vs
		}
		out.Set("anno", "")
		f.NoYear = "cerca?" + out.Encode()
	}
	return f
}

// searchPage is the page of the results.
type searchPage struct {
	base
	Form    searchForm
	Cards   []card
	Related []card // titles that match the words only loosely, after the others
	Short   bool
	Note    string
	More    bool
}

// runSearch reads and ranks the results. When a year taken out of the text
// leaves nothing ("Wonder Woman 1984"), the whole text is searched again.
func (s *Server) runSearch(ctx context.Context, f *searchForm, maxPages, enough int) (find.Result, error) {
	res, err := find.Run(ctx, s.opt.TMDB, f.Query, maxPages, enough)
	if err == nil && len(res.Items) == 0 && f.Inferred > 0 {
		f.Query.Text, f.Query.Year, f.Inferred, f.NoYear = f.Raw, 0, 0, ""
		res, err = find.Run(ctx, s.opt.TMDB, f.Query, maxPages, enough)
	}
	return res, err
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	f := parseSearch(r, s.opt.Now())
	quick := isHTMX(r)
	short := len([]rune(f.Query.Text)) < 2
	var res find.Result
	if !short {
		var err error
		maxPages, enough := resultsPages, resultsWanted
		if quick {
			maxPages, enough = 1, suggestions
		}
		if res, err = s.runSearch(r.Context(), &f, maxPages, enough); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	cc := s.cardCtx(r.Context())
	var main, related []card
	for _, it := range res.Items {
		c := cardOf(it.SearchResult, cc)
		// By relevance, what matches only loosely goes after the rest.
		if f.Query.Order == find.OrderRelevance && it.Tier == find.TierNone {
			related = append(related, c)
		} else {
			main = append(main, c)
		}
	}
	if len(main) == 0 {
		main, related = related, nil
	}
	if quick {
		if len(main) > suggestions {
			main = main[:suggestions]
		}
		s.render(w, http.StatusOK, "search", "suggest", struct {
			Q     string
			Cards []card
			Short bool
		}{f.Raw, main, short})
		return
	}
	s.render(w, http.StatusOK, "search", "", searchPage{
		base: base{Title: "Cerca: " + f.Raw, Root: root(r), Q: f.Raw},
		Form: f, Cards: main, Related: related, Short: short, More: res.More,
	})
}

// ---- the page of a title

// youtubeKey is what the id of a YouTube video looks like. Only an id of
// this shape is put in the player.
var youtubeKey = regexp.MustCompile(`^[A-Za-z0-9_-]{6,20}$`)

// genreLink is a genre of a title, with the address of its page when the id is
// known.
type genreLink struct {
	Name string
	Href string
}

// seasonsOpenMax is the number of seasons up to which the list of the form
// starts open; with more it starts closed, under a summary that stays visible.
const seasonsOpenMax = 8

// seasonOption is a season of a show that can be asked for.
type seasonOption struct {
	Number   int
	Name     string
	Episodes int
	Air      string
	Wanted   bool // already in the request
	Aired    int  // episodes already out
	Unaired  int  // episodes not out yet
	Pre      bool // the box starts checked (the initial choice of the form)
}

// titlePage is everything the page of a movie or a show shows.
type titlePage struct {
	base
	Kind       tmdb.Kind
	ID         int
	Name       string
	Original   string // shown when it differs from Name
	Year       int
	Runtime    string
	Genres     []string
	GenreLinks []genreLink // the same, linked to the page of the genre
	Rating     float64
	Overview   string
	English    bool // the overview is in English: TMDB has none in Italian
	Poster     string
	Backdrop   string
	Status     string // shows: in corso, conclusa...
	Cast       []tmdb.CastMember
	creators   []tmdb.Name
	By         *by               // who directed the film or created the show; nil when TMDB does not say
	Trailer    string            // address of the trailer; empty if none
	TrailerKey string            // the YouTube id of the trailer, safe to write in a page; empty if none
	Where      tmdb.Availability // where it can be watched in Italy
	WhereRows  []view.WhereRow   // the same, by service
	Seasons    []seasonOption
	Watch      *watchButton         // nil: nothing to watch
	WatchWait  *watchWait           // in its place while the player gets ready
	Quality    []view.QualityChoice // the menu «Qualità» (quality.go)
	// QualitySaved: the page answers a choice of the quality, whose line is
	// shown for a moment (message 662); then it is in «Dettagli».
	QualitySaved bool
	// Choice is the menu «Scelta» (choice.go), ChoiceSaved as QualitySaved;
	// AskButton is the button that makes the request, which follows it.
	Choice      []view.ChoiceOption
	ChoiceSaved bool
	AskButton   view.AskButton
	Panel       *panel // nil: not requested
	CanSearch   bool
	Offline     string // TMDB could not be read: the page shows what the request knows
	Missing     bool   // a show with seasons not yet requested
	MissingN    int    // ... how many: the seasons of the list of the form
	First       bool   // no season requested yet
	// Initial is the radio of the form of the seasons that starts checked:
	// «last» when the last season out can be asked for (a distracted
	// «Richiedi» must not search every season), else «all» for a show not
	// requested, «pick» when some seasons are already in the request.
	Initial  string
	ListCard card      // the title as the button of the list shows it
	Related  []rowData // the rows under the cast: recommended, and the rest of the saga
	// The form of the seasons of a show.
	Ended       bool   // the show is over: «Segui» says it follows it in case it comes back
	Summary     string // what pressing "Richiedi" will do
	SeasonsOpen bool   // the list of the seasons starts open: there are few
	// LastAired is the last season that has come out (0: none), and
	// LastMissing says it can be asked for: the box «Ultima stagione» is
	// there.
	LastAired   int
	LastMissing bool
	// Single: a show not requested with a single season out (the others, if
	// any, only announced): there is nothing to choose, the form asks for
	// SingleSeason and the one button «Richiedi» is in the line of the actions.
	Single       bool
	SingleSeason int
	// The button «Segui le future stagioni» of a show requested: Following
	// says the show is followed, FollowLine what that does (to RequestID).
	Following  bool
	FollowLine string
	RequestID  int64
	// FormHasTorrent: «Hai già il torrent? Aggiungilo a mano» is in the
	// line of «Richiedi» of the form of a show not requested (R20d), not
	// under the synopsis.
	FormHasTorrent bool
	// Explore is the block «Esplora le puntate» of a show with no request: a
	// menu of the seasons (the specials first) and the list of the episodes of
	// the one chosen, read from TMDB when it changes (titleSeasonList). It is
	// there when «Cerca torrent» is, and TMDB lists seasons with episodes among
	// those of the show: no further reading.
	Explore *exploreBlock
}

func (s *Server) title(w http.ResponseWriter, r *http.Request) {
	kind := tmdb.Kind(r.PathValue("kind"))
	id, err := strconv.Atoi(r.PathValue("id"))
	if !kind.Valid() || err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Titolo non trovato.")
		return
	}
	s.renderTitle(w, r, kind, id, "")
}

// renderTitle writes the page of a title. «Segui la serie» and «Non seguire
// più» answer with it too, to the request of htmx that takes from it the box
// and the panel (R22b).
func (s *Server) renderTitle(w http.ResponseWriter, r *http.Request, kind tmdb.Kind, id int, saved string) {
	ctx := r.Context()
	req, rerr := s.opt.Store.RequestByTMDB(ctx, string(kind), id)
	if rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
		s.fail(w, r, rerr)
		return
	}
	have := rerr == nil

	p := titlePage{base: base{Root: root(r), Nav: ""}, Kind: kind, ID: id, CanSearch: s.canSearch(), QualitySaved: saved == savedQuality, ChoiceSaved: saved == savedChoice}
	var (
		wg     sync.WaitGroup
		made   tmdb.Credits
		videos []tmdb.Video
		where  tmdb.Availability
		derr   error
	)
	// The details are needed; the cast and the trailer are not, and they are
	// asked together with them so that the page is not slower for them.
	extra, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	wg.Add(4)
	go func() {
		defer wg.Done()
		made, _ = s.opt.TMDB.Credits(extra, kind, id)
	}()
	go func() {
		defer wg.Done()
		where, _ = s.opt.TMDB.WatchProviders(extra, kind, id)
	}()
	go func() {
		defer wg.Done()
		videos, _ = s.opt.TMDB.Videos(extra, kind, id)
	}()
	var show tmdb.Show
	var collection tmdb.CollectionRef
	go func() {
		defer wg.Done()
		if kind == tmdb.KindMovie {
			var m tmdb.Movie
			if m, derr = s.opt.TMDB.Movie(ctx, id); derr == nil {
				p.fill(m.Details)
				collection = m.Collection
				if m.Runtime > 0 {
					p.Runtime = fmt.Sprintf("%d min", m.Runtime)
				}
			}
			return
		}
		if show, derr = s.opt.TMDB.Show(ctx, id); derr == nil {
			p.fill(show.Details)
			p.Status = showStatus(show.Status)
			if show.EpisodeRuntime > 0 {
				p.Runtime = fmt.Sprintf("%d min a episodio", show.EpisodeRuntime)
			}
		}
	}()
	wg.Wait()

	if derr != nil {
		if !have {
			s.fail(w, r, derr)
			return
		}
		// TMDB does not answer, but the request is ours: show what it knows.
		msg, _ := userMessage(derr)
		p.Offline = msg
		p.Name, p.Year, p.Poster = req.Title, req.Year, req.PosterPath
		if req.OriginalTitle != req.Title {
			p.Original = req.OriginalTitle
		}
		if req.Runtime > 0 {
			p.Runtime = fmt.Sprintf("%d min", req.Runtime)
		}
	}
	p.Cast, p.Where = made.Cast, where
	p.By = madeBy(kind, made.Directors, p.creators)
	p.WhereRows = view.LayOutWhere(view.WhereToWatch(where))
	if v, ok := tmdb.Trailer(videos, s.opt.TMDB.Language()); ok {
		p.Trailer = v.URL()
		if youtubeKey.MatchString(v.Key) {
			p.TrailerKey = v.Key
		}
	}
	p.Title = p.Name

	most, err := s.maxResolution(ctx, kind == tmdb.KindShow)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Quality = view.QualityChoices(req.Quality, most, kind == tmdb.KindShow, have)
	byHand := req.ByHand
	if !have {
		if byHand, err = s.newByHand(ctx); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	p.Choice, p.AskButton = view.ChoiceOptions(byHand, have), view.AskButtonOf(byHand)
	if have {
		pn, err := s.buildPanel(ctx, req.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p.Panel = pn
		p.WatchWait, p.Watch = s.titleWait(req, 0), s.watchButton(ctx, req)
	}
	if kind == tmdb.KindShow && derr == nil {
		wanted := map[int]bool{}
		onlyFollow := false // the request only follows: no season asked yet
		if have {
			items, err := s.opt.Store.Items(ctx, req.ID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			for _, it := range items {
				wanted[it.Season] = true
			}
			onlyFollow = len(items) == 0
		}
		choices := view.SeasonChoices(show, s.opt.Now(), func(n int) (tmdb.Season, error) { return s.opt.TMDB.Season(ctx, id, n) })
		for _, c := range choices {
			var sd tmdb.SeasonSummary
			for _, x := range show.Seasons {
				if x.Number == c.Number {
					sd = x
				}
			}
			o := seasonOption{Number: sd.Number, Name: sd.Name, Episodes: sd.EpisodeCount, Wanted: wanted[sd.Number], Aired: c.Aired, Unaired: c.Unaired}
			if !sd.AirDate.IsZero() {
				o.Air = sd.AirDate.Format("2006")
			}
			p.Seasons = append(p.Seasons, o)
			if !o.Wanted {
				p.Missing = true
				p.MissingN++
			}
		}
		if !have && s.browseOn() {
			p.Explore = exploreOf(id, show.Seasons)
		}
		// A request that only follows has no season yet: the form asks for
		// them as for a show not requested.
		p.First = !have || onlyFollow
		p.FormHasTorrent = p.First && p.Missing
		p.SeasonsOpen = len(p.Seasons) <= seasonsOpenMax
		// A show that is over can be followed too, in case it comes back.
		p.Ended = view.ShowEnded(show.Status)
		p.LastAired = requests.LastAiredSeason(show, s.opt.Now())
		for _, o := range p.Seasons {
			if o.Number == p.LastAired && !o.Wanted {
				p.LastMissing = true
			}
		}
		if have {
			p.RequestID = req.ID
			p.Following = req.Followed
			p.FollowLine = view.FollowLine(req)
		}
		if rel := view.ReleasedSeasons(show, s.opt.Now()); p.First && len(rel) == 1 {
			for _, o := range p.Seasons {
				if o.Number == rel[0] {
					p.Single, p.SingleSeason = true, o.Number
				}
			}
		}
		switch {
		case p.First && p.LastMissing:
			p.Initial = "last"
		case p.First:
			p.Initial = "all"
		default:
			p.Initial = "pick"
		}
		var chosen []view.SeasonChoice
		var numbers []int
		for i, o := range p.Seasons {
			pre := p.First && (!p.Single || o.Number == p.SingleSeason)
			if p.Initial == "last" && !p.Single {
				pre = o.Number == p.LastAired
			}
			p.Seasons[i].Pre = pre
			if pre {
				chosen = append(chosen, view.SeasonChoice{Number: o.Number, Aired: o.Aired, Unaired: o.Unaired})
				numbers = append(numbers, o.Number)
			}
		}
		// «Richiedi» follows when the last season that has come out is among
		// the seasons chosen; a request already followed stays so.
		follow := have && req.Followed || !have && requests.DefaultFollow(show, numbers, s.opt.Now())
		addable := 0
		for _, o := range p.Seasons {
			if !o.Wanted && o.Aired > 0 {
				addable++
			}
		}
		p.Summary = view.ThenChoose(view.RequestSummary(chosen, follow, p.Ended, addable), chosen, byHand)
	}
	if derr == nil {
		p.Related = relatedSlots(kind, id, collection)
	}
	p.ListCard = card{Kind: kind, ID: id, Title: p.Name, Listed: s.listedSet(ctx)[badgeKey(string(kind), id)]}
	s.render(w, http.StatusOK, "title", "", p)
}

func (p *titlePage) fill(d tmdb.Details) {
	p.Name, p.Year, p.Genres, p.Rating = d.Title, d.Year, d.Genres, d.VoteAverage
	p.creators = d.Creators
	ids := map[string]int{}
	for _, g := range d.GenreList {
		ids[g.Name] = g.ID
	}
	for _, name := range d.Genres {
		gl := genreLink{Name: upperFirst(name)}
		if id := ids[name]; id > 0 && p.Kind.Valid() {
			gl.Href = exploreURL(p.Kind, id, orderVote, 1)
		}
		p.GenreLinks = append(p.GenreLinks, gl)
	}
	p.Overview, p.Poster, p.Backdrop = d.Overview, d.PosterPath, d.BackdropPath
	p.English = d.Overview != "" && d.OverviewLanguage != "" && !strings.HasPrefix(d.OverviewLanguage, "it")
	if d.OriginalTitle != "" && !strings.EqualFold(d.OriginalTitle, d.Title) {
		p.Original = d.OriginalTitle
	}
}

func showStatus(s string) string {
	switch s {
	case "Returning Series":
		return "In corso"
	case "Ended":
		return "Conclusa"
	case "Canceled":
		return "Cancellata"
	case "In Production", "Planned", "Pilot":
		return "In produzione"
	}
	return ""
}

// requestTitle creates the request for a title (or adds seasons to it).
// It is a plain form: the answer is the page of the title, which then shows
// the request.
func (s *Server) requestTitle(w http.ResponseWriter, r *http.Request) {
	kind := tmdb.Kind(r.PathValue("kind"))
	id, err := strconv.Atoi(r.PathValue("id"))
	if !kind.Valid() || err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Titolo non trovato.")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	quality, ok := s.formQuality(w, r)
	if !ok {
		return
	}
	choice, ok := s.readChoice(w, r)
	if !ok {
		return
	}
	var seasons []int
	follow := false
	if kind == tmdb.KindShow {
		for _, v := range r.PostForm["stagione"] {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				s.failWith(w, r, http.StatusBadRequest, "Stagione non valida.")
				return
			}
			seasons = append(seasons, n)
		}
		sort.Ints(seasons)
		if len(seasons) == 0 {
			s.failWith(w, r, http.StatusBadRequest, "Scegli almeno una stagione.")
			return
		}
		// «Segui» is not a field of the form. A show not requested starts
		// followed only when the last season that has come out is among the
		// seasons chosen (to get an old show back one season at a time without
		// following it); the seasons added to a request that is there leave its
		// following as it is (the button is the one to change it). Following
		// alone is the button, which has its own address.
		if _, err := s.opt.Store.RequestByTMDB(r.Context(), string(kind), id); errors.Is(err, store.ErrNotFound) {
			fsvc := &requests.Service{Store: s.opt.Store, TMDB: s.opt.TMDB, Now: s.opt.Now}
			if follow, err = fsvc.FollowDefault(r.Context(), id, seasons); err != nil {
				s.fail(w, r, err)
				return
			}
		} else if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if !s.handFirst(w, r, choice, kind, id) {
		return
	}
	svc := &requests.Service{Store: s.opt.Store, TMDB: s.opt.TMDB, Now: s.opt.Now}
	req, _, err := app.CreateRequest(r.Context(), svc, kind, id, seasons, follow, requests.WithQuality(quality), requests.WithChoice(choice.New))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if choice.Hand && !req.ByHand {
		// Made automatic by someone else after handFirst looked.
		if req, ok = s.saveChoice(w, r, req.ID, true, "Il titolo è occupato da una ricerca o da un invio, e adesso la scelta è automatica: riprova fra poco."); !ok {
			return
		}
	}
	searching := s.kickoff(req)
	if isHTMX(r) && askedByTheBox(r) {
		// «Segui la serie» from the box, by htmx: the page of the title
		// again, of which the browser takes the box and the panel (R22b).
		s.renderTitle(w, r, kind, id, "")
		return
	}
	to := fmt.Sprintf("titolo/%s/%d", kind, id)
	if back := r.PostForm.Get("torna"); backPath.MatchString(back) {
		to = back // asked from the page of a person: back there
	}
	if list := afterAsking(req, seasons, searching); list != "" && (len(seasons) == 0 || s.seasonOut(r.Context(), id, seasons[0])) {
		to = list
	}
	redirect(w, r, to)
}

// followTitle is the button «Segui le future stagioni» of a show not
// requested, pressed: the request that only follows, with no season and no
// search; the request that waits for the seasons to come. On a show that has
// its request already (a page of before still open) it turns the following on.
func (s *Server) followTitle(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Titolo non trovato.")
		return
	}
	quality, ok := s.formQuality(w, r)
	if !ok {
		return
	}
	choice, ok := s.readChoice(w, r)
	if !ok {
		return
	}
	if !s.handFirst(w, r, choice, tmdb.KindShow, id) {
		return
	}
	svc := &requests.Service{Store: s.opt.Store, TMDB: s.opt.TMDB, Now: s.opt.Now, Log: s.log}
	req, err := s.opt.Store.RequestByTMDB(r.Context(), string(tmdb.KindShow), id)
	switch {
	case err == nil:
		req, err = svc.SetFollowed(r.Context(), req.ID, true)
	case errors.Is(err, store.ErrNotFound):
		req, _, err = app.CreateRequest(r.Context(), svc, tmdb.KindShow, id, nil, true, requests.WithQuality(quality), requests.WithChoice(choice.New))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.respondFollow(w, r, req)
}

// seasonFormState is what the form of the seasons needs to know about a
// choice.
type seasonFormState struct {
	Chosen   []view.SeasonChoice // the new seasons chosen
	Have     bool                // the show has its request
	Followed bool                // the request is already followed
	ByHand   bool                // the person chooses the releases: of the request, or of the settings
	Ended    bool
	Show     tmdb.Show
	Addable  int // seasons not requested yet with episodes out
}

// seasonForm reads the show and the request (if any) and sets the seasons
// chosen against them.
func (s *Server) seasonForm(ctx context.Context, id int, chosen []int) (seasonFormState, error) {
	show, err := s.opt.TMDB.Show(ctx, id)
	if err != nil {
		return seasonFormState{}, err
	}
	have := map[int]bool{}
	st := seasonFormState{Show: show}
	st.Ended = view.ShowEnded(show.Status)
	if req, err := s.opt.Store.RequestByTMDB(ctx, string(tmdb.KindShow), id); err == nil {
		st.Have, st.Followed, st.ByHand = true, req.Followed, req.ByHand
		items, err := s.opt.Store.Items(ctx, req.ID)
		if err != nil {
			return seasonFormState{}, err
		}
		for _, it := range items {
			have[it.Season] = true
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return seasonFormState{}, err
	} else if st.ByHand, err = s.newByHand(ctx); err != nil {
		return seasonFormState{}, err
	}
	pick := map[int]bool{}
	for _, n := range chosen {
		pick[n] = true
	}
	for _, c := range view.SeasonChoices(show, s.opt.Now(), func(n int) (tmdb.Season, error) { return s.opt.TMDB.Season(ctx, id, n) }) {
		if !have[c.Number] && c.Aired > 0 {
			st.Addable++
		}
		if pick[c.Number] && !have[c.Number] {
			st.Chosen = append(st.Chosen, c)
		}
	}
	return st, nil
}

// seasonSummary answers with the sentence that says what "Richiedi" will do
// for the choices in the form; the form asks for it at every change.
func (s *Server) seasonSummary(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Titolo non trovato.")
		return
	}
	var chosen []int
	for _, v := range r.URL.Query()["stagione"] {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			chosen = append(chosen, n)
		}
	}
	st, err := s.seasonForm(r.Context(), id, chosen)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if byHand, given, err := parseChoice(r.URL.Query().Get(choiceField)); err == nil && given {
		st.ByHand = byHand // the menu as it is now
	}
	follow := st.Followed || !st.Have && requests.DefaultFollow(st.Show, chosen, s.opt.Now())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, html.EscapeString(view.ThenChoose(view.RequestSummary(st.Chosen, follow, st.Ended, st.Addable), st.Chosen, st.ByHand)))
}

// kickoff starts the search of a request just made, in the background, so
// that it does not wait for the next round: through the scheduler, at its
// pace (see Searcher.Kickoff), and only if the title is out. A title that is
// not out yet gets a sentence that says when, and the scheduler searches for
// it by itself. With the automatic searches off (SCHEDULER=false) nothing is
// started, and the page and the log say so: the search is by hand. It reports
// whether a search is running.
func (s *Server) kickoff(req store.Request) bool {
	if !s.canSearch() {
		return false
	}
	if !s.opt.Config.Scheduler {
		s.log.Info("request made, no search started: automatic searches are off (SCHEDULER=false)", "request", req.ID, "title", req.Title)
		s.jobs.note(req.ID, "Le ricerche automatiche sono spente (SCHEDULER=false): nessuna ricerca è partita, usa «Cerca ora».")
		return false
	}
	if due, text := view.SearchStart(req.Kind, req.ReleaseDate, s.opt.Now(), s.opt.Config.FollowDelay); !due {
		s.jobs.note(req.ID, text)
		return false
	}
	s.startSearch(req.ID, func(ctx context.Context) searchEnd {
		summary, err := s.opt.Searcher.Kickoff(ctx, req.ID)
		if errors.Is(err, requests.ErrSearchStopped) {
			s.log.Info("search of a request just made stopped by a delete of the request", "request", req.ID)
			end := searchEnd{stopped: true}
			var se *requests.StoppedError
			if errors.As(err, &se) {
				end.sent = se.Sent
			}
			return end
		}
		if err != nil {
			msg, _ := userMessage(err)
			s.log.Warn("search of a request just made failed", "request", req.ID, "err", err)
			return searchEnd{summary: msg}
		}
		return searchEnd{summary: summary, ok: true}
	})
	return s.jobs.running(req.ID)
}

// exploreBlock is «Esplora le puntate»: the seasons of a show with episodes on
// TMDB, in order with the specials (season 0) first.
type exploreBlock struct {
	TitleID int
	Options []exploreOption
}

type exploreOption struct {
	Number int
	Label  string // «Stagione 2 — 8 puntate», «Speciali — 3 puntate»
}

// exploreOf is the block of a show, nil when no season has episodes.
func exploreOf(id int, seasons []tmdb.SeasonSummary) *exploreBlock {
	b := &exploreBlock{TitleID: id}
	for _, x := range seasons {
		if x.EpisodeCount <= 0 {
			continue
		}
		b.Options = append(b.Options, exploreOption{Number: x.Number,
			Label: fmt.Sprintf("%s — %d %s", view.SeasonName(x.Number), x.EpisodeCount, plural(x.EpisodeCount, "puntata", "puntate"))})
	}
	if len(b.Options) == 0 {
		return nil
	}
	slices.SortStableFunc(b.Options, func(a, c exploreOption) int {
		switch {
		case a.Number == c.Number:
			return 0
		case a.Number == view.SpecialsNumber:
			return -1
		case c.Number == view.SpecialsNumber:
			return 1
		}
		return a.Number - c.Number
	})
	return b
}
