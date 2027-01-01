package cardigann

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/net/html"
)

// LoginError is a login the site refused: an error block of the definition,
// or a 401. It is kept (LoginState) and given to every search without trying
// again (an account can be blocked by a loop of failed logins), until the
// state is reset: the settings saved, or «Prova». Every other failure is a
// LoginWaitError.
type LoginError struct{ Message string }

func (e *LoginError) Error() string { return "login rifiutato dal sito: " + e.Message }

// errNeedLogin is a search page that shows the session is not open.
var errNeedLogin = errors.New("session not open")

// SessionHost is the key of the cookies of the session of host among the
// cookies of an indexer (indexer_cookies), apart from those of the solver.
func SessionHost(host string) string { return "session:" + host }

// jar keeps the cookies of the session, by host: only the hosts of the
// definition, and each cookie only to the host that set it (never to a
// subdomain nor to another host of the links).
type jar struct {
	allowed func(*url.URL) error
	secure  bool // the domain chosen is https: no cookie ever goes in clear
	now     func() time.Time

	mu sync.Mutex
	m  map[string]map[string]*http.Cookie
}

// SetCookies implements http.CookieJar.
func (j *jar) SetCookies(u *url.URL, cs []*http.Cookie) {
	if j.allowed(u) != nil {
		return
	}
	j.set(u.Host, cs)
}

func (j *jar) set(host string, cs []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.m == nil {
		j.m = map[string]map[string]*http.Cookie{}
	}
	if j.m[host] == nil {
		j.m[host] = map[string]*http.Cookie{}
	}
	for _, c := range cs {
		if c.MaxAge < 0 || (!c.Expires.IsZero() && c.Expires.Before(j.now())) {
			delete(j.m[host], c.Name)
			continue
		}
		j.m[host][c.Name] = &http.Cookie{Name: c.Name, Value: c.Value, Expires: c.Expires}
	}
}

// Cookies implements http.CookieJar.
func (j *jar) Cookies(u *url.URL) []*http.Cookie {
	if j.allowed(u) != nil || j.secure && u.Scheme != "https" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []*http.Cookie
	for _, c := range j.m[u.Host] {
		if !c.Expires.IsZero() && c.Expires.Before(j.now()) {
			continue
		}
		out = append(out, &http.Cookie{Name: c.Name, Value: c.Value})
	}
	slices.SortFunc(out, func(a, b *http.Cookie) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// all gives the cookies of every host.
func (j *jar) all() map[string][]*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string][]*http.Cookie{}
	for host, m := range j.m {
		for _, c := range m {
			out[host] = append(out[host], &http.Cookie{Name: c.Name, Value: c.Value, Expires: c.Expires})
		}
	}
	return out
}

func (j *jar) clear() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.m = nil
}

func (j *jar) empty() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, m := range j.m {
		if len(m) > 0 {
			return false
		}
	}
	return true
}

// session is the state of the login of an engine. One login runs at a time;
// who needs one while it runs waits for it (or for its context), with no
// lock held during the requests.
type session struct {
	mu      sync.Mutex
	open    bool          // a session is believed open (a login, or cookies kept)
	gen     int           // logins done
	running chan struct{} // closed when the login running ends; nil when none runs
}

