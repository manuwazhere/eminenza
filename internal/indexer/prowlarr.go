package indexer

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/svcerr"
)

const (
	// DefaultRequestTimeout is generous: indexers behind FlareSolverr
	// (Alfa...) can take tens of seconds to answer.
	DefaultRequestTimeout = 60 * time.Second
	DefaultSearchTimeout  = 180 * time.Second

	maxBodySize    = 16 << 20
	maxTorrentSize = 10 << 20

	catMovies = "2000"
	catTV     = "5000"
)

// ProwlarrOptions configures a Prowlarr client.
type ProwlarrOptions struct {
	URL      string
	APIKey   string
	Indexers []int // Prowlarr indexer ids; empty means every enabled torrent indexer

	RequestTimeout time.Duration // each request; DefaultRequestTimeout when 0
	SearchTimeout  time.Duration // a whole search on all indexers; DefaultSearchTimeout when 0
	Prefer         Prefer        // GRAB_PREFER; PreferMagnet when empty
	// Sealer seals the magnets, whose trackers can carry the passkey of the
	// user (message 516); nil leaves them in clear (tests).
	Sealer *Sealer

	HTTPClient *http.Client // timeouts come from contexts, not from the client
}

// Prowlarr searches the indexers of a Prowlarr instance through their
// Torznab feeds ({url}/{id}/api). It is safe for concurrent use.
type Prowlarr struct {
	base   string
	apiKey string
	ids    []int
	http   *http.Client

	requestTimeout time.Duration
	searchTimeout  time.Duration
	prefer         Prefer
	sealer         *Sealer

	mu   sync.Mutex
	caps map[int]caps
}

