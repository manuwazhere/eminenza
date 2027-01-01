package web

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// exploreMaxPages is how many pages of TMDB (20 titles each) a row of the
// full page loads at most.
const exploreMaxPages = 10

type sortOption struct {
	Key      string
	Label    string
	Selected bool
}

type explorePage struct {
	base
	Key     string
	Name    string
	Cards   []card
	Sorts   []sortOption
	Sort    string
	More    string // the address of the next page of titles; empty when there are no more
	Note    string // how the order is made, when it is made here
	Failed  string
	Loaded  int
	Ended   bool // there is nothing more to load
	Limited bool // the limit of pages is reached
	// FillBase is the address the script adds the columns and the titles to
	// when the grid does not fill the screen; Asked is how many titles the
	// address asked for (0: by pages).
	FillBase string
	Asked    int
}

// explore is a row of the home on its own page: all the titles TMDB offers
// for it, loaded by pages with "Carica altri", in the order chosen.
func (s *Server) explore(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	spec, ok := s.findRow(ctx, r.PathValue("key"))
	if !ok {
		s.failWith(w, r, http.StatusNotFound, "Riga non trovata.")
		return
	}
	// The lists of a kind and the genres are on the page of Esplora now: the old addresses lead there.
	if to, ok := legacyExplore(spec.Key, r.URL.Query().Get("ordine"), r.URL.Query().Get("pagine")); ok {
		redirect(w, r, to)
		return
	}
	order := r.URL.Query().Get("ordine")
	if !slices.Contains(spec.Sorts, order) {
		order = spec.Sorts[0]
	}
	pages, _ := strconv.Atoi(r.URL.Query().Get("pagine"))
	pages = min(max(pages, 1), exploreMaxPages)
	fill := readExploreFill(r.URL.Query())
	if fill.On() {
		pages = exploreMaxPages // as many as the titles need
	}
	name := spec.Name
	if name == "" {
		name = spec.Title
	}
	clientOrder := false
	pg := explorePage{base: base{Title: name, Root: root(r), Nav: "esplora"}, Key: spec.Key, Name: name, Sort: order}
	for _, k := range spec.Sorts {
		pg.Sorts = append(pg.Sorts, sortOption{Key: k, Label: sortLabels[k], Selected: k == order})
	}
	if !spec.Server && len(spec.Sorts) > 1 && order != sortTMDB {
		pg.Note = "TMDB non ordina questa lista: l'ordine vale solo per i titoli caricati finora (" + sortLabels[order] + ")."
		clientOrder = true
	}

	var results []tmdb.SearchResult
	last, total := 0, 0
	for p := 1; p <= pages; p++ {
		page, err := spec.Page(ctx, p, order)
		if err != nil {
			msg, _ := userMessage(err)
			s.log.Warn("explore page failed", "row", spec.Key, "page", p, "err", err)
			if p == 1 {
				pg.Failed = msg
			} else {
				pg.Note = "Non sono riuscito a caricare altri titoli: " + msg
			}
			break
		}
		results = append(results, page.Results...)
		last, total = p, page.TotalPages
		if page.TotalPages > 0 && p >= page.TotalPages {
			break
		}
		if fill.On() && uniqueWithPoster(results) >= fill.Titles {
			break
		}
	}
	if !spec.Server {
		sortResults(results, order)
	}
	cc := s.cardCtx(ctx)
	seen := map[string]bool{}
	for _, res := range results {
		id := fmt.Sprint(res.Kind, res.ID)
		if res.PosterPath == "" || seen[id] {
			continue
		}
		seen[id] = true
		pg.Cards = append(pg.Cards, cardOf(res, cc))
	}
	base := fmt.Sprintf("esplora/%s?ordine=%s", spec.Key, order)
	pg.FillBase, pg.Asked = base, fill.Titles
	if fill.On() && len(pg.Cards) > fill.Titles { // the pages read had more than the rows asked: they are the next load
		pg.Cards = pg.Cards[:fill.Titles]
		pg.More = fill.next().addTo(base)
	}
	pg.Loaded = len(pg.Cards)
	switch {
	case pg.Failed != "" || pg.More != "":
	case total > 0 && last >= total:
		pg.Ended = true
	case last >= exploreMaxPages:
		pg.Limited = true
	case fill.On():
		pg.More = fill.next().addTo(base)
	case last == pages:
		pg.More = fmt.Sprintf("%s&pagine=%d", base, pages+1)
	}
	if clientOrder && pg.More != "" {
		pg.Note += " Con «Carica altri» se ne aggiungono, e si rimettono in ordine."
	}
	s.render(w, http.StatusOK, "explore", "", pg)
}