// ensureLogin opens the session when it is not open. With again, the session
// that was open at generation seen proved closed: a new login, unless another
// search already made one since. A login put off (LoginState: too early, or
// too many) closes nothing: the session stays as it was, and a search works
// again as soon as the site does.
func (e *Engine) ensureLogin(ctx context.Context, again bool, seen int) error {
	if e.def.Login == nil {
		return nil
	}
	for {
		s := &e.sess
		s.mu.Lock()
		if s.running != nil {
			ch := s.running
			s.mu.Unlock()
			select {
			case <-ch:
				continue // a login that worked is a new generation
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if s.open && (!again || s.gen != seen) {
			s.mu.Unlock()
			return nil
		}
		ch := make(chan struct{})
		s.running = ch
		s.mu.Unlock()

		putOff, err := e.guardedLogin(ctx)

		s.mu.Lock()
		s.running = nil
		close(ch)
		switch {
		case err == nil:
			s.open, s.gen = true, s.gen+1
		case !putOff:
			s.open = false
		}
		s.mu.Unlock()
		if err == nil && e.onSession != nil {
			e.onSession(e.jar.all())
		}
		return err
	}
}

// generation is the number of logins done, for ensureLogin.
func (e *Engine) generation() int {
	e.sess.mu.Lock()
	defer e.sess.mu.Unlock()
	return e.sess.gen
}

// Login opens a session now, also when one is believed open (the test of
// the page before an indexer is added).
func (e *Engine) Login(ctx context.Context) error {
	if e.def.Login == nil {
		return nil
	}
	return e.ensureLogin(ctx, true, e.generation())
}

// login runs the login block of the definition, then its test.
func (e *Engine) login(ctx context.Context) error {
	l := e.def.Login
	e.jar.clear()
	v := vars{Config: e.config, Query: map[string]string{}, Result: map[string]string{}}
	for _, c := range l.Cookies {
		s, err := e.render(c, v, nil)
		if err != nil {
			return fmt.Errorf("login cookies: %w", err)
		}
		e.jar.set(e.base.Host, parseCookies(s))
	}
	headers := http.Header{}
	hs := l.Headers
	if hs == nil {
		hs = e.def.Search.Headers // as Prowlarr: the API key of a login by GET
	}
	for k, vs := range hs {
		for _, t := range vs {
			s, err := e.render(t, v, nil)
			if err != nil {
				return fmt.Errorf("login headers: %w", err)
			}
			headers.Add(k, s)
		}
	}
	inputs := func(dst url.Values) error {
		for k, t := range l.Inputs {
			s, err := e.render(string(t), v, nil)
			if err != nil {
				return fmt.Errorf("login inputs: %w", err)
			}
			dst.Set(k, s)
		}
		return nil
	}
	var body []byte
	var err error
	switch strings.ToLower(l.Method) {
	case "cookie":
		s, err := e.render(string(l.Inputs["cookie"]), v, nil)
		if err != nil {
			return fmt.Errorf("login cookie: %w", err)
		}
		cs := parseCookies(s)
		if len(cs) == 0 {
			return &LoginError{Message: "cookie non impostato"}
		}
		e.jar.set(e.base.Host, cs)
	case "post":
		form := url.Values{}
		if err := inputs(form); err != nil {
			return err
		}
		u, err := e.resolvePath(l.Path, v)
		if err != nil {
			return err
		}
		body, err = loginBody(e.loginFetch(ctx, http.MethodPost, u, form, headers))
		if err != nil {
			return err
		}
	case "get":
		q := url.Values{}
		if err := inputs(q); err != nil {
			return err
		}
		u, err := e.resolvePath(l.Path, v)
		if err != nil {
			return err
		}
		if len(q) > 0 {
			if u.RawQuery != "" {
				u.RawQuery += "&"
			}
			u.RawQuery += q.Encode()
		}
		body, err = loginBody(e.loginFetch(ctx, http.MethodGet, u, nil, headers))
		if err != nil {
			return err
		}
	case "form":
		body, err = e.loginForm(ctx, v, headers, inputs)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("login method %q not implemented", l.Method)
	}
	if body != nil {
		if err := e.loginErrors(body, v); err != nil {
			return err
		}
	}
	return e.loginTest(ctx, v)
}

// resolvePath is a path of the definition, rendered, on the base address.
func (e *Engine) resolvePath(p string, v vars) (*url.URL, error) {
	s, err := e.render(p, v, url.QueryEscape)
	if err != nil {
		return nil, err
	}
	ref, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("path of the login on %s: %w", e.base.Host, withoutURL(err))
	}
	return e.base.ResolveReference(ref), nil
}

// loginFetch is fetch for the requests of the login: a 401 is a refusal, any
// other status a trouble of the site, and no error says the address with its
// query (a login by GET has the credentials there).
func (e *Engine) loginFetch(ctx context.Context, method string, u *url.URL, form url.Values, h http.Header) (*answer, error) {
	a, err := e.fetch(ctx, method, u, form, h)
	if err == nil {
		e.loginReached = true
		return a, nil
	}
	var se *StatusError
	if errors.As(err, &se) {
		e.loginReached = true
		if msg := fmt.Sprintf("il sito ha risposto %d", se.Code); se.Code == http.StatusUnauthorized {
			return nil, &LoginError{Message: msg}
		} else {
			return nil, &siteTrouble{msg: msg}
		}
	}
	return nil, fmt.Errorf("login on %s: %w", u.Host, withoutURL(err))
}

func loginBody(a *answer, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	return a.body, nil
}

// withoutURL is err without the address of a *url.Error (of one inside
// another too), which can carry
// the credentials of a login by GET.
func withoutURL(err error) error {
	var ue *url.Error
	for errors.As(err, &ue) {
		err = ue.Err
	}
	return err
}

// loginForm reads the login page, fills its form and sends it.
func (e *Engine) loginForm(ctx context.Context, v vars, headers http.Header, inputs func(url.Values) error) ([]byte, error) {
	l := e.def.Login
	u, err := e.resolvePath(l.Path, v)
	if err != nil {
		return nil, err
	}
	a, err := e.loginFetch(ctx, http.MethodGet, u, nil, headers)
	if err != nil {
		return nil, err
	}
	at := a.page
	doc, err := html.Parse(bytes.NewReader(a.body))
	if err != nil {
		return nil, fmt.Errorf("read login page: %w", err)
	}
	sel := l.Form
	if sel == "" {
		sel = "form"
	}
	form, err := e.query(doc, sel, v)
	if err != nil {
		return nil, fmt.Errorf("login form: %w", err)
	}
	if form == nil {
		return nil, &siteTrouble{msg: fmt.Sprintf("la pagina di login di %s non ha il modulo", u.Host)}
	}
	values := url.Values{}
	fields, err := e.queryAll(form, "input[name], select[name], textarea[name]", v)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		name := attr(f, "name")
		switch strings.ToLower(f.Data) {
		case "input":
			t := strings.ToLower(attr(f, "type"))
			if (t == "checkbox" || t == "radio") && !hasAttr(f, "checked") {
				continue
			}
			if t == "submit" || t == "image" || t == "button" {
				continue
			}
			values.Set(name, attr(f, "value"))
		case "select":
			opts, _ := e.queryAll(f, "option[selected]", v)
			if len(opts) > 0 {
				values.Set(name, attr(opts[0], "value"))
			}
		default:
			values.Set(name, textContent(f))
		}
	}
	for name, s := range l.SelectorInputs {
		val, err := e.value(s, v, e.htmlPicker(doc))
		if err != nil {
			return nil, fmt.Errorf("login selectorinputs %s: %w", name, err)
		}
		values.Set(name, val)
	}
	if err := inputs(values); err != nil {
		return nil, err
	}
	// The action is what the page says, as it is: only submitpath, of the
	// definition, is a template (the site would read .Config otherwise).
	action := attr(form, "action")
	if l.Submitpath != "" {
		if action, err = e.render(l.Submitpath, v, url.QueryEscape); err != nil {
			return nil, err
		}
	}
	target := at
	if action != "" {
		ref, err := url.Parse(action)
		if err != nil {
			return nil, fmt.Errorf("login form of %s: action: %w", at.Host, withoutURL(err))
		}
		target = at.ResolveReference(ref)
		if l.Submitpath == "" {
			target = e.secured(target)
		}
	}
	if strings.EqualFold(attr(form, "method"), "get") {
		target.RawQuery = values.Encode()
		return loginBody(e.loginFetch(ctx, http.MethodGet, target, nil, headers))
	}
	return loginBody(e.loginFetch(ctx, http.MethodPost, target, values, headers))
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return strings.EqualFold(a.Key, key) })
}

