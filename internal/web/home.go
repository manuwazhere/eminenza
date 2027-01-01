package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// rowLength is how many titles a row of the showcase has.
const rowLength = 20

// The orders of a row on its page. A row of genres is ordered by TMDB; the
// lists of trending, popular and upcoming titles have no order to ask for,
// so they are ordered here, among the titles loaded so far.
const (
	sortTMDB    = "tmdb"
	sortPopular = "popolari"
	sortVote    = "voto"
	sortNewest  = "recenti"
	sortTitle   = "titolo"
	sortOldest  = "uscita"
)

var sortLabels = map[string]string{
	sortTMDB: "Come TMDB", sortPopular: "Più popolari", sortVote: "Più votati", sortNewest: "Più recenti", sortTitle: "Titolo (A–Z)", sortOldest: "Data di uscita",
}

// rowSpec is a row of the showcase: what it is called and how it is read.
type rowSpec struct {
	Key   string
	Title string // on the home
	Name  string // on its own page
	Sorts []string
	// Server: TMDB does the ordering; otherwise the titles loaded are
	// ordered here.
	Server bool
	Page   func(ctx context.Context, page int, sort string) (tmdb.Page, error)
}

func (s *Server) staticRows() []rowSpec {
	t := s.opt.TMDB
	client := []string{sortTMDB, sortVote, sortNewest, sortTitle}
	rows := []rowSpec{
		{Key: "tendenza", Title: "In tendenza", Sorts: client,
			Page: func(ctx context.Context, p int, _ string) (tmdb.Page, error) { return t.TrendingPage(ctx, p) }},
	}
	// The rows of the region and the language come right after the trending
	// ones; without a language there are no rows of "italiani".
	if lang := s.opt.Config.DiscoverLanguage; lang != "" {
		for _, k := range []tmdb.Kind{tmdb.KindMovie, tmdb.KindShow} {
			title, key := "Film italiani", "film-italiani"
			if k == tmdb.KindShow {
				title, key = "Serie italiane", "serie-italiane"
			}
			if lang != "it" {
				title = map[tmdb.Kind]string{tmdb.KindMovie: "Film", tmdb.KindShow: "Serie"}[k] + " (" + lang + ")"
			}
			rows = append(rows, rowSpec{Key: key, Title: title, Sorts: client,
				Page: func(ctx context.Context, p int, _ string) (tmdb.Page, error) {
					return t.DiscoverPage(ctx, k, tmdb.DiscoverOptions{OriginalLanguage: lang, Page: p})
				}})
		}
	}
	rows = append(rows, rowSpec{Key: "novita-streaming", Title: "Novità in streaming" + s.regionWords(), Sorts: client,
		Page: func(ctx context.Context, p int, _ string) (tmdb.Page, error) { return s.streamingNews(ctx, p) }})
	return append(rows,
		rowSpec{Key: "film-popolari", Title: "Film popolari", Sorts: client,
			Page: func(ctx context.Context, p int, _ string) (tmdb.Page, error) {
				return t.PopularPage(ctx, tmdb.KindMovie, p)
			}},
		rowSpec{Key: "serie-popolari", Title: "Serie popolari", Sorts: client,
			Page: func(ctx context.Context, p int, _ string) (tmdb.Page, error) {
				return t.PopularPage(ctx, tmdb.KindShow, p)
			}},
		rowSpec{Key: "prossime-uscite", Title: "Prossime uscite", Sorts: client,
			Page: func(ctx context.Context, p int, _ string) (tmdb.Page, error) { return t.UpcomingPage(ctx, p) }},
	)
}

// regionWords is the region as a title says it: "in Italia" for the default.
func (s *Server) regionWords() string {
	if r := s.opt.Config.TMDBRegion; r != "" && r != "IT" {
		return " (" + r + ")"
	}
	return " in Italia"
}

// streamingNews is a page of the newest movies and shows that are in a
// subscription in the region, the two kinds merged by release date: a page
// of each, the newest first.
func (s *Server) streamingNews(ctx context.Context, page int) (tmdb.Page, error) {
	var pages [2]tmdb.Page
	var errs [2]error
	var wg sync.WaitGroup
	for i, k := range []tmdb.Kind{tmdb.KindMovie, tmdb.KindShow} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pages[i], errs[i] = s.opt.TMDB.DiscoverPage(ctx, k, tmdb.DiscoverOptions{Streaming: true, Sort: tmdb.SortNewest, MinVotes: 20, Page: page})
		}()
	}
	wg.Wait()
	if errs[0] != nil && errs[1] != nil {
		return tmdb.Page{}, errs[0]
	}
	out := tmdb.Page{Page: page, TotalPages: max(pages[0].TotalPages, pages[1].TotalPages)}
	for i := range pages {
		if errs[i] == nil {
			out.Results = append(out.Results, pages[i].Results...)
		}
	}
	sortResults(out.Results, sortNewest)
	return out, nil
}

