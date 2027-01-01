package cardigann

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/solver"
)

// Doer sends a request: *http.Client, or a client that solves challenges
// (internal/solver).
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Options configure an Engine.
type Options struct {
	// BaseURL replaces the first of the links of the definition (the domain
	// the user chose).
	BaseURL string
	// Settings are the values of the settings of the definition by name;
	// the missing ones take their default. A checkbox is "true" or "false".
	Settings map[string]string
	// Client sends the requests; nil is an http.Client with a timeout that
	// follows redirects only to the hosts of the definition.
	Client Doer
	// Wrap, when set, wraps the client (Client, or the default one): a
	// client that solves challenges (internal/solver).
	Wrap func(Doer) Doer
	// UserAgent is sent when the definition sets none.
	UserAgent string
	// Now is the clock of the relative dates; nil is time.Now.
	Now func() time.Time
	// Trackers are added to the magnets built from an info hash, as
	// Prowlarr does; none leaves them to the DHT.
	Trackers []string
	// Timeout bounds each request of the default client; 0 is 30s.
	Timeout time.Duration
	// Session are the cookies of a session opened before, by host (only
	// the hosts of the definition count): with them the engine searches
	// without a login until a page shows the session closed. Only the
	// default client keeps cookies.
	Session map[string][]*http.Cookie
	// OnSession, when set, gets the cookies of the session after each
	// login that worked (to keep them).
	OnSession func(map[string][]*http.Cookie)
	// LoginState, when set, runs a change on the state of the logins of the
	// indexer and keeps it, one change at a time; nil keeps it in the engine.
	LoginState func(change func(*LoginState))
	// PublicOnly makes the default client connect only to addresses of the
	// Internet, whatever the names resolve to, but for the hosts of
	// PrivateLinks (the links of an own definition).
	PublicOnly   bool
	PrivateLinks []string
	// OnSecured, when set, is told at every request that a link in http is
	// asked in https (Engine.secured).
	OnSecured func()
}

// Engine runs the searches of one definition.
type Engine struct {
	def   *Definition
	base  *url.URL
	hosts []string // Definition.Hosts
	https []string // Definition.HTTPSHosts
	// private: the requests can carry a session or a key of the user.
	private bool
	client  Doer
	config  map[string]string
	ua      string
	now     func() time.Time
	trs     []string

	selMu sync.Mutex
	sels  map[string]cascadia.Matcher // by the text of the selector, at most maxSelectors

	jar       *jar
	sess      session
	onSession func(map[string][]*http.Cookie)
	onSecured func()
	state     func(func(*LoginState))
	failing   atomic.Bool // LoginState can hold a trouble to forget when a search works
	// loginReached says that the login running got an answer of the site;
	// only the goroutine of that login touches it.
	loginReached bool
	// counted is the generation of the session whose trouble closedAgain
	// counted last; only the changes of state touch it.
	counted int

	mu    sync.Mutex
	last  time.Time
	delay time.Duration
}

// UnsupportedError is a definition that uses what is not implemented.
type UnsupportedError struct{ Features []string }

func (e *UnsupportedError) Error() string {
	return "definition not supported: " + strings.Join(e.Features, ", ")
}

// maxRows is how many rows of a page are read, maxSelectors how many
// compiled selectors an engine keeps.
const (
	maxRows      = 5000
	maxSelectors = 200
)

// MaxBody is the largest answer read from a site.
const MaxBody = 8 << 20

// DefaultUserAgent is the user agent of the requests when none is given.
const DefaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0"

// New prepares a definition for searches. A definition Check refuses is an
// *UnsupportedError.
func New(def *Definition, opts Options) (*Engine, error) {
	if f := def.Check(); len(f) > 0 {
		return nil, &UnsupportedError{Features: f}
	}
	raw := def.Links[0]
	if opts.BaseURL != "" {
		raw = opts.BaseURL
	}
	base, err := url.Parse(raw)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("definition %s: base address not http or https", def.ID)
	}
	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
	}
	e := &Engine{def: def, base: base, client: opts.Client, ua: opts.UserAgent, now: opts.Now,
		trs:   slices.Clone(opts.Trackers),
		delay: time.Duration(def.RequestDelay * float64(time.Second))}
	e.hosts = def.Hosts(opts.BaseURL, opts.Settings)
	e.https = def.HTTPSHosts(opts.BaseURL, opts.Settings)
	e.onSecured = opts.OnSecured
	e.private = def.Credentials()
	if e.now == nil {
		e.now = time.Now
	}
	if e.ua == "" {
		e.ua = DefaultUserAgent
	}
	e.jar = &jar{allowed: e.allowed, secure: base.Scheme == "https", now: e.now}
	e.onSession = opts.OnSession
	if e.state = opts.LoginState; e.state == nil {
		e.state = memoryState()
	}
	e.failing.Store(def.Login != nil)
	if e.client == nil {
		t := opts.Timeout
		if t <= 0 {
			t = 30 * time.Second
		}
		c := &http.Client{Timeout: t, CheckRedirect: e.checkRedirect, Jar: e.jar}
		if opts.PublicOnly {
			c.Transport = publicTransport()
			if len(opts.PrivateLinks) > 0 {
				c.Transport = guardedTransport(opts.PrivateLinks)
			}
		}
		e.client = c
	}
	if opts.Wrap != nil {
		e.client = opts.Wrap(e.client)
	}
	e.config = def.config(opts.Settings)
	if _, ok := e.config["sitelink"]; !ok {
		e.config["sitelink"] = base.String()
	}
	for host, cs := range opts.Session {
		if e.allowed(&url.URL{Scheme: "https", Host: host}) == nil && len(cs) > 0 {
			e.jar.set(host, cs)
		}
	}
	e.sess.open = !e.jar.empty() || e.bareSession()
	return e, nil
}