// loginErrors looks for the error blocks of the login in the page after it.
func (e *Engine) loginErrors(body []byte, v vars) error {
	if len(e.def.Login.Error) == 0 {
		return nil
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("read page after the login: %w", err)
	}
	msg, found, err := e.errorBlocks(doc, e.def.Login.Error, v)
	if err != nil {
		return err
	}
	if found {
		if msg == "" {
			msg = "errore senza messaggio"
		}
		return &LoginError{Message: msg}
	}
	return nil
}

// loginTest reads the test page of the login: its selector must be there,
// and the page must not be the one of the login.
func (e *Engine) loginTest(ctx context.Context, v vars) error {
	t := e.def.Login.Test
	if t == nil || (t.Path == "" && t.Selector == "") {
		return nil
	}
	u := e.base
	if t.Path != "" {
		var err error
		if u, err = e.resolvePath(t.Path, v); err != nil {
			return err
		}
	}
	a, err := e.loginFetch(ctx, http.MethodGet, u, nil, nil)
	if err != nil {
		return err
	}
	if e.needLogin(u, a, v) {
		return &siteTrouble{msg: "dopo il login la pagina di prova non mostra la sessione (credenziali sbagliate, o sito in manutenzione?)"}
	}
	return nil
}

// needLogin tells whether an answer of a site with a login shows the
// session closed, as Prowlarr does: the answer came from a redirect, or the
// selector of the test of the login is not in the HTML page (an answer that
// is not HTML has no selector to look for).
func (e *Engine) needLogin(asked *url.URL, a *answer, v vars) bool {
	l := e.def.Login
	if l == nil {
		return false
	}
	if a.page.String() != asked.String() {
		return true
	}
	if l.Test == nil || l.Test.Selector == "" || !a.html {
		return false
	}
	doc, err := html.Parse(bytes.NewReader(a.body))
	if err != nil {
		return true
	}
	n, err := e.query(doc, l.Test.Selector, v)
	return err != nil || n == nil
}

// parseCookies reads "a=1; b=2" (a header Cookie copied from a browser).
func parseCookies(s string) []*http.Cookie {
	var out []*http.Cookie
	for _, part := range strings.Split(s, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		out = append(out, &http.Cookie{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value)})
	}
	return out
}

// andMatchSkip are the words andmatch does not look for, those of Prowlarr.
var andMatchSkip = []string{"and", "the", "an", "of"}

// andMatch is the rows filter andmatch: every word of query (of its first
// limit characters, when the argument gives them) is in the title. Words of
// one character and the common ones are skipped. Stricter than Prowlarr, on
// purpose: there two of the words are enough, in the title or in the
// description (IndexerBase.FilterReleasesByQuery). query is without the season
// or the episode the app added (vars.Match): the search drops the wrong ones,
// and a pack of several seasons does not name the one looked for (message 603).
func andMatch(title, query string, args Args) bool {
	if len(args) == 1 {
		if n, err := strconv.Atoi(args[0]); err == nil && n > 0 && n < len([]rune(query)) {
			query = string([]rune(query)[:n])
		}
	}
	title = strings.ToLower(title)
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
	for _, w := range words {
		if len([]rune(w)) <= 1 || slices.Contains(andMatchSkip, w) {
			continue
		}
		if !strings.Contains(title, w) {
			return false
		}
	}
	return true
}