// norm is a name as it is compared: lower case, "+" read as "plus", "&" as
// "and", nothing but letters and digits ("Disney+" and "Disney Plus" agree).
func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r == '+':
			b.WriteString("plus")
		case r == '&':
			b.WriteString("and")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// The genres of the showcase, by name. Their ids are read from TMDB (movies
// and shows have different ids for the same genre, and a name can have more
// than one spelling); a name TMDB does not list gets no row.
var (
	wantedGenres = map[tmdb.Kind][]string{
		tmdb.KindMovie: {"commedia", "dramma", "fantascienza", "animazione"},
		tmdb.KindShow:  {"commedia", "dramma", "scifiandfantasy|fantascienza", "animazione"},
	}
)

func matches(wanted, name string) bool {
	n := norm(name)
	for _, alt := range strings.Split(wanted, "|") {
		if n == alt {
			return true
		}
	}
	return false
}

// extraRows are the rows of genres, from what TMDB lists. A
// list that cannot be read gives no rows of its own; the others are there.
func (s *Server) extraRows(ctx context.Context) []rowSpec {
	t := s.opt.TMDB
	var wg sync.WaitGroup
	genres := map[tmdb.Kind][]tmdb.Genre{}
	var mu sync.Mutex
	for _, k := range []tmdb.Kind{tmdb.KindMovie, tmdb.KindShow} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g, err := t.Genres(ctx, k)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				s.log.Warn("genres not read", "kind", k, "err", err)
				return
			}
			genres[k] = g
		}()
	}
	wg.Wait()

	var rows []rowSpec
	for _, k := range []tmdb.Kind{tmdb.KindMovie, tmdb.KindShow} {
		for _, want := range wantedGenres[k] {
			for _, g := range genres[k] {
				if matches(want, g.Name) {
					rows = append(rows, s.genreRow(k, g))
					break
				}
			}
		}
	}
	return rows
}

// genreRow is the row of a genre of a kind: on the home with the best voted,
// on its own page in the order chosen.
func (s *Server) genreRow(k tmdb.Kind, g tmdb.Genre) rowSpec {
	label := map[tmdb.Kind]string{tmdb.KindMovie: "film", tmdb.KindShow: "serie"}[k]
	return rowSpec{
		Key:   genreKey(k, g.ID),
		Title: fmt.Sprintf("%s (%s), i più votati", upperFirst(g.Name), label),
		Name:  fmt.Sprintf("%s (%s)", upperFirst(g.Name), label),
		Sorts: []string{sortVote, sortPopular, sortNewest}, Server: true,
		Page: func(ctx context.Context, page int, sort string) (tmdb.Page, error) {
			return s.opt.TMDB.DiscoverPage(ctx, k, s.genreOptions(k, g.ID, sort, page))
		},
	}
}

// genreKey is the key of the page of a genre of a kind (the ids of a genre
// are not the same for movies and shows).
func genreKey(k tmdb.Kind, id int) string { return fmt.Sprintf("genere-%s-%d", k, id) }

// A genre row must not repeat the popular rows, so it shows the best voted of
// the last bestYears years: with the votes counted from a minimum, because a
// title with ten votes can have a perfect average.
const bestYears = 8

// genreOptions is the discover of a genre for an order of its page.
func (s *Server) genreOptions(kind tmdb.Kind, genre int, order string, page int) tmdb.DiscoverOptions {
	votes, few := 500, 50
	if kind == tmdb.KindShow {
		votes, few = 200, 20
	}
	opts := tmdb.DiscoverOptions{Genre: genre, Page: page}
	switch order {
	case sortPopular:
	case sortNewest:
		opts.Sort, opts.MinVotes = tmdb.SortNewest, few // a few votes, so that what nobody has seen does not fill the page
	default:
		opts.Sort, opts.MinVotes, opts.Since = tmdb.SortVote, votes, s.opt.Now().AddDate(-bestYears, 0, 0)
	}
	return opts
}