// publicTransport is shared by the engines of the catalog.
var publicTransport = sync.OnceValue(func() *http.Transport { return guardedTransport(nil) })

// Definition is the definition of the engine.
func (e *Engine) Definition() *Definition { return e.def }

func (e *Engine) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if e.private && req.URL.Scheme == "http" && via[len(via)-1].URL.Scheme == "https" {
		return errors.New("redirect from https to http refused: the session or the key would go in clear")
	}
	return e.allowed(req.URL)
}

// Owns reports whether link is one this engine would ask for: a magnet, or an
// address on the hosts of the definition.
func (e *Engine) Owns(link string) bool {
	if strings.HasPrefix(link, "magnet:") {
		return true
	}
	u, err := url.Parse(link)
	return err == nil && e.allowed(e.secured(u)) == nil
}

// allowed accepts only http and https addresses on the hosts of the
// definition: a template or a redirect never sends a request elsewhere. With
// the domain chosen in https and a session or a key to send, never http,
// that would send them in clear (what a page links in http is asked in https:
// secured).
func (e *Engine) allowed(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || !slices.Contains(e.hosts, strings.ToLower(u.Host)) {
		return fmt.Errorf("address outside the links of the definition: %s://%s", u.Scheme, u.Host)
	}
	if e.private && e.base.Scheme == "https" && u.Scheme == "http" {
		return fmt.Errorf("address in http on %s refused: the domain chosen is https, and the session or the key would go in clear", u.Host)
	}
	return nil
}

// secured is the address to ask for one that a page of the site gave, a
// download link or the action of the form of the login: with the domain chosen
// in https and a session or a key to send, one in http is asked in https, the
// same path and parameters, never in http (message 531, part 3, 3-bis). Only
// on a host the definition has in https, and with no port written but 80: any
// other stays as it is, and allowed refuses it. The addresses the definition
// itself writes do not come here, nor do the redirects.
func (e *Engine) secured(u *url.URL) *url.URL {
	if !e.private || e.base.Scheme != "https" || u.Scheme != "http" {
		return u
	}
	host := strings.TrimSuffix(u.Host, ":80")
	if !slices.Contains(e.https, strings.ToLower(host)) {
		return u
	}
	s := *u
	s.Scheme, s.Host = "https", host
	if e.onSecured != nil {
		e.onSecured()
	}
	return &s
}

// Query is a search.
type Query struct {
	Keywords   string // the title and the year, as searched
	Marker     string // the season or the episode the app put at the end of Keywords («S02», «S02E05»): andmatch does not want it in the title
	Categories []int  // Torznab categories; none means all
	TV         bool
	Season     int
	Episode    int
	// The IDs of the title (of the show, for an episode). One reaches the
	// templates only when the mode of the search declares it.
	IMDbID string
	TMDBID int
	TVDBID int
}

// searchType is the search mode of q (caps.modes).
func searchType(q Query) string {
	switch {
	case q.TV:
		return "tv-search"
	case len(q.Categories) > 0 && q.Categories[0]/1000 == 2:
		return "movie-search"
	}
	return "search"
}

// Declares reports whether the definition says that the mode of q takes the
// parameter param («tmdbid», «season»).
func (e *Engine) Declares(q Query, param string) bool {
	return slices.ContainsFunc(e.def.Caps.Modes[searchType(q)], func(p string) bool { return strings.EqualFold(p, param) })
}

// varsOf are the variables of the templates for q.
func (e *Engine) varsOf(q Query) (vars, error) {
	v := vars{Config: e.config, Result: map[string]string{}, Categories: e.def.trackerCategories(q.Categories)}
	kw := q.Keywords
	v.Match = kw
	if q.Marker != "" {
		v.Match = strings.TrimSuffix(kw, " "+q.Marker)
	}
	ep := "" // added here, so not in Match either
	if q.TV && q.Season > 0 {
		ep = fmt.Sprintf("S%02d", q.Season)
		if q.Episode > 0 {
			ep += fmt.Sprintf("E%02d", q.Episode)
		}
		kw = strings.TrimSpace(kw + " " + ep)
	}
	v.Query = map[string]string{"Q": q.Keywords, "Keywords": kw, "Type": searchType(q), "Episode": ep}
	if q.IMDbID != "" && e.Declares(q, "imdbid") {
		v.Query["IMDBID"], v.Query["IMDBIDShort"] = q.IMDbID, strings.TrimPrefix(q.IMDbID, "tt")
	}
	if q.TMDBID > 0 && e.Declares(q, "tmdbid") {
		v.Query["TMDBID"] = strconv.Itoa(q.TMDBID)
	}
	if q.TVDBID > 0 && e.Declares(q, "tvdbid") {
		v.Query["TVDBID"] = strconv.Itoa(q.TVDBID)
	}
	if q.Season > 0 {
		v.Query["Season"] = strconv.Itoa(q.Season)
	}
	if q.Episode > 0 {
		v.Query["Ep"] = strconv.Itoa(q.Episode)
	}
	var err error
	if v.Keywords, err = e.applyFilters(kw, e.def.Search.KeywordsFilters, v); err != nil {
		return v, fmt.Errorf("keywords: %w", err)
	}
	return v, nil
}

// pathsFor are the search paths that fit the categories of v.
func (e *Engine) pathsFor(v vars) []Path {
	return slices.DeleteFunc(slices.Clone(e.def.Search.Paths), func(p Path) bool {
		return len(p.Categories) > 0 && !slices.ContainsFunc(p.Categories, func(c Scalar) bool { return slices.Contains(v.Categories, string(c)) })
	})
}