// sortResults orders titles loaded from a list TMDB does not order.
func sortResults(res []tmdb.SearchResult, order string) {
	switch order {
	case sortVote:
		sort.SliceStable(res, func(i, j int) bool { return res[i].VoteAverage > res[j].VoteAverage })
	case sortNewest:
		sort.SliceStable(res, func(i, j int) bool {
			a, b := res[i].ReleaseDate, res[j].ReleaseDate
			if a.IsZero() != b.IsZero() {
				return !a.IsZero()
			}
			return a.After(b)
		})
	case sortOldest:
		sort.SliceStable(res, func(i, j int) bool {
			a, b := res[i].ReleaseDate, res[j].ReleaseDate
			if a.IsZero() != b.IsZero() {
				return !a.IsZero()
			}
			return a.Before(b)
		})
	case sortTitle:
		sort.SliceStable(res, func(i, j int) bool { return strings.ToLower(res[i].Title) < strings.ToLower(res[j].Title) })
	}
}

// The orders of the page of Esplora, as they are written in the address.
const (
	orderTrending = "tendenza"
	orderPopular  = "popolari"
	orderVote     = "votati"
	orderNew      = "novita"
	orderUpcoming = "in-uscita"
)

var orderLabels = map[string]string{
	orderTrending: "In tendenza", orderPopular: "Popolari", orderVote: "Più votati", orderNew: "Novità", orderUpcoming: "In uscita",
}

// kindWord is how a kind is written in the address of Esplora.
func kindWord(k tmdb.Kind) string {
	if k == tmdb.KindShow {
		return "serie"
	}
	return "film"
}

// The filters of the page of Esplora, as they are written in the address:
// the original language of the settings, or what is in a subscription in the
// region. A filter combines with the genre and the order.
const (
	filterNone      = ""
	filterLanguage  = "it"
	filterStreaming = "streaming"
)

// exploreOrders are the orders that make sense for the page: "In tendenza"
// only when no genre and no filter is chosen (TMDB has no trending list by
// genre, nor filtered).
func exploreOrders(genre int, filter string) []string {
	if genre > 0 || filter != filterNone {
		return []string{orderPopular, orderVote, orderNew, orderUpcoming}
	}
	return []string{orderTrending, orderPopular, orderVote, orderNew, orderUpcoming}
}

// exploreURL is the address of the page of Esplora for a choice, relative to the root of the site.
func exploreURL(kind tmdb.Kind, genre int, order string, pages int) string {
	return exploreFilterURL(kind, genre, filterNone, order, pages)
}

// exploreFilterURL is exploreURL with a filter.
func exploreFilterURL(kind tmdb.Kind, genre int, filter, order string, pages int) string {
	u := fmt.Sprintf("esplora/?tipo=%s", kindWord(kind))
	if genre > 0 {
		u += fmt.Sprintf("&genere=%d", genre)
	}
	if filter != filterNone {
		u += "&filtro=" + filter
	}
	if order != "" {
		u += "&ordine=" + order
	}
	if pages > 1 {
		u += fmt.Sprintf("&pagine=%d", pages)
	}
	return u
}

// exploreHref is the address a row of the home leads to: the page of
// Esplora for the lists and the genres it covers, the page of the row itself
// for the others.
func exploreHref(key string) string {
	if to, ok := legacyExplore(key, "", ""); ok {
		return to
	}
	return "esplora/" + key
}

// legacyExplore maps the address of a row of the old pages of Esplora to the
// new page: the popular movies and shows, what comes out soon, a genre. The
// trending list (of both kinds) and the related titles keep their own pages.
func legacyExplore(key, oldOrder, pages string) (string, bool) {
	var kind tmdb.Kind
	var genre int
	order := orderVote // a genre row of the home shows the best voted
	switch {
	case key == "film-popolari":
		kind, order = tmdb.KindMovie, orderPopular
	case key == "serie-popolari":
		kind, order = tmdb.KindShow, orderPopular
	case key == "prossime-uscite":
		kind, order = tmdb.KindMovie, orderUpcoming
	case key == "film-italiani" || key == "serie-italiane":
		kind = tmdb.KindMovie
		if key == "serie-italiane" {
			kind = tmdb.KindShow
		}
		n, _ := strconv.Atoi(pages)
		return exploreFilterURL(kind, 0, filterLanguage, orderPopular, n), true
	case strings.HasPrefix(key, "genere-"):
		k, id, ok := strings.Cut(strings.TrimPrefix(key, "genere-"), "-")
		n, err := strconv.Atoi(id)
		if !ok || err != nil || n <= 0 || !tmdb.Kind(k).Valid() {
			return "", false
		}
		kind, genre = tmdb.Kind(k), n
	default:
		return "", false
	}
	switch oldOrder { // what the old page was asked for
	case sortVote:
		order = orderVote
	case sortPopular:
		order = orderPopular
	case sortNewest:
		order = orderNew
	}
	n, _ := strconv.Atoi(pages)
	return exploreURL(kind, genre, order, n), true
}