// findRow finds a row by its key: one of the fixed rows, or a genre.
func (s *Server) findRow(ctx context.Context, key string) (rowSpec, bool) {
	for _, r := range s.staticRows() {
		if r.Key == key {
			return r, true
		}
	}
	if strings.HasPrefix(key, "consigliati-") || strings.HasPrefix(key, "saga-") {
		return s.relatedSpec(ctx, key)
	}
	// Any genre TMDB lists for the kind has its page; the key is only used
	// to find it in that list, never as something to ask TMDB for.
	rest, ok := strings.CutPrefix(key, "genere-")
	if !ok {
		return rowSpec{}, false
	}
	kind, idText, ok := strings.Cut(rest, "-")
	k := tmdb.Kind(kind)
	id, err := strconv.Atoi(idText)
	if !ok || !k.Valid() || err != nil || id <= 0 {
		return rowSpec{}, false
	}
	genres, err := s.opt.TMDB.Genres(ctx, k)
	if err != nil {
		s.log.Warn("genres not read", "kind", k, "err", err)
		return rowSpec{}, false
	}
	for _, g := range genres {
		if g.ID == id {
			return s.genreRow(k, g), true
		}
	}
	return rowSpec{}, false
}

// rowData is a row of the showcase as the template shows it.
type rowData struct {
	Key    string
	Seed   uint32 // of the load of the home it belongs to, so that its title is not another row's
	Src    string // where the row is read from, when it is not the home's address
	Title  string
	Cards  []card
	Failed string // why the row could not be read
}

// genreRowsShown is how many rows of genres the home has on a day: a few,
// not all of them, taken in turn so that the home changes from day to day.
const genreRowsShown = 3

// dayGenreRows are the rows of genres of the day: genreRowsShown of those of
// the showcase, starting from a place that moves on every day, in the same
// order for everyone. The same day gives the same rows.
func (s *Server) dayGenreRows(ctx context.Context) []rowSpec {
	all := s.extraRows(ctx)
	if len(all) <= genreRowsShown {
		return all
	}
	day := int(s.opt.Now().Unix() / 86400)
	start := (day * genreRowsShown) % len(all)
	out := make([]rowSpec, 0, genreRowsShown)
	for i := 0; i < genreRowsShown; i++ {
		out = append(out, all[(start+i)%len(all)])
	}
	return out
}

// homeRows are the rows of the home in the order they take titles: the fixed
// ones, then the genres of the day.
func (s *Server) homeRows(ctx context.Context) []rowSpec {
	return append(s.staticRows(), s.dayGenreRows(ctx)...)
}

// titleKey is a title as the page counts it once: kind and id.
func titleKey(kind tmdb.Kind, id int) string { return badgeKey(string(kind), id) }

// heroCandidates are the titles the hero may be: the trending ones with a
// picture and some words, and not requested or on the list when there are
// others (those are on the rows of the person already).
func (s *Server) heroCandidates(ctx context.Context, cc cardCtx) ([]tmdb.SearchResult, error) {
	page, err := s.opt.TMDB.TrendingPage(ctx, 1)
	if err != nil {
		return nil, err
	}
	var all, fresh []tmdb.SearchResult
	for _, res := range page.Results {
		if res.BackdropPath == "" || res.Overview == "" { // the picture and the words are the point
			continue
		}
		all = append(all, res)
		if _, requested := cc.Badges[titleKey(res.Kind, res.ID)]; !requested && !cc.Listed[titleKey(res.Kind, res.ID)] {
			fresh = append(fresh, res)
		}
	}
	if len(fresh) > 0 {
		return fresh, nil
	}
	return all, nil
}

// heroSlides is how many titles the hero turns through.
const heroSlides = 5

// heroOf is the titles of the hero for a seed: the first is the one that
// the seed picks, the others follow it in the list of candidates (all of them
// if there are fewer than heroSlides).
func heroOf(cands []tmdb.SearchResult, seed uint32) []tmdb.SearchResult {
	n := min(len(cands), heroSlides)
	out := make([]tmdb.SearchResult, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, cands[(int(seed%uint32(len(cands)))+i)%len(cands)])
	}
	return out
}

// seedOf reads the seed of a load of the home from the address.
func seedOf(r *http.Request) uint32 {
	n, _ := strconv.ParseUint(r.URL.Query().Get("s"), 10, 32)
	return uint32(n)
}