// asks is what the search of q asks the site, to compare two searches: the
// addresses alone, and the addresses with every input. Never shown nor logged.
func (e *Engine) asks(q Query) (paths, whole string, err error) {
	v, err := e.varsOf(q)
	if err != nil {
		return "", "", err
	}
	for _, p := range e.pathsFor(v) {
		u, inputs, raw, err := e.request(p, v)
		if err != nil {
			return "", "", err
		}
		paths += u.String() + "\n"
		whole += u.String() + "\n" + inputs.Encode() + "\n" + raw + "\n"
	}
	return paths, whole, nil
}

// SameSearch reports whether a and b ask the site the same thing.
func (e *Engine) SameSearch(a, b Query) bool {
	_, x, err := e.asks(a)
	_, y, err2 := e.asks(b)
	return err == nil && err2 == nil && x == y
}

// CanSearchByID reports whether q, an ID and no keywords, is a search of that
// title: the ID, declared by the mode, is in what is asked (or the site would
// answer with its latest releases), and the address does not need a keyword.
func (e *Engine) CanSearchByID(q Query) bool {
	bare, word := q, q
	bare.IMDbID, bare.TMDBID, bare.TVDBID = "", 0, 0
	word.Keywords = "parola"
	a, _, err := e.asks(q)
	b, _, err2 := e.asks(word)
	return err == nil && err2 == nil && a == b && !e.SameSearch(q, bare)
}

// pageInputs are the names of the inputs that say how many rows are asked for.
var pageInputs = []string{"perpage", "per_page", "limit", "pagesize", "page_size"}

// PageRows is how many rows a search asks for, 0 when the definition does not
// say it.
func (e *Engine) PageRows() int {
	n := 0
	read := func(m map[string]Scalar) {
		for k, t := range m {
			if x, err := strconv.Atoi(strings.TrimSpace(string(t))); err == nil && slices.Contains(pageInputs, strings.ToLower(k)) {
				n = max(n, x)
			}
		}
	}
	read(e.def.Search.Inputs)
	for _, p := range e.def.Search.Paths {
		read(p.Inputs)
	}
	return n
}

// Search runs the paths of the definition that fit the categories and
// returns the releases of their pages.
func (e *Engine) Search(ctx context.Context, q Query) ([]indexer.Release, error) {
	v, err := e.varsOf(q)
	if err != nil {
		return nil, err
	}
	gen := e.generation()
	if err := e.ensureLogin(ctx, false, gen); err != nil {
		return nil, err
	}
	var out []indexer.Release
	ran, again := false, false
	for _, p := range e.pathsFor(v) {
		ran = true
		rs, err := e.searchPath(ctx, p, v)
		if errors.Is(err, errNeedLogin) && !again {
			// The session closed: one login more in this search, at most.
			again = true
			if err := e.ensureLogin(ctx, true, gen); err != nil {
				return out, err
			}
			gen = e.generation()
			rs, err = e.searchPath(ctx, p, v)
		}
		if errors.Is(err, errNeedLogin) {
			return out, e.closedAgain(err, gen)
		}
		out = append(out, rs...)
		if err != nil {
			return out, err
		}
	}
	if !ran {
		return nil, errors.New("no search path for these categories")
	}
	e.worked()
	return out, nil
}

// request is what a search path asks: its address, the inputs and the raw part.
func (e *Engine) request(p Path, v vars) (*url.URL, url.Values, string, error) {
	path, err := e.render(p.Path, v, url.QueryEscape)
	if err != nil {
		return nil, nil, "", err
	}
	ref, err := url.Parse(path)
	if err != nil {
		return nil, nil, "", fmt.Errorf("path of the search on %s: %w", e.base.Host, withoutURL(err))
	}
	u := e.base.ResolveReference(ref)
	inputs := url.Values{}
	raw := ""
	add := func(m map[string]Scalar) error {
		for k, t := range m {
			s, err := e.render(string(t), v, nil)
			if err != nil {
				return err
			}
			if k == "$raw" {
				raw = s
				continue
			}
			if strings.TrimSpace(s) == "" && !e.def.Search.AllowEmptyInputs {
				continue
			}
			inputs.Set(k, s)
		}
		return nil
	}
	if p.InheritInputs == nil || *p.InheritInputs {
		if err := add(e.def.Search.Inputs); err != nil {
			return nil, nil, "", err
		}
	}
	if err := add(p.Inputs); err != nil {
		return nil, nil, "", err
	}
	return u, inputs, raw, nil
}

func (e *Engine) searchPath(ctx context.Context, p Path, v vars) ([]indexer.Release, error) {
	u, inputs, raw, err := e.request(p, v)
	if err != nil {
		return nil, err
	}
	method := http.MethodGet
	var form url.Values
	if strings.EqualFold(p.Method, "post") {
		method, form = http.MethodPost, inputs
	} else {
		q := []string{}
		if u.RawQuery != "" {
			q = append(q, u.RawQuery)
		}
		if len(inputs) > 0 {
			q = append(q, inputs.Encode())
		}
		if raw != "" {
			q = append(q, raw)
		}
		u.RawQuery = strings.Join(q, "&")
	}
	headers := http.Header{}
	for k, vs := range e.def.Search.Headers {
		for _, t := range vs {
			s, err := e.render(t, v, nil)
			if err != nil {
				return nil, err
			}
			headers.Add(k, s)
		}
	}
	a, err := e.fetch(ctx, method, u, form, headers)
	if err != nil {
		return nil, e.closedByStatus(err)
	}
	body, page := a.body, a.page
	if !p.FollowRedirect && e.needLogin(u, a, v) {
		return nil, errNeedLogin
	}
	if m := p.Response.NoResultsMessage; m != nil && strings.TrimSpace(string(body)) == *m {
		return nil, nil
	}
	var rows []picker
	if strings.EqualFold(p.Response.Type, "json") {
		rows, err = e.parseJSON(body, v)
	} else {
		rows, err = e.parse(body, v)
	}
	if err != nil {
		return nil, err
	}
	var out []indexer.Release
	dropped, unread := map[string]int{}, map[string]int{}
	shapes := map[string][]string{}
	shaped := func(field, shape string) {
		if shape != "" && len(shapes[field]) < maxShapes && !slices.Contains(shapes[field], shape) {
			shapes[field] = append(shapes[field], shape)
		}
	}
	read := len(rows)
	if read > maxRows {
		rows = rows[:maxRows]
		dropped[fmt.Sprintf("over %d rows", maxRows)] = read - maxRows
	}
	for i, pick := range rows {
		if err := ctx.Err(); err != nil {
			// The time is over: what was read stays.
			dropped["not read in time"] = len(rows) - i
			traceOf(ctx).rows(read, len(out), dropped, unread, shapes)
			return out, err
		}
		r, missing, why, shape := e.row(pick, page, v)
		if why != "" {
			dropped[why]++
			shaped(why, shape)
			continue
		}
		out = append(out, r)
		for field, shape := range missing {
			unread[field]++
			shaped(field, shape)
		}
	}
	traceOf(ctx).rows(read, len(out), dropped, unread, shapes)
	return out, nil
}