// exploreChoice is a button of the page of Esplora: where it leads, and whether it is the current one.
type exploreChoice struct {
	Label   string
	Href    string
	Get     string // what htmx asks for, when it is not the address (the kind does not carry the order: the form of the order is included)
	Current bool
}

type exploreHomePage struct {
	base
	Kinds   []exploreChoice
	Genres  []exploreChoice
	Orders  []sortOption
	Kind    string // film or serie, for the form of the order
	Genre   int
	Filters []sortOption // Tutti · Solo italiani · In streaming in Italia
	Cards   []card
	More    string
	Note    string
	Failed  string
	Loaded  int
	Ended   bool
	Limited bool
	// FillBase and Asked: see explorePage.
	FillBase string
	Asked    int
}

// exploreFetch reads a page of the list that a choice stands for.
func (s *Server) exploreFetch(ctx context.Context, kind tmdb.Kind, genre int, filter, order string, page int) (tmdb.Page, error) {
	t := s.opt.TMDB
	opts := tmdb.DiscoverOptions{Genre: genre, Page: page}
	switch filter {
	case filterLanguage:
		opts.OriginalLanguage = s.opt.Config.DiscoverLanguage
	case filterStreaming:
		opts.Streaming = true
	}
	filtered := filter != filterNone
	votes, few := 500, 50
	if kind == tmdb.KindShow {
		votes, few = 200, 20
	}
	switch order {
	case orderTrending: // never with a filter or a genre: exploreOrders leaves it out
		return t.TrendingKindPage(ctx, kind, page)
	case orderUpcoming:
		if genre == 0 && !filtered && kind == tmdb.KindMovie {
			return t.UpcomingPage(ctx, page) // the list of TMDB, made for the region
		}
		opts.Sort = tmdb.SortUpcoming
	case orderVote:
		opts.Sort, opts.MinVotes = tmdb.SortVote, votes // a title with ten votes can have a perfect average
	case orderNew:
		opts.Sort, opts.MinVotes = tmdb.SortNewest, few // a few votes, so that what nobody has seen does not fill the page
	default: // popular
		if genre == 0 && !filtered {
			return t.PopularPage(ctx, kind, page)
		}
	}
	return t.DiscoverPage(ctx, kind, opts)
}