// takeTitles fills a row from spec: up to rowLength titles with a poster,
// that are not in taken, which they join. It reads a second page of TMDB only
// when the first is not enough, so that a row is full even after the titles
// that others have are left out.
func (s *Server) takeTitles(ctx context.Context, spec rowSpec, taken map[string]bool) ([]tmdb.SearchResult, error) {
	var out []tmdb.SearchResult
	for page := 1; page <= 2; page++ {
		pg, err := spec.Page(ctx, page, spec.Sorts[0])
		if err != nil {
			if len(out) > 0 {
				break
			}
			return nil, err
		}
		for _, res := range pg.Results {
			key := titleKey(res.Kind, res.ID)
			if res.PosterPath == "" || taken[key] { // a poster is the point of the row; a title is on the page once
				continue
			}
			taken[key] = true
			out = append(out, res)
			if len(out) == rowLength {
				return out, nil
			}
		}
		if pg.TotalPages > 0 && page >= pg.TotalPages {
			break
		}
	}
	return out, nil
}

// homeRow loads a row of the showcase. A title is on the page once: the rows
// before it in the order of the home take theirs first (they are read again,
// from the cache of TMDB), and the title of the hero, what is requested and
// what is on the list are not in any of them. A row that fails says so and
// offers to try again, without touching the others.
func (s *Server) homeRow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := r.PathValue("key")
	spec, ok := s.findRow(ctx, key)
	if !ok {
		s.failWith(w, r, http.StatusNotFound, "Riga non trovata.")
		return
	}
	seed := seedOf(r)
	d := rowData{Key: spec.Key, Title: spec.Title, Seed: seed}
	cc := s.cardCtx(ctx)
	taken := map[string]bool{}
	for k := range cc.Badges {
		taken[k] = true
	}
	for k := range cc.Listed {
		taken[k] = true
	}
	if cands, err := s.heroCandidates(ctx, cc); err == nil {
		for _, hero := range heroOf(cands, seed) { // any of them may be on the screen
			taken[titleKey(hero.Kind, hero.ID)] = true
		}
	}
	for _, before := range s.homeRows(ctx) {
		if before.Key == key {
			break
		}
		s.takeTitles(ctx, before, taken) // what a row before could not read, it did not take
	}
	results, err := s.takeTitles(ctx, spec, taken)
	if err != nil {
		msg, _ := userMessage(err)
		s.log.Warn("showcase row failed", "row", spec.Key, "err", err)
		d.Failed = msg
	}
	for _, res := range results {
		d.Cards = append(d.Cards, cardOf(res, cc))
	}
	s.render(w, http.StatusOK, "rows", "showrow", d)
}

// homeMoreRows answers with the places of the rows of genres of the day,
// each of which loads by itself when it comes into view.
func (s *Server) homeMoreRows(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	seed := seedOf(r)
	var slots []rowData
	for _, spec := range s.dayGenreRows(ctx) {
		slots = append(slots, rowData{Key: spec.Key, Title: spec.Title, Seed: seed})
	}
	s.render(w, http.StatusOK, "rows", "slots", slots)
}

// recentDays is how long a request that was imported stays on the row
// "Aggiunti di recente".
const recentDays = 7

// mineData is the top of the home page, which is about the person's own
// requests: each request is in one row only (see view.SplitHome).
type mineData struct {
	Downloading []card
	Mine        []card
	Recent      []card
	Any         bool // there is at least one request
	// FP is the fingerprint of the block as it is rendered with FP empty: the
	// block carries it and sends it back with every poll (data-fp).
	FP string
}

const mineLength = 20

func cardsOf(rows []view.Row, listed map[string]bool) []card {
	var out []card
	for i, row := range rows {
		if i == mineLength {
			break
		}
		c := rowCard(row)
		c.Listed = listed[badgeKey(row.Request.Kind, row.Request.TMDBID)]
		out = append(out, c)
	}
	return out
}

func (s *Server) mine(ctx context.Context) (mineData, error) {
	l, err := s.list(ctx)
	if err != nil {
		return mineData{}, err
	}
	last, err := s.opt.Store.LastImports(ctx)
	if err != nil {
		return mineData{}, err
	}
	h := view.SplitHome(l.Rows, last, s.opt.Now(), recentDays*24*time.Hour)
	listed := s.listedSet(ctx)
	m := mineData{Downloading: cardsOf(h.Downloading, listed), Mine: cardsOf(h.Mine, listed), Recent: cardsOf(h.Recent, listed), Any: len(l.Rows) > 0}
	m.FP = s.fingerprint("rows", "mine", m)
	return m, nil
}