// NewProwlarr returns a client. It does not contact Prowlarr.
func NewProwlarr(opts ProwlarrOptions) (*Prowlarr, error) {
	u, err := url.Parse(strings.TrimRight(opts.URL, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("invalid prowlarr url %q", opts.URL)
	}
	if opts.APIKey == "" {
		return nil, errors.New("prowlarr api key must not be empty")
	}
	hc := &http.Client{}
	if opts.HTTPClient != nil {
		c := *opts.HTTPClient // its own policy for redirects, the caller's untouched
		hc = &c
	}
	hc.CheckRedirect = checkRedirect
	p := &Prowlarr{
		base: u.String(), apiKey: opts.APIKey, ids: opts.Indexers, http: hc, caps: map[int]caps{},
		requestTimeout: cmp.Or(opts.RequestTimeout, DefaultRequestTimeout),
		searchTimeout:  cmp.Or(opts.SearchTimeout, DefaultSearchTimeout),
		prefer:         cmp.Or(opts.Prefer, PreferMagnet),
		sealer:         opts.Sealer,
	}
	return p, nil
}

// Name implements Indexer.
func (p *Prowlarr) Name() string { return "prowlarr" }

// APIError is an error reported by a Torznab feed.
type APIError struct {
	Code        string
	Description string
}

func (e *APIError) Error() string { return fmt.Sprintf("torznab error %s: %s", e.Code, e.Description) }

// IndexerInfo is a Prowlarr indexer.
type IndexerInfo struct {
	ID   int
	Name string
}

// Indexers returns the indexers searches go to: the configured ones, or every
// enabled torrent indexer.
func (p *Prowlarr) Indexers(ctx context.Context) ([]IndexerInfo, error) {
	var list []struct {
		ID       int    `json:"id"`
		Name     string `json:"name"`
		Enable   bool   `json:"enable"`
		Protocol string `json:"protocol"`
	}
	body, err := p.get(ctx, p.base+"/api/v1/indexer", true)
	if err == nil {
		err = json.Unmarshal(body, &list)
	}
	if err != nil {
		if len(p.ids) == 0 {
			return nil, fmt.Errorf("list prowlarr indexers: %w", err)
		}
		// Configured ids still work without names.
		out := make([]IndexerInfo, len(p.ids))
		for i, id := range p.ids {
			out[i] = IndexerInfo{ID: id, Name: "#" + strconv.Itoa(id)}
		}
		return out, nil
	}

	names := map[int]string{}
	var all []IndexerInfo
	for _, ix := range list {
		names[ix.ID] = ix.Name
		if ix.Enable && ix.Protocol == "torrent" {
			all = append(all, IndexerInfo{ID: ix.ID, Name: ix.Name})
		}
	}
	if len(p.ids) == 0 {
		return all, nil
	}
	out := make([]IndexerInfo, 0, len(p.ids))
	for _, id := range p.ids {
		name, ok := names[id]
		if !ok {
			return nil, fmt.Errorf("prowlarr indexer %d not found", id)
		}
		out = append(out, IndexerInfo{ID: id, Name: name})
	}
	return out, nil
}

// Search implements Indexer. All indexers are searched in parallel, within
// the search timeout; the queries for one indexer run one after the other,
// each within the request timeout. An indexer that times out is not queried
// again in this search.
func (p *Prowlarr) Search(ctx context.Context, q Query) ([]Release, []Status, error) {
	return p.SearchEach(ctx, q, nil)
}

// SearchEach is Search that also calls each, when it is not nil, as soon as an
// indexer is done: with that indexer's releases (not deduplicated against the
// other indexers) and its status, Elapsed and Distinct included. The calls are
// serialised, so each needs no lock of its own, and run on the indexer's
// goroutine: each must not block for long. The return value is the one of
// Search.
func (p *Prowlarr) SearchEach(ctx context.Context, q Query, each func(rs []Release, st Status)) ([]Release, []Status, error) {
	ctx, cancel := context.WithTimeout(ctx, p.searchTimeout)
	defer cancel()

	indexers, err := p.Indexers(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(indexers) == 0 {
		return nil, nil, errors.New("no enabled torrent indexers in prowlarr")
	}

	TellAsked(ctx, len(indexers))
	results := make([][]Release, len(indexers))
	statuses := make([]Status, len(indexers))
	var eachMu sync.Mutex
	var wg sync.WaitGroup
	for i, ix := range indexers {
		wg.Go(func() {
			start := time.Now()
			results[i], statuses[i] = p.searchIndexer(ctx, ix, q)
			statuses[i].Elapsed = time.Since(start)
			ids := map[string]bool{}
			for _, r := range results[i] {
				ids[r.ID()] = true
			}
			statuses[i].Distinct = len(ids)
			if each != nil {
				eachMu.Lock()
				defer eachMu.Unlock()
				each(results[i], statuses[i])
			}
		})
	}
	wg.Wait()

	var all []Release
	for _, rs := range results {
		all = append(all, rs...)
	}
	kept, dups := dedup(all)
	byName := map[string]*Status{}
	for i := range statuses {
		byName[statuses[i].Indexer] = &statuses[i]
	}
	for _, d := range dups {
		if st := byName[d.lost.Indexer]; st != nil {
			st.Dropped = append(st.Dropped, Dropped{
				Title: d.lost.Title, Reason: DropDuplicate, KeptBy: d.kept.Title + " [" + d.kept.Indexer + "]",
			})
		}
	}
	return kept, statuses, nil
}

func (p *Prowlarr) searchIndexer(ctx context.Context, ix IndexerInfo, q Query) ([]Release, Status) {
	st := Status{Indexer: ix.Name}
	c, err := p.indexerCaps(ctx, ix.ID)
	if err != nil {
		p.fail(ctx, &st, fmt.Errorf("caps: %w", err))
		return nil, st
	}
	plans := plan(q, c)
	st.Planned = len(plans)
	var out []Release
	for _, params := range plans {
		start := time.Now()
		rs, items, dropped, attrs, err := p.torznab(ctx, ix, params)
		st.Queries = append(st.Queries, QueryStatus{Params: describe(params), Items: items, Elapsed: time.Since(start), Err: err})
		if err != nil {
			if p.fail(ctx, &st, err) {
				break // timed out or disabled: the next queries would fail too
			}
			continue
		}
		st.Done++
		st.Items += items
		st.Releases += len(rs)
		st.Dropped = append(st.Dropped, dropped...)
		for name, n := range attrs {
			if st.Attrs == nil {
				st.Attrs = map[string]int{}
			}
			st.Attrs[name] += n
		}
		out = append(out, rs...)
	}
	return out, st
}

// describe renders search parameters for people: `t=search q="heat 1995"`.
func describe(params url.Values) string {
	keys := slices.Sorted(maps.Keys(params))
	parts := []string{"t=" + params.Get("t")}
	for _, k := range keys {
		switch k {
		case "t", "apikey":
		case "q":
			parts = append(parts, fmt.Sprintf("q=%q", params.Get(k)))
		default:
			parts = append(parts, k+"="+params.Get(k))
		}
	}
	return strings.Join(parts, " ")
}

// fail records err in st and reports whether the indexer should not be
// queried again in this search (timeout, or disabled by Prowlarr).
func (p *Prowlarr) fail(ctx context.Context, st *Status, err error) bool {
	var te *TimeoutError
	var de *DisabledError
	switch {
	case errors.As(err, &de):
		st.Disabled = de.Message
	case errors.As(err, &te):
		st.Timeout = te.Limit
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		st.Timeout, st.SearchTimedOut = p.searchTimeout, true
	default:
		st.Errors = append(st.Errors, err)
		return false
	}
	return true
}

// StatusError is an answer of Prowlarr to the download of a .torrent that is
// not the file: with a 5xx, the indexer behind it did not give it.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("unexpected status %d", e.Code) }

// TimeoutError is returned when a request exceeds the request timeout.
type TimeoutError struct {
	Limit time.Duration
}

func (e *TimeoutError) Error() string { return fmt.Sprintf("no answer within %s", e.Limit) }

// DisabledError is returned when Prowlarr refuses to query an indexer it
// disabled after recent failures (HTTP 429).
type DisabledError struct {
	Message string // Prowlarr's explanation, e.g. "Indexer is disabled till ... due to recent failures."
}

func (e *DisabledError) Error() string { return "indexer disabled by prowlarr: " + e.Message }

// disabled reports whether a Torznab error says the indexer is disabled.
func disabled(e *APIError) bool {
	return e.Code == "429" || strings.Contains(strings.ToLower(e.Description), "disabled")
}

// caps is what an indexer's Torznab feed supports.
type caps struct {
	search, tv, movie mode
}

type mode struct {
	available bool
	params    map[string]bool
}

func (p *Prowlarr) indexerCaps(ctx context.Context, id int) (caps, error) {
	p.mu.Lock()
	c, ok := p.caps[id]
	p.mu.Unlock()
	if ok {
		return c, nil
	}

	body, err := p.get(ctx, p.feedURL(id, url.Values{"t": {"caps"}}), false)
	if err != nil {
		return caps{}, err
	}
	var doc struct {
		XMLName     xml.Name
		Code        string `xml:"code,attr"`
		Description string `xml:"description,attr"`
		Searching   struct {
			Search      capsMode `xml:"search"`
			TVSearch    capsMode `xml:"tv-search"`
			MovieSearch capsMode `xml:"movie-search"`
		} `xml:"searching"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return caps{}, fmt.Errorf("decode caps: %w", err)
	}
	if doc.XMLName.Local == "error" {
		apiErr := &APIError{Code: doc.Code, Description: doc.Description}
		if disabled(apiErr) {
			return caps{}, &DisabledError{Message: doc.Description}
		}
		return caps{}, apiErr
	}
	if doc.XMLName.Local != "caps" {
		return caps{}, notTorznab(doc.XMLName.Local)
	}
	c = caps{search: doc.Searching.Search.mode(), tv: doc.Searching.TVSearch.mode(), movie: doc.Searching.MovieSearch.mode()}

	p.mu.Lock()
	p.caps[id] = c
	p.mu.Unlock()
	return c, nil
}

type capsMode struct {
	Available       string `xml:"available,attr"`
	SupportedParams string `xml:"supportedParams,attr"`
}

func (m capsMode) mode() mode {
	md := mode{available: m.Available == "yes", params: map[string]bool{}}
	for _, p := range strings.Split(m.SupportedParams, ",") {
		if p = strings.TrimSpace(strings.ToLower(p)); p != "" {
			md.params[p] = true
		}
	}
	return md
}

// plan turns q into at most maxQueries(q) (MaxQueries, or MaxSeasonQueries for
// a whole season) Torznab searches for an indexer with
// capabilities c, most useful first:
//  1. an id search (imdbid, tmdbid, tvdbid) in the movie or TV mode, when the
//     indexer supports one, with season and episode as parameters;
//  2. always, a text search for each title: with the year for movies, then
//     without it while there is room. Text searches are generic (t=search)
//     and have no category: some indexers, such as Alfa through Prowlarr,
//     turn a category or a specific mode into a search of their own section
//     and miss releases filed elsewhere. Season and episode go in the text.
//
// A whole-season search has a different text order and a higher cap, see
// below.
//
// Unrelated results are dropped later by the title filter.
func plan(q Query, c caps) []url.Values {
	var out []url.Values
	seen := map[string]bool{}
	limit := maxQueries(q)
	add := func(v url.Values) {
		if k := v.Encode(); !seen[k] && len(out) < limit {
			seen[k] = true
			out = append(out, v)
		}
	}

	if text := strings.TrimSpace(q.Text); text != "" {
		add(url.Values{"t": {"search"}, "q": {text}})
		return out
	}

	m, t, cat := c.movie, "movie", catMovies
	if q.TV {
		m, t, cat = c.tv, "tvsearch", catTV
	}
	if ids := idParams(q, m); m.available && len(ids) > 0 && !isSpecial(q) {
		v := url.Values{"t": {t}, "cat": {cat}}
		for k, val := range ids {
			v[k] = val
		}
		if q.TV && q.Season > 0 && m.params["season"] {
			v.Set("season", strconv.Itoa(q.Season))
			if q.Episode > 0 && m.params["ep"] {
				v.Set("ep", strconv.Itoa(q.Episode))
			}
		}
		add(v)
	}

	suffix := ""
	if m := Marker(q); m != "" {
		suffix = " " + m
	}
	text := func(s string) { add(url.Values{"t": {"search"}, "q": {s}}) }
	var titles []string
	for _, title := range q.Titles {
		if title = strings.TrimSpace(title); title != "" {
			titles = append(titles, title)
		}
	}
	if !q.TV && q.Year > 0 {
		for _, title := range titles {
			text(title + " " + strconv.Itoa(q.Year))
		}
	}
	// A season pack is also searched by the words in the name: many packs
	// are named "Title Season 01" or "Title Stagione 1" and match "Title S01"
	// in no tracker's full-text search. For a whole season the first (it-IT)
	// title therefore goes first with all three forms, right after the id
	// search, and only then the other titles as "Title S01". With a show that
	// has many alternative names the cap used to cut these two words-based
	// queries; the season cap is two higher than the usual one, so the id
	// search and the "Title S01" of the first five titles (six without the id
	// search), which are all the name searches the usual cap allowed, are
	// still there.
	if isSeasonSearch(q) && len(titles) > 0 {
		text(titles[0] + suffix)
		text(fmt.Sprintf("%s Season %02d", titles[0], q.Season))
		text(fmt.Sprintf("%s Stagione %d", titles[0], q.Season))
		titles = titles[1:]
	}
	for _, title := range titles {
		text(title + suffix)
	}
	return out
}

func idParams(q Query, m mode) url.Values {
	v := url.Values{}
	// Newznab ids are numeric: "tt0091605" is sent as "0091605", as Radarr does.
	if imdb := strings.TrimPrefix(q.IMDbID, "tt"); imdb != "" && m.params["imdbid"] {
		v.Set("imdbid", imdb)
	}
	if q.TMDBID > 0 && m.params["tmdbid"] {
		v.Set("tmdbid", strconv.Itoa(q.TMDBID))
	}
	if q.TV && q.TVDBID > 0 && m.params["tvdbid"] {
		v.Set("tvdbid", strconv.Itoa(q.TVDBID))
	}
	return v
}

func (p *Prowlarr) feedURL(id int, params url.Values) string {
	v := url.Values{"apikey": {p.apiKey}}
	for k, vals := range params {
		v[k] = vals
	}
	return p.base + "/" + strconv.Itoa(id) + "/api?" + v.Encode()
}

type feed struct {
	XMLName     xml.Name
	Code        string `xml:"code,attr"`
	Description string `xml:"description,attr"`
	Items       []struct {
		Title     string   `xml:"title"`
		GUID      string   `xml:"guid"`
		Comments  string   `xml:"comments"`
		Link      string   `xml:"link"`
		PubDate   string   `xml:"pubDate"`
		Size      int64    `xml:"size"`
		Category  []string `xml:"category"`
		Enclosure struct {
			URL    string `xml:"url,attr"`
			Length int64  `xml:"length,attr"`
		} `xml:"enclosure"`
		Attrs []struct {
			Name  string `xml:"name,attr"`
			Value string `xml:"value,attr"`
		} `xml:"attr"` // torznab:attr
	} `xml:"channel>item"`
}

// notTorznab is the error of an answer that is XML and not of Torznab, as the
// page of a proxy in front of Prowlarr: with no items in it, it is no search
// that found nothing.
func notTorznab(root string) error {
	return svcerr.New("Prowlarr", svcerr.Unreachable, fmt.Errorf("the answer is a document %q, not of torznab", root))
}

// torznab runs one search. It returns the valid releases, the number of
// items in the answer, the items left out and, for each torznab:attr name
// (lower case) in the answer, the number of items that have it.
func (p *Prowlarr) torznab(ctx context.Context, ix IndexerInfo, params url.Values) ([]Release, int, []Dropped, map[string]int, error) {
	body, err := p.get(ctx, p.feedURL(ix.ID, params), false)
	if err != nil {
		return nil, 0, nil, nil, err
	}
	var f feed
	if err := xml.Unmarshal(body, &f); err != nil {
		return nil, 0, nil, nil, fmt.Errorf("decode torznab feed: %w", err)
	}
	if f.XMLName.Local == "error" {
		apiErr := &APIError{Code: f.Code, Description: f.Description}
		if disabled(apiErr) {
			return nil, 0, nil, nil, &DisabledError{Message: f.Description}
		}
		return nil, 0, nil, nil, apiErr
	}
	if f.XMLName.Local != "rss" {
		return nil, 0, nil, nil, notTorznab(f.XMLName.Local)
	}
	var dropped []Dropped
	attrs := map[string]int{}

	out := make([]Release, 0, len(f.Items))
	for _, it := range f.Items {
		r := Release{
			Indexer:     ix.Name,
			Title:       strings.TrimSpace(it.Title),
			GUID:        strings.TrimSpace(it.GUID),
			DownloadURL: strings.TrimSpace(it.Enclosure.URL),
			Size:        it.Size,
			Published:   parsePubDate(it.PubDate),
			Details:     DetailsURL(it.Comments, it.GUID),
		}
		if r.DownloadURL == "" {
			r.DownloadURL = strings.TrimSpace(it.Link)
		}
		addCategory := func(v string) {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && !slices.Contains(r.Categories, n) {
				r.Categories = append(r.Categories, n)
			}
		}
		for _, c := range it.Category {
			addCategory(c)
		}
		if r.Size == 0 {
			r.Size = it.Enclosure.Length
		}
		var seeders, peers, leechers *int
		seen := map[string]bool{}
		for _, a := range it.Attrs {
			name := strings.ToLower(strings.TrimSpace(a.Name))
			if name != "" && !seen[name] {
				seen[name] = true
				attrs[name]++
			}
			switch name {
			case "seeders":
				r.Seeders, _ = strconv.Atoi(a.Value)
				seeders = optInt(a.Value)
			case "peers":
				r.Peers, _ = strconv.Atoi(a.Value)
				peers = optInt(a.Value)
			case "grabs":
				r.Grabs = optInt(a.Value)
			case "leechers":
				leechers = optInt(a.Value)
				r.Leechers = leechers
			case "infohash":
				r.InfoHash = strings.ToLower(strings.TrimSpace(a.Value))
			case "magneturl":
				r.MagnetURL = strings.TrimSpace(a.Value)
			case "category":
				addCategory(a.Value)
			case "size":
				if r.Size == 0 {
					r.Size, _ = strconv.ParseInt(a.Value, 10, 64)
				}
			}
		}
		r.Size = withoutSeeders(r.Size, r.Seeders)
		if !seen["leechers"] && seeders != nil && peers != nil && *peers >= *seeders {
			n := *peers - *seeders
			r.Leechers = &n
		}
		if strings.HasPrefix(r.DownloadURL, "magnet:") {
			if r.MagnetURL == "" {
				r.MagnetURL = r.DownloadURL
			}
			r.DownloadURL = ""
		}
		if r.Title == "" || (r.DownloadURL == "" && r.MagnetURL == "") {
			dropped = append(dropped, Dropped{Title: r.Title, Reason: DropInvalid})
			continue
		}
		r = Clean(r, nil, nil)
		r.MagnetURL = p.sealer.Seal(r.MagnetURL)
		out = append(out, r)
	}
	return out, len(f.Items), dropped, attrs, nil
}

// withoutSeeders is a size of Prowlarr without the seeders of the row that
// its definition of a site reads with it (message 496): «3.2 GB» and the 193
// seeders of the same cell arrive as 3.2193 GiB. Told by the numbers alone:
// a tenth of GiB followed by exactly the digits of the seeders, within the
// bytes the conversions cut off, is that tenth. Only when the number has at
// least three decimals: with two or fewer it may be what a site that writes
// two really wrote (3.25 and 5 seeders, 1.82 and 20, 4.63 and 300), and it
// stays, wrong by less than a tenth of GiB at most. Under 1 GiB the same
// happens with MB, by less than a tenth of MiB: left alone.
func withoutSeeders(size int64, seeders int) int64 {
	const gib, slack = 1 << 30, 2
	if size < gib || seeders < 10 {
		return size
	}
	digits := math.Pow10(len(strconv.Itoa(seeders)))
	n := math.Round(float64(size) / gib * 10 * digits)
	if math.Abs(n/10/digits*gib-float64(size)) > slack ||
		math.Mod(n, digits) != float64(seeders) || // not the digits of the seeders
		math.Mod(n, digits/10) == 0 { // two decimals or fewer
		return size
	}
	return int64(math.Floor(n/digits) / 10 * gib)
}

// optInt parses a torznab attribute value; nil when it is not a number.
func optInt(v string) *int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return nil
	}
	return &n
}

func parsePubDate(s string) time.Time {
	for _, layout := range []string{time.RFC1123Z, time.RFC1123} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t
		}
	}
	return time.Time{}
}

// Download implements Indexer.
func (p *Prowlarr) Download(ctx context.Context, r Release) (Payload, error) {
	var err error
	if r.MagnetURL, err = p.sealer.Open(r.MagnetURL); err != nil {
		if r.DownloadURL == "" {
			return Payload{}, fmt.Errorf("download %q: %w", r.Title, err)
		}
		r.MagnetURL = "" // the .torrent is still there
	}
	// With magnet preferred a valid magnet link is used as is; without one
	// (private indexers give only the .torrent) the .torrent is fetched.
	if p.prefer == PreferMagnet && r.MagnetURL != "" {
		if _, err := MagnetInfoHash(r.MagnetURL); err == nil {
			return Payload{Magnet: r.MagnetURL}, nil
		}
	}
	var fetchErr error
	if r.DownloadURL == "" {
		fetchErr = errors.New("no .torrent link")
	} else {
		pl, err := p.fetchTorrent(ctx, p.withKey(r.DownloadURL))
		if err == nil {
			return pl, nil
		}
		fetchErr = hideAddresses(p.redact(err))
	}
	if r.MagnetURL != "" {
		return Payload{Magnet: r.MagnetURL, TorrentErr: fetchErr}, nil
	}
	return Payload{}, fmt.Errorf("download %q: %w", r.Title, fetchErr)
}

// withKey puts the API key back into a link to this Prowlarr saved without
// it (StorableLink). Other links are left alone: the key never leaves for
// another host.
func (p *Prowlarr) withKey(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	// The same place, however PROWLARR_URL is written: Prowlarr writes the host
	// of its links in lower case and without a port that is the usual one.
	base, err := url.Parse(p.base)
	if err != nil || u.Scheme != base.Scheme || hostPort(u) != hostPort(base) || !strings.HasPrefix(u.Path, base.Path+"/") {
		return link
	}
	q := u.Query()
	if q.Get("apikey") != "" {
		return link
	}
	q.Set("apikey", p.apiKey)
	u.RawQuery = q.Encode()
	return u.String()
}

// fetchTorrent downloads a .torrent file. Prowlarr answers with a redirect to
// a magnet link for indexers that only have those.
func (p *Prowlarr) fetchTorrent(ctx context.Context, link string) (Payload, error) {
	rctx, cancel := context.WithTimeout(ctx, p.requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, link, nil)
	if err != nil {
		return Payload{}, fmt.Errorf("build download request: %w", err)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		err = p.timeout(ctx, rctx, err)
		var te *TimeoutError
		if !errors.As(err, &te) && ctx.Err() == nil && !p.sentElsewhere(err) {
			// No answer at all (refused, no route): Prowlarr is the problem.
			err = svcerr.New("Prowlarr", svcerr.Unreachable, err)
		}
		return Payload{}, fmt.Errorf("download torrent: %w", err)
	}
	defer resp.Body.Close()

	if loc := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 && strings.HasPrefix(loc, "magnet:") {
		return Payload{Magnet: loc}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Payload{}, fmt.Errorf("download torrent: %w", &StatusError{Code: resp.StatusCode})
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTorrentSize+1))
	if err != nil {
		return Payload{}, fmt.Errorf("download torrent: read: %w", err)
	}
	if len(body) > maxTorrentSize {
		return Payload{}, errors.New("download torrent: file too large")
	}
	if !isTorrentFile(body) {
		return Payload{}, errors.New("download torrent: response is not a .torrent file")
	}
	return Payload{Torrent: body}, nil
}

// sentElsewhere reports whether err is of an address that is not Prowlarr's:
// the site it sent the request to, with a redirect.
func (p *Prowlarr) sentElsewhere(err error) bool {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return false
	}
	to, terr := url.Parse(ue.URL)
	base, berr := url.Parse(p.base)
	return terr == nil && berr == nil && hostPort(to) != hostPort(base)
}

// hideAddresses is err with every address in its text cut to the host: the
// error of a redirect that fails has the address of the site, with the passkey
// of the user.
func hideAddresses(err error) error {
	msg := err.Error()
	if hidden := HideSecrets(msg, nil); hidden != msg {
		return &redactedError{msg: hidden, err: err}
	}
	return err
}

// get fetches rawURL. The API key goes in a header for the REST API and is
// already in the query string for Torznab feeds; it never appears in errors.
func (p *Prowlarr) get(ctx context.Context, rawURL string, apiHeader bool) ([]byte, error) {
	rctx, cancel := context.WithTimeout(ctx, p.requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, p.redact(fmt.Errorf("build request: %w", err))
	}
	if apiHeader {
		req.Header.Set("X-Api-Key", p.apiKey)
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, svcerr.New("Prowlarr", svcerr.Unreachable, p.redact(p.timeout(ctx, rctx, err)))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return nil, p.redact(fmt.Errorf("read %s: %w", req.URL.Path, p.timeout(ctx, rctx, err)))
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, svcerr.New("Prowlarr", svcerr.Rejected, fmt.Errorf("%s: prowlarr rejected the api key (status 401)", req.URL.Path))
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, &DisabledError{Message: p.redact(errors.New(errorText(body))).Error()}
	}
	// Torznab errors are XML documents, sometimes sent with a 4xx status:
	// the caller decodes them.
	if resp.StatusCode != http.StatusOK && !strings.Contains(string(body), "<error") {
		return nil, svcerr.New("Prowlarr", svcerr.Unreachable, fmt.Errorf("%s: unexpected status %d", req.URL.Path, resp.StatusCode))
	}
	return body, nil
}

// errorText extracts the description of a Torznab error document, or returns
// the start of a plain body.
func errorText(body []byte) string {
	var doc struct {
		XMLName     xml.Name
		Description string `xml:"description,attr"`
	}
	if xml.Unmarshal(body, &doc) == nil && doc.XMLName.Local == "error" && doc.Description != "" {
		return doc.Description
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	if s == "" {
		s = "HTTP 429"
	}
	return s
}

// timeout turns err into a *TimeoutError when the request context rctx hit
// the request timeout while the parent ctx is still alive.
func (p *Prowlarr) timeout(ctx, rctx context.Context, err error) error {
	if errors.Is(rctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return &TimeoutError{Limit: p.requestTimeout}
	}
	return err
}

// redactedError hides a key from an error message but keeps the chain.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

func (p *Prowlarr) redact(err error) error {
	if err == nil || p.apiKey == "" {
		return err
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		ue.URL = strings.ReplaceAll(ue.URL, url.QueryEscape(p.apiKey), "REDACTED")
		ue.URL = strings.ReplaceAll(ue.URL, p.apiKey, "REDACTED")
	}
	msg := err.Error()
	if !strings.Contains(msg, p.apiKey) && !strings.Contains(msg, url.QueryEscape(p.apiKey)) {
		return err
	}
	msg = strings.ReplaceAll(msg, p.apiKey, "REDACTED")
	msg = strings.ReplaceAll(msg, url.QueryEscape(p.apiKey), "REDACTED")
	return &redactedError{msg: msg, err: err}
}