// StatusError is an answer of the site with a status other than 2xx.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("site answered %d", e.Code) }

// answer is a page of the site, with the address it came from.
type answer struct {
	body []byte
	page *url.URL
	html bool // by its Content-Type, or by its text without one
}

// closedByStatus is err, or errNeedLogin with it when a site with a login
// answered 401 or 403: the session is closed.
func (e *Engine) closedByStatus(err error) error {
	var se *StatusError
	if e.def.Login != nil && errors.As(err, &se) && (se.Code == http.StatusUnauthorized || se.Code == http.StatusForbidden) {
		return fmt.Errorf("%w: %w", errNeedLogin, err)
	}
	return err
}

// fetch sends one request, waiting the requestDelay of the definition since
// the one before, and returns the body and the address it came from.
//
// No error of the package says an address: a key of the user can be in its
// path as in its query (outcome 508, finding 1), and the errors go in the
// database, in the pages and in the log. Method and host only.
func (e *Engine) fetch(ctx context.Context, method string, u *url.URL, form url.Values, h http.Header) (*answer, error) {
	if e.def.Login != nil {
		// With a session the solver only gets the clearance: it does not
		// have the cookies, and would read the page as a guest.
		ctx = solver.Sensitive(ctx)
	}
	if err := e.allowed(u); err != nil {
		return nil, err
	}
	if err := e.wait(ctx); err != nil {
		return nil, err
	}
	var rd io.Reader
	if form != nil {
		rd = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, fmt.Errorf("request to %s: %w", u.Host, withoutURL(err))
	}
	for k, vs := range h {
		req.Header[k] = vs
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", e.ua)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		traceOf(ctx).request(method, u.Host, 0, 0)
		return nil, fmt.Errorf("%s %s: %w", method, u.Host, withoutURL(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	traceOf(ctx).request(method, u.Host, resp.StatusCode, len(body))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", u.Host, withoutURL(err))
	}
	if len(body) > MaxBody {
		return nil, fmt.Errorf("answer of %s over %d bytes", u.Host, MaxBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &StatusError{Code: resp.StatusCode}
	}
	page := u
	if resp.Request != nil && resp.Request.URL != nil {
		page = resp.Request.URL
	}
	if err := e.allowed(page); err != nil {
		return nil, fmt.Errorf("answer of %s: %w", u.Host, err)
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = http.DetectContentType(body)
	}
	return &answer{body: body, page: page, html: strings.Contains(strings.ToLower(ct), "html")}, nil
}

func (e *Engine) wait(ctx context.Context) error {
	e.mu.Lock()
	next := e.last.Add(e.delay)
	now := time.Now()
	if next.Before(now) {
		next = now
	}
	e.last = next
	e.mu.Unlock()
	if d := time.Until(next); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

// SearchError is a page the error block of the definition recognized.
type SearchError struct{ Message string }

func (e *SearchError) Error() string { return "site error: " + e.Message }

// parse reads the rows of an HTML page, after its error blocks.
func (e *Engine) parse(body []byte, v vars) ([]picker, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("read page: %w", err)
	}
	if msg, found, err := e.errorBlocks(doc, e.def.Search.Error, v); err != nil {
		return nil, err
	} else if found {
		return nil, &SearchError{Message: msg}
	}
	rows, err := e.queryAll(doc, e.def.Search.Rows.Selector, v)
	if err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}
	out := make([]picker, len(rows))
	for i, row := range rows {
		out[i] = e.htmlPicker(row)
	}
	return out, nil
}

// errorBlocks gives the message of the first error block that matches doc.
func (e *Engine) errorBlocks(doc *html.Node, blocks []ErrorBlock, v vars) (string, bool, error) {
	for _, eb := range blocks {
		n, err := e.query(doc, eb.Selector, v)
		if err != nil {
			return "", false, fmt.Errorf("error block: %w", err)
		}
		if n == nil {
			continue
		}
		msg := normalizeSpace(textContent(n))
		if eb.Message != nil {
			if m, err := e.value(*eb.Message, v, e.htmlPicker(doc)); err == nil {
				msg = m
			}
		}
		return msg, true, nil
	}
	return "", false, nil
}

// alwaysOptional are the fields Prowlarr never requires: one that fails
// does not drop the row.
var alwaysOptional = []string{"imdb", "imdbid", "tmdbid", "rageid", "tvdbid", "tvmazeid",
	"traktid", "doubanid", "poster", "banner", "description", "genre"}

// unusedFields start the names of the fields nothing here reads: one that
// fails is no loss (message 518, 2).
var unusedFields = []string{"downloadvolumefactor", "uploadvolumefactor", "files", "minimumratio", "minimumseedtime"}

// mayMiss are the fields a release does without: one that cannot be read
// is not known, and the row stays (message 518, 2; Prowlarr drops it). By the
// name they are counted with.
var mayMiss = map[string]string{"details": "details", "comments": "details", "size": "size", "date": "date", "publishdate": "date",
	"seeders": "seeders", "leechers": "leechers", "grabs": "grabs", "category": "category", "categorydesc": "category"}

// missName is the field of mayMiss a name is, or is a piece of: a
// definition puts together the date of date_day and date_year, the size of
// _size_number.
func missName(name string) string {
	base, _, _ := strings.Cut(strings.TrimPrefix(name, "_"), "_")
	return mayMiss[base]
}

// row reads the fields of one row. A field of mayMiss that fails is left
// unknown and goes in unread. Of the links (download, magnet, infohash) one
// is enough. Any other field that fails and is not optional drops the row:
// why is its name ("title" for an empty title, "andmatch"), "" for a row
// that is kept.
func (e *Engine) row(pick picker, page *url.URL, v vars) (r indexer.Release, unread map[string]string, why, shape string) {
	v.Result = map[string]string{}
	r = indexer.Release{Indexer: e.def.Name}
	unread = map[string]string{}
	broken := map[string]bool{} // the fields of mayMiss a piece of which failed
	var leechers *int
	var noLink, noLinkShape string // the first link that failed
	for _, f := range e.def.Search.Fields {
		miss := missName(f.Name)
		if broken[miss] {
			continue // without that piece it would be a wrong value
		}
		val, raw, read, err := e.readValue(f.Selector, v, pick)
		if err == nil && f.Name == "title" {
			val = keepSeasonDash(raw, val)
		}
		bad := raw // the shape of a filter that failed is the one of what it read
		if err == nil {
			err, bad = e.set(&r, &leechers, f, val, page), val
		}
		if err != nil {
			if f.Optional || slices.Contains(alwaysOptional, f.Name) {
				continue
			}
			if slices.ContainsFunc(unusedFields, func(p string) bool { return strings.HasPrefix(f.Name, p) }) {
				continue
			}
			sh := "(no value)"
			if read {
				sh = Shape(bad)
			}
			switch {
			case miss != "":
				unread[miss], broken[miss] = sh, mayMiss[f.Name] == ""
			case f.Name == "download" || f.Name == "magnet" || f.Name == "infohash":
				if noLink == "" {
					noLink, noLinkShape = f.Name, sh
				}
			default:
				return r, nil, f.Name, sh
			}
			continue
		}
		v.Result[f.Name] = val
		if mayMiss[f.Name] != "" {
			delete(unread, miss) // given twice, and once is enough
		}
	}
	if r.Title == "" {
		return r, nil, "title", ""
	}
	if noLink != "" && r.DownloadURL == "" && r.MagnetURL == "" {
		return r, nil, noLink, noLinkShape
	}
	_, r.NoSeeders = unread["seeders"]
	if _, bad := unread["category"]; bad {
		r.NoCategory = len(r.Categories) == 0
	}
	for _, f := range e.def.Search.Rows.Filters {
		if f.Name == "andmatch" && !andMatch(r.Title, v.Match, f.Args) {
			return r, nil, "andmatch", ""
		}
	}
	if r.MagnetURL != "" && r.InfoHash == "" {
		if h, err := indexer.MagnetInfoHash(r.MagnetURL); err == nil {
			r.InfoHash = h
		}
	}
	if r.GUID == "" {
		r.GUID = r.Details
	}
	if r.GUID == "" {
		r.GUID = r.DownloadURL
	}
	if r.GUID == "" {
		r.GUID = r.MagnetURL
	}
	if leechers != nil {
		r.Leechers = leechers
		r.Peers = r.Seeders + *leechers
	}
	return r, unread, "", ""
}

var errNoMatch = errors.New("selector matched nothing")

// picker reads the selector of a field from a row (HTML or JSON).
type picker func(s Selector, v vars) (string, error)

func (e *Engine) htmlPicker(n *html.Node) picker {
	return func(s Selector, v vars) (string, error) { return e.selectValue(n, s, v) }
}

// value reads a selector: the text template, else what pick selects; then
// the filters. A missing element with a default gives the default, without
// filters.
func (e *Engine) value(s Selector, v vars, pick picker) (string, error) {
	val, _, _, err := e.readValue(s, v, pick)
	return val, err
}

// readValue is value, with the value before the filters: read is false when
// none was read (the template, the selector or the default failed).
func (e *Engine) readValue(s Selector, v vars, pick picker) (val, raw string, read bool, err error) {
	if s.Text != nil {
		if raw, err = e.render(string(*s.Text), v, nil); err != nil {
			return "", "", false, err
		}
	} else {
		raw, err = pick(s, v)
		if err != nil {
			if s.Default != nil {
				val, err = e.render(string(*s.Default), v, nil)
				return val, "", err == nil, err
			}
			return "", "", false, err
		}
	}
	val, err = e.applyFilters(raw, s.Filters, v)
	return val, raw, true, err
}

func (e *Engine) selectValue(n *html.Node, s Selector, v vars) (string, error) {
	el := n
	if s.Selector != "" {
		var err error
		if el, err = e.query(n, s.Selector, v); err != nil {
			return "", err
		}
		if el == nil {
			return "", errNoMatch
		}
	}
	if s.Remove != "" {
		// As in Prowlarr, the removed elements leave the page: the fields
		// after this one do not see them either.
		removed, err := e.queryAll(el, s.Remove, v)
		if err != nil {
			return "", err
		}
		for _, r := range removed {
			if r.Parent != nil {
				r.Parent.RemoveChild(r)
			}
		}
	}
	if len(s.Case) > 0 {
		return e.caseValue(el, s.Case, v)
	}
	if s.Attribute != "" {
		for _, a := range el.Attr {
			if a.Namespace == "" && a.Key == s.Attribute {
				return strings.TrimSpace(a.Val), nil
			}
		}
		return "", fmt.Errorf("no attribute %s", s.Attribute)
	}
	// As in Prowlarr the text is only trimmed: a filter may count on the
	// spaces inside it (a regexp with two spaces).
	return strings.TrimSpace(textContent(el)), nil
}

// caseValue gives the value of the first case whose selector matches the
// element or an element inside it, as Prowlarr does.
func (e *Engine) caseValue(el *html.Node, cases Cases, v vars) (string, error) {
	for _, c := range cases {
		sel, err := e.compiled(c.Key, v)
		if err != nil {
			return "", err
		}
		if sel.Match(el) || cascadia.Query(el, sel) != nil {
			return c.Value, nil
		}
	}
	return "", errors.New("no case matched")
}

// query and queryAll match a selector of the definition, after its
// template.
func (e *Engine) query(n *html.Node, s string, v vars) (*html.Node, error) {
	sel, err := e.compiled(s, v)
	if err != nil {
		return nil, err
	}
	return cascadia.Query(n, sel), nil
}

func (e *Engine) queryAll(n *html.Node, s string, v vars) ([]*html.Node, error) {
	sel, err := e.compiled(s, v)
	if err != nil {
		return nil, err
	}
	return cascadia.QueryAll(n, sel), nil
}

// compiled renders the template of a selector with the variables and
// compiles it; the compiled selectors are kept by their text.
func (e *Engine) compiled(s string, v vars) (cascadia.Matcher, error) {
	s, err := e.render(s, v, nil)
	if err != nil {
		return nil, err
	}
	e.selMu.Lock()
	kept, ok := e.sels[s]
	e.selMu.Unlock()
	if ok {
		return kept, nil
	}
	sel, err := compileSelector(s)
	if err != nil {
		return nil, fmt.Errorf("selector %q: %w", s, err)
	}
	e.selMu.Lock()
	defer e.selMu.Unlock()
	if e.sels == nil || len(e.sels) >= maxSelectors {
		// A selector with the words searched in it is a new one at each search.
		e.sels = map[string]cascadia.Matcher{}
	}
	e.sels[s] = sel
	return sel, nil
}

func textContent(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func normalizeSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// plainSpaces turns every Unicode space (a no-break space of a page) into
// a plain one, for the parsers of sizes and dates: the \s of .NET matches
// them, the one of Go does not.
func plainSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, s)
}

// set puts a field into the release. Unknown fields and the ones starting
// with "_" only go to .Result.
func (e *Engine) set(r *indexer.Release, leechers **int, f Field, val string, page *url.URL) error {
	if strings.HasPrefix(f.Name, "_") {
		return nil
	}
	switch f.Name {
	case "title":
		// The name of the release on one line, with single spaces.
		r.Title = normalizeSpace(val)
	case "details", "comments":
		u, err := resolve(page, val)
		if err != nil {
			return err
		}
		r.Details = indexer.DetailsURL(u, "")
		if r.GUID == "" {
			r.GUID = u
		}
	case "download":
		if val == "" {
			return nil
		}
		if strings.HasPrefix(val, "magnet:") {
			r.MagnetURL = val
			return nil
		}
		u, err := resolve(page, val)
		if err != nil {
			return err
		}
		r.DownloadURL = u
	case "magnet":
		if !strings.HasPrefix(val, "magnet:") {
			return fmt.Errorf("not a magnet")
		}
		r.MagnetURL = val
	case "infohash":
		if val == "" {
			return nil
		}
		h := strings.ToLower(strings.TrimSpace(val))
		if !infohashRE.MatchString(h) {
			return errors.New("not an info hash")
		}
		r.InfoHash = h
		if r.MagnetURL == "" {
			r.MagnetURL = e.magnet(h, r.Title)
		}
	case "size":
		n, err := parseSize(val)
		if err != nil {
			return err
		}
		r.Size = n
	case "seeders":
		n, err := peerCount(val)
		if err != nil {
			return err
		}
		r.Seeders = n
	case "leechers":
		n, err := peerCount(val)
		if err != nil {
			return err
		}
		*leechers = &n
	case "grabs":
		n, err := prowlarrInt(val)
		if err != nil {
			return err
		}
		r.Grabs = &n
	case "date", "publishdate":
		t, err := e.parseDate(val)
		if err != nil {
			return err
		}
		r.Published = t
	case "category", "categorydesc":
		if slices.Contains(f.Modifiers, "noappend") && len(r.Categories) > 0 {
			return nil
		}
		for _, c := range e.def.torznab(val, f.Name == "categorydesc") {
			if !slices.Contains(r.Categories, c) {
				r.Categories = append(r.Categories, c)
			}
		}
	}
	return nil
}

var infohashRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// resolve makes a link of a page absolute; only http, https and magnet.
func resolve(page *url.URL, link string) (string, error) {
	if strings.HasPrefix(link, "magnet:") {
		return link, nil
	}
	ref, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return "", fmt.Errorf("link on a page of %s: %w", page.Host, withoutURL(err))
	}
	u := page.ResolveReference(ref)
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("link on a page of %s: not http, https or magnet", page.Host)
	}
	return u.String(), nil
}