// homeMine is the downloads and the requests of the home page, asked again
// every few seconds.
func (s *Server) homeMine(w http.ResponseWriter, r *http.Request) {
	m, err := s.mine(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if unchanged(w, r, m.FP) {
		return
	}
	s.render(w, http.StatusOK, "rows", "mine", m)
}

// ---- the page of a person

type personPage struct {
	base
	Person   tmdb.Person
	Short    string // the first part of the biography
	Rest     string // the rest, behind "leggi tutto"
	BioNote  string
	Born     string
	Died     string
	Cast     []creditCard
	Directed []creditCard
	Hidden   int // credits not shown
	Failed   string
	All      bool
}

// creditCard is a title the person is in.
type creditCard struct {
	card
	AskButton view.AskButton // the button that requests it
	Role      string         // the part, or "regia"
	Upcoming  bool
	// Ask: the title is not requested yet. A movie is requested by a button
	// right there; a show asks which seasons, on its page.
	Ask      bool
	Movie    bool
	PersonID int
}

const creditsShown = 60

func (s *Server) person(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		s.failWith(w, r, http.StatusNotFound, "Persona non trovata.")
		return
	}
	ctx := r.Context()
	var (
		wg   sync.WaitGroup
		p    tmdb.Person
		perr error
		film tmdb.Filmography
		ferr error
	)
	wg.Add(2)
	go func() { defer wg.Done(); p, perr = s.opt.TMDB.Person(ctx, id) }()
	go func() { defer wg.Done(); film, ferr = s.opt.TMDB.PersonCredits(ctx, id) }()
	wg.Wait()
	if perr != nil {
		s.fail(w, r, perr)
		return
	}
	pg := personPage{base: base{Title: p.Name, Root: root(r)}, Person: p, All: r.URL.Query().Get("tutti") != ""}
	pg.Short, pg.Rest = splitBio(p.Biography, 600)
	if p.Biography == "" {
		pg.BioNote = "Non c'è una biografia."
	} else if !strings.HasPrefix(p.BioLanguage, "it") {
		pg.BioNote = "La biografia non è disponibile in italiano."
	}
	if !p.Birthday.IsZero() {
		pg.Born = day(p.Birthday)
	}
	if !p.Deathday.IsZero() {
		pg.Died = day(p.Deathday)
	}
	if ferr != nil {
		msg, _ := userMessage(ferr)
		s.log.Warn("credits not read", "person", id, "err", ferr)
		pg.Failed = msg
		s.render(w, http.StatusOK, "person", "", pg)
		return
	}
	cc := s.cardCtx(ctx)
	now, ask := s.opt.Now(), s.askButton(ctx)
	build := func(in []tmdb.Credit, role func(tmdb.Credit) string) ([]creditCard, int) {
		var out []creditCard
		hidden := 0
		for _, cr := range in {
			if len(out) >= creditsShown && !pg.All {
				hidden++
				continue
			}
			c := cardOf(cr.SearchResult, cc)
			out = append(out, creditCard{card: c, Role: role(cr), Upcoming: cr.ReleaseDate.After(now), Ask: c.Badge == nil, Movie: cr.Kind == tmdb.KindMovie, PersonID: id, AskButton: ask})
		}
		return out, hidden
	}
	var h1, h2 int
	pg.Cast, h1 = build(film.Cast, func(c tmdb.Credit) string {
		switch {
		case c.Character != "" && c.Episodes > 0:
			return fmt.Sprintf("%s · %d %s", c.Character, c.Episodes, view.Plural(c.Episodes, "episodio", "episodi"))
		case c.Character != "":
			return c.Character
		}
		return ""
	})
	pg.Directed, h2 = build(film.Directed, func(tmdb.Credit) string { return "Regia" })
	pg.Hidden = h1 + h2
	s.render(w, http.StatusOK, "person", "", pg)
}

// splitBio cuts a biography after about n characters, at the end of a
// sentence or a paragraph, so that the first part reads as a whole.
func splitBio(bio string, n int) (short, rest string) {
	bio = strings.TrimSpace(bio)
	runes := []rune(bio)
	if len(runes) <= n {
		return bio, ""
	}
	cut := n
	for i := n; i < min(len(runes), n+400); i++ {
		if (runes[i] == '.' || runes[i] == '!' || runes[i] == '?') && (i+1 == len(runes) || unicode.IsSpace(runes[i+1])) {
			cut = i + 1
			break
		}
	}
	if cut == n { // no end of sentence near: the last space
		for i := n; i > n/2; i-- {
			if unicode.IsSpace(runes[i]) {
				cut = i
				break
			}
		}
	}
	return strings.TrimSpace(string(runes[:cut])), strings.TrimSpace(string(runes[cut:]))
}