// exploreHome is the page of Esplora: movies or shows, a genre or all of
// them, an order, and the titles below, loaded by pages with "Carica altri".
// Everything is in the address (tipo, genere, ordine, pagine), so that back
// and bookmarks work.
func (s *Server) exploreHome(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	q := r.URL.Query()
	kind := tmdb.KindMovie
	if q.Get("tipo") == "serie" {
		kind = tmdb.KindShow
	}
	genre, _ := strconv.Atoi(q.Get("genere"))
	genres, gerr := s.opt.TMDB.Genres(ctx, kind)
	if gerr != nil {
		s.log.Warn("genres not read", "kind", kind, "err", gerr)
	}
	genres = slices.Clone(genres) // the list is the cache's: sorting it in place would race
	sort.SliceStable(genres, func(i, j int) bool { return strings.ToLower(genres[i].Name) < strings.ToLower(genres[j].Name) })
	known := false
	for _, g := range genres {
		known = known || g.ID == genre
	}
	if !known { // a genre of the other kind, or one TMDB does not have: all of them
		genre = 0
	}
	filter := s.exploreFilter(q.Get("filtro"))
	orders := exploreOrders(genre, filter)
	order := q.Get("ordine")
	if !slices.Contains(orders, order) {
		order = orders[0]
	}
	pages, _ := strconv.Atoi(q.Get("pagine"))
	pages = min(max(pages, 1), exploreMaxPages)
	fill := readExploreFill(q)
	if fill.On() {
		pages = exploreMaxPages
	}

	pg := exploreHomePage{base: base{Title: "Esplora", Root: root(r), Nav: "esplora"}, Kind: kindWord(kind), Genre: genre}
	pg.Filters = s.exploreFilters(kind, filter)
	for _, k := range []tmdb.Kind{tmdb.KindMovie, tmdb.KindShow} {
		pg.Kinds = append(pg.Kinds, exploreChoice{Label: map[tmdb.Kind]string{tmdb.KindMovie: "Film", tmdb.KindShow: "Serie"}[k],
			Href: exploreFilterURL(k, 0, filter, order, 1), Get: exploreURL(k, 0, "", 1), Current: k == kind}) // every order makes sense with no genre
	}
	pg.Genres = append(pg.Genres, exploreChoice{Label: "Tutti", Href: exploreFilterURL(kind, 0, filter, order, 1), Current: genre == 0})
	genreOrder := order
	if genreOrder == orderTrending { // TMDB has no trending list by genre
		genreOrder = orderPopular
	}
	for _, g := range genres {
		pg.Genres = append(pg.Genres, exploreChoice{Label: upperFirst(g.Name), Href: exploreFilterURL(kind, g.ID, filter, genreOrder, 1), Current: g.ID == genre})
	}
	for _, o := range orders {
		pg.Orders = append(pg.Orders, sortOption{Key: o, Label: orderLabels[o], Selected: o == order})
	}

	var results []tmdb.SearchResult
	last, total := 0, 0
	for p := 1; p <= pages; p++ {
		page, err := s.exploreFetch(ctx, kind, genre, filter, order, p)
		if err != nil {
			msg, _ := userMessage(err)
			s.log.Warn("explore page failed", "kind", kind, "genre", genre, "order", order, "page", p, "err", err)
			if p == 1 {
				pg.Failed = msg
			} else {
				pg.Note = "Non sono riuscito a caricare altri titoli: " + msg
			}
			break
		}
		results = append(results, page.Results...)
		last, total = p, page.TotalPages
		if page.TotalPages > 0 && p >= page.TotalPages {
			break
		}
		if fill.On() && uniqueWithPoster(results) >= fill.Titles {
			break
		}
	}
	cc := s.cardCtx(ctx)
	seen := map[string]bool{}
	for _, res := range results {
		id := fmt.Sprint(res.Kind, res.ID)
		if res.PosterPath == "" || seen[id] {
			continue
		}
		seen[id] = true
		pg.Cards = append(pg.Cards, cardOf(res, cc))
	}
	base := exploreFilterURL(kind, genre, filter, order, 1)
	pg.FillBase, pg.Asked = base, fill.Titles
	if fill.On() && len(pg.Cards) > fill.Titles { // the pages read had more than the rows asked: they are the next load
		pg.Cards = pg.Cards[:fill.Titles]
		pg.More = fill.next().addTo(base)
	}
	pg.Loaded = len(pg.Cards)
	switch {
	case pg.Failed != "" || pg.More != "":
	case total > 0 && last >= total:
		pg.Ended = true
	case last >= exploreMaxPages:
		pg.Limited = true
	case fill.On():
		pg.More = fill.next().addTo(base)
	case last == pages:
		pg.More = exploreFilterURL(kind, genre, filter, order, pages+1)
	}
	s.render(w, http.StatusOK, "exploreindex", "", pg)
}

// exploreFilter reads the filter of the address: one of the filters offered
// (the language only when the settings have one), otherwise none.
func (s *Server) exploreFilter(v string) string {
	switch {
	case v == filterStreaming:
		return filterStreaming
	case v == filterLanguage && s.opt.Config.DiscoverLanguage != "":
		return filterLanguage
	}
	return filterNone
}

// exploreFilters are the choices of the filter: all, the original language
// of the settings (named after it) and the streaming offers of the region.
func (s *Server) exploreFilters(kind tmdb.Kind, current string) []sortOption {
	out := []sortOption{{Key: filterNone, Label: "Tutti", Selected: current == filterNone}}
	if lang := s.opt.Config.DiscoverLanguage; lang != "" {
		label := "Solo italiani"
		if lang != "it" {
			label = "Solo in " + lang
		}
		out = append(out, sortOption{Key: filterLanguage, Label: label, Selected: current == filterLanguage})
	}
	return append(out, sortOption{Key: filterStreaming, Label: "In streaming" + s.regionWords(), Selected: current == filterStreaming})
}

// upperFirst puts a capital on the first letter: TMDB writes some genres in lower case («televisione film»).
func upperFirst(s string) string {
	for i, r := range s {
		return string(unicode.ToUpper(r)) + s[i+len(string(r)):]
	}
	return s
}