func (e *Engine) parseDate(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return fuzzyTime(s, e.now())
}

var sizeRE = regexp.MustCompile(`(?i)([\d.,]+)\s*([kmgtp]?i?b|bytes?)?`)

// parseSize reads a size like "1.4 GB", "700 MiB", "1,5 GB" or "12345"
// (bytes). KB, MB… are taken as powers of 1024, as Prowlarr does. A size
// below zero or over indexer.MaxSize is 0, not known. With points and commas
// both, the last one is the decimal mark ("1,234.5", "1.234,5"); one of
// them twice or more separates thousands ("1.234.567"), a single one is the
// decimal mark ("1.234 GB" is not 1234 GB).
func parseSize(s string) (int64, error) {
	s = plainSpaces(s)
	m := sizeRE.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("size %q", s)
	}
	if strings.HasPrefix(strings.TrimSpace(s), "-") {
		return 0, nil
	}
	num, frac := m[1], ""
	if i := strings.LastIndexAny(num, ".,"); i >= 0 && strings.Count(num, num[i:i+1]) == 1 {
		num, frac = num[:i], "."+num[i+1:]
	}
	if parts := strings.FieldsFunc(num, func(r rune) bool { return r == '.' || r == ',' }); len(parts) > 1 {
		if strings.Contains(num, ".") && strings.Contains(num, ",") ||
			slices.ContainsFunc(parts[1:], func(p string) bool { return len(p) != 3 }) {
			return 0, fmt.Errorf("size %q", s)
		}
		num = strings.Join(parts, "")
	}
	f, err := strconv.ParseFloat(num+frac, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) { // over the range is infinite
		return 0, fmt.Errorf("size %q: %w", s, err)
	}
	unit := strings.ToLower(m[2])
	mult := 1.0
	if unit != "" && unit[0] != 'b' {
		mult = map[byte]float64{'k': 1 << 10, 'm': 1 << 20, 'g': 1 << 30, 't': 1 << 40, 'p': 1 << 50}[unit[0]]
	}
	if f*mult > indexer.MaxSize {
		return 0, nil
	}
	return int64(f * mult), nil
}

// peerCount reads the seeders or the leechers as CardigannParser of
// Prowlarr does (message 483, proposal (a) of outcome 481): CoerceInt
// (prowlarrInt), and a count of 5 000 000 or more is 0 (Prowlarr #6558).
func peerCount(s string) (int, error) {
	n, err := prowlarrInt(s)
	if err != nil {
		return 0, err
	}
	if n >= 5_000_000 {
		return 0, nil
	}
	return n, nil
}

// prowlarrInt reads a count as ParseUtil.CoerceInt of Prowlarr does
// (int.Parse of NormalizeNumber(s, true), invariant culture, NumberStyles.Any):
// only the digits, the points and the commas are kept, so "1,234",
// "12 seeders" and "1 234" are numbers and a value with no digit ("---",
// "-", "", "n/a") is 0 (message 480: the grabs of Il Corallo Blu; the
// seeders and the leechers too since message 483, through peerCount). With
// both a comma and a point, the commas are thousands and the point the
// decimals, which must be zeros; otherwise every point and comma is a
// separator of thousands. Over the range of an int32 it fails, as there.
func prowlarrInt(s string) (int, error) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r == '.', r == ',':
			b.WriteRune(r)
		case unicode.IsDigit(r):
			// char.IsDigit keeps it, int.Parse refuses it.
			return 0, fmt.Errorf("number %q", s)
		}
	}
	d := b.String()
	if d == "" {
		return 0, nil
	}
	whole := d
	if strings.Contains(d, ",") && strings.Contains(d, ".") {
		var frac string
		var ok bool
		whole, frac, ok = strings.Cut(d, ".")
		if !ok || strings.ContainsAny(frac, ".,") || strings.Trim(frac, "0") != "" {
			return 0, fmt.Errorf("number %q", s)
		}
	}
	if whole == "" || whole[0] < '0' || whole[0] > '9' {
		return 0, fmt.Errorf("number %q", s)
	}
	n, err := strconv.ParseInt(strings.NewReplacer(",", "", ".", "").Replace(whole), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("number %q", s)
	}
	return int(n), nil
}

// Download turns the download link of a release into the link to give the
// client. A magnet, or a definition without a download block, gives the
// link itself. Otherwise the request before, when there is one, is sent;
// then the infohash block builds a magnet from a page (the link, or the
// answer of the request before), or the selectors find the magnet or the
// .torrent on the page of the link, first match wins.
func (e *Engine) Download(ctx context.Context, link string) (string, error) {
	return e.downloadLink(ctx, link, new(*answer))
}

// downloadLink is Download; seen gets the last page read.
func (e *Engine) downloadLink(ctx context.Context, link string, seen **answer) (string, error) {
	d := e.def.Download
	if strings.HasPrefix(link, "magnet:") || d == nil {
		return link, nil
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", fmt.Errorf("download link: %w", withoutURL(err))
	}
	u = e.secured(u)
	v := vars{Config: e.config, Query: map[string]string{}, Result: map[string]string{}, DownloadURI: downloadURI(u)}
	var before *answer
	if d.Before != nil {
		if before, err = e.before(ctx, d.Before, v); err != nil {
			return "", fmt.Errorf("request before the download: %w", err)
		}
	}
	page := func(useBefore bool) (*html.Node, *url.URL, error) {
		a := before
		if !useBefore {
			if a, err = e.fetch(ctx, http.MethodGet, u, nil, nil); err != nil {
				return nil, nil, err
			}
		}
		*seen = a
		doc, err := html.Parse(bytes.NewReader(a.body))
		if err != nil {
			return nil, nil, fmt.Errorf("read page: %w", err)
		}
		return doc, a.page, nil
	}
	if ih := d.Infohash; ih != nil {
		doc, _, err := page(ih.UseBeforeResponse && d.Before != nil)
		if err != nil {
			return "", err
		}
		hash, err := e.value(ih.Hash, v, e.htmlPicker(doc))
		if err != nil {
			return "", fmt.Errorf("info hash: %w", err)
		}
		hash = strings.ToLower(strings.TrimSpace(hash))
		if !infohashRE.MatchString(hash) {
			return "", errors.New("not an info hash")
		}
		title, err := e.value(ih.Title, v, e.htmlPicker(doc))
		if err != nil {
			return "", fmt.Errorf("title of the magnet: %w", err)
		}
		return e.magnet(hash, title), nil
	}
	if len(d.Selectors) == 0 {
		return link, nil
	}
	doc, p, err := page(false)
	if err != nil {
		return "", err
	}
	for _, s := range d.Selectors {
		val, err := e.value(s, v, e.htmlPicker(doc))
		if err != nil || val == "" {
			continue
		}
		return resolve(p, val)
	}
	return "", errors.New("no download link on the page")
}

// Fetch gets a file of the site, the .torrent of a download link, with the
// rules of the searches: only the hosts of the definition, at most MaxBody.
func (e *Engine) Fetch(ctx context.Context, link string) ([]byte, error) {
	u, err := url.Parse(link)
	if err != nil {
		return nil, fmt.Errorf("download link: %w", withoutURL(err))
	}
	a, err := e.fetch(ctx, http.MethodGet, e.secured(u), nil, nil)
	if err != nil {
		return nil, err
	}
	return a.body, nil
}

// Get gives what a download link leads to, with the session of the site: a
// magnet, or a .torrent. A session that closed since the search is opened
// again, once; the error then speaks of the login.
func (e *Engine) Get(ctx context.Context, link string) (magnet string, torrent []byte, err error) {
	if strings.HasPrefix(link, "magnet:") {
		return link, nil, nil
	}
	gen := e.generation()
	if err := e.ensureLogin(ctx, false, gen); err != nil {
		return "", nil, err
	}
	magnet, torrent, err = e.get(ctx, link)
	if !errors.Is(err, errNeedLogin) {
		return magnet, torrent, err
	}
	first := err
	if err := e.ensureLogin(ctx, true, gen); err != nil {
		return "", nil, fmt.Errorf("sessione del sito chiusa: %w", err)
	}
	gen = e.generation()
	if magnet, torrent, err = e.get(ctx, link); errors.Is(err, errNeedLogin) {
		return "", nil, fmt.Errorf("il download non riesce neanche dopo un nuovo login: %w", errors.Join(err, e.closedAgain(first, gen)))
	}
	return magnet, torrent, err
}

// get is one try of Get: errNeedLogin when the answer can be the one of a
// closed session.
func (e *Engine) get(ctx context.Context, link string) (string, []byte, error) {
	var seen *answer
	link, err := e.downloadLink(ctx, link, &seen)
	if err != nil {
		return "", nil, e.closedDownload(err, seen)
	}
	if strings.HasPrefix(link, "magnet:") {
		return link, nil, nil
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", nil, fmt.Errorf("download link: %w", withoutURL(err))
	}
	a, err := e.fetch(ctx, http.MethodGet, e.secured(u), nil, nil)
	if err != nil {
		return "", nil, fmt.Errorf("download torrent: %w", e.closedByStatus(err))
	}
	if _, err := indexer.TorrentInfoHash(a.body); err != nil {
		return "", nil, e.closedDownload(fmt.Errorf("download torrent: not a .torrent file: %w", err), a)
	}
	return "", a.body, nil
}

// closedDownload is err, or errNeedLogin with it when the page seen does
// not show an open session. A page that shows it (the selector of the test
// of the login) is not worth a login: the release is gone, or the page
// changed.
func (e *Engine) closedDownload(err error, seen *answer) error {
	if e.def.Login == nil {
		return err
	}
	if seen == nil {
		return e.closedByStatus(err)
	}
	if t := e.def.Login.Test; t != nil && t.Selector != "" && seen.html {
		v := vars{Config: e.config, Query: map[string]string{}, Result: map[string]string{}}
		if doc, perr := html.Parse(bytes.NewReader(seen.body)); perr == nil {
			if n, qerr := e.query(doc, t.Selector, v); qerr == nil && n != nil {
				return err
			}
		}
	}
	return fmt.Errorf("%w: %w", errNeedLogin, err)
}

// before sends the request before the download, on the base address.
func (e *Engine) before(ctx context.Context, b *Before, v vars) (*answer, error) {
	path, err := e.render(b.Path, v, url.QueryEscape)
	if err != nil {
		return nil, err
	}
	ref, err := url.Parse(path)
	if err != nil {
		return nil, fmt.Errorf("path on %s: %w", e.base.Host, withoutURL(err))
	}
	u := e.base.ResolveReference(ref)
	inputs := url.Values{}
	for k, t := range b.Inputs {
		s, err := e.render(string(t), v, nil)
		if err != nil {
			return nil, err
		}
		inputs.Set(k, s)
	}
	if strings.EqualFold(b.Method, "post") {
		return e.fetch(ctx, http.MethodPost, u, inputs, nil)
	}
	if len(inputs) > 0 {
		if u.RawQuery != "" {
			u.RawQuery += "&"
		}
		u.RawQuery += inputs.Encode()
	}
	return e.fetch(ctx, http.MethodGet, u, nil, nil)
}

// magnet is the link of an info hash with its name and the trackers of
// the options.
func (e *Engine) magnet(hash, title string) string {
	m := "magnet:?xt=urn:btih:" + hash
	if title != "" {
		m += "&dn=" + url.QueryEscape(title)
	}
	for _, t := range e.trs {
		m += "&tr=" + url.QueryEscape(t)
	}
	return m
}

// downloadURI gives .DownloadUri of the templates: the parts of the link
// the definitions use, with the names of .NET.
func downloadURI(u *url.URL) map[string]any {
	q := map[string]string{}
	for k, vs := range u.Query() {
		if len(vs) > 0 {
			q[k] = vs[0]
		}
	}
	pq := u.EscapedPath()
	if u.RawQuery != "" {
		pq += "?" + u.RawQuery
	}
	return map[string]any{"AbsoluteUri": u.String(), "AbsolutePath": u.EscapedPath(), "PathAndQuery": pq,
		"Host": u.Host, "Scheme": u.Scheme, "Query": q}
}
