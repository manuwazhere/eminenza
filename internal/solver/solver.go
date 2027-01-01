// Package solver gets pages behind a browser challenge (Cloudflare,
// DDoS-Guard) through a separate solver process with the FlareSolverr API
// (FlareSolverr itself, or Byparr), and reuses the cookies and the user
// agent of a solution for the next requests to the same host.
package solver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Request is a page to get through the solver.
type Request struct {
	Method   string // GET or POST
	URL      string
	PostData string // the url-encoded form of a POST
}

// Solution is the page the solver got, with what the site gave it to let
// the next requests through.
type Solution struct {
	HTML      []byte
	Status    int
	FinalURL  string
	Headers   http.Header
	Cookies   []*http.Cookie
	UserAgent string
}

// Solver gets a page behind a challenge.
type Solver interface {
	Solve(ctx context.Context, req Request) (Solution, error)
}

// ErrChallenge is a page that is still a challenge: the solver did not pass
// it, or there is no solver.
var ErrChallenge = errors.New("challenge not passed")

// challengeMarkers are parts of the pages of a challenge.
var challengeMarkers = []string{
	"<title>just a moment...</title>",
	"<title>attention required! | cloudflare</title>",
	"<title>ddos-guard</title>",
	"cf-browser-verification",
	"challenge-platform",
	"window._cf_chl_opt",
	"cf_chl_opt",
}

// IsChallenge tells whether an answer is a browser challenge and not the
// page: the cf-mitigated header of Cloudflare, or a 403, 429 or 503 of a
// Cloudflare or DDoS-Guard server with the markers of a challenge page.
func IsChallenge(status int, h http.Header, body []byte) bool {
	if strings.EqualFold(h.Get("Cf-Mitigated"), "challenge") {
		return true
	}
	if status != http.StatusForbidden && status != http.StatusServiceUnavailable && status != http.StatusTooManyRequests {
		return false
	}
	server := strings.ToLower(h.Get("Server"))
	if !strings.Contains(server, "cloudflare") && !strings.Contains(server, "ddos-guard") {
		return false
	}
	lower := bytes.ToLower(body)
	for _, m := range challengeMarkers {
		if bytes.Contains(lower, []byte(m)) {
			return true
		}
	}
	return false
}

// FlareSolverr is a client of the API of FlareSolverr (POST /v1).
type FlareSolverr struct {
	URL        string        // e.g. http://127.0.0.1:8191
	MaxTimeout time.Duration // what the solver may spend on one page; 0 is 60s
	Client     *http.Client  // nil: a client with MaxTimeout plus a margin
}

type fsRequest struct {
	Cmd        string `json:"cmd"`
	URL        string `json:"url"`
	MaxTimeout int64  `json:"maxTimeout"`
	PostData   string `json:"postData,omitempty"`
}

type fsAnswer struct {
	Status   string `json:"status"`
	Message  string `json:"message"`
	Solution struct {
		URL      string            `json:"url"`
		Status   int               `json:"status"`
		Headers  map[string]string `json:"headers"`
		Response string            `json:"response"`
		Cookies  []struct {
			Name     string  `json:"name"`
			Value    string  `json:"value"`
			Domain   string  `json:"domain"`
			Path     string  `json:"path"`
			Expires  float64 `json:"expires"`
			HTTPOnly bool    `json:"httpOnly"`
			Secure   bool    `json:"secure"`
		} `json:"cookies"`
		UserAgent string `json:"userAgent"`
	} `json:"solution"`
}

func (f *FlareSolverr) maxTimeout() time.Duration {
	if f.MaxTimeout > 0 {
		return f.MaxTimeout
	}
	return 60 * time.Second
}

func (f *FlareSolverr) client() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return &http.Client{Timeout: f.maxTimeout() + 15*time.Second}
}

// Solve asks FlareSolverr for the page. A page that is still a challenge is
// ErrChallenge.
func (f *FlareSolverr) Solve(ctx context.Context, req Request) (Solution, error) {
	cmd := "request.get"
	if strings.EqualFold(req.Method, http.MethodPost) {
		cmd = "request.post"
	}
	payload, err := json.Marshal(fsRequest{Cmd: cmd, URL: req.URL, MaxTimeout: f.maxTimeout().Milliseconds(), PostData: req.PostData})
	if err != nil {
		return Solution{}, fmt.Errorf("flaresolverr request: %w", err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(f.URL, "/")+"/v1", bytes.NewReader(payload))
	if err != nil {
		return Solution{}, fmt.Errorf("flaresolverr request: %w", noAddress(err))
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := f.client().Do(hreq)
	if err != nil {
		return Solution{}, fmt.Errorf("flaresolverr: %w", noAddress(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return Solution{}, fmt.Errorf("flaresolverr: read answer: %w", noAddress(err))
	}
	var a fsAnswer
	if err := json.Unmarshal(body, &a); err != nil {
		return Solution{}, fmt.Errorf("flaresolverr: answer %d not JSON: %w", resp.StatusCode, err)
	}
	if a.Status != "ok" {
		return Solution{}, fmt.Errorf("flaresolverr: %s: %s", a.Status, a.Message)
	}
	s := Solution{HTML: []byte(a.Solution.Response), Status: a.Solution.Status, FinalURL: a.Solution.URL,
		Headers: http.Header{}, UserAgent: a.Solution.UserAgent}
	for k, v := range a.Solution.Headers {
		s.Headers.Set(k, v)
	}
	for _, c := range a.Solution.Cookies {
		s.Cookies = append(s.Cookies, &http.Cookie{Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path, HttpOnly: c.HTTPOnly, Secure: c.Secure})
	}
	if s.Status == 0 {
		s.Status = http.StatusOK
	}
	if IsChallenge(s.Status, s.Headers, s.HTML) {
		return s, fmt.Errorf("flaresolverr on %s: %w", hostOf(req.URL), ErrChallenge)
	}
	return s, nil
}

// readyName is the name of the program in the greeting of GET /:
// "FlareSolverr is ready!", "Byparr is working!".
var readyName = regexp.MustCompile(`^([A-Za-z][\w.-]{1,30}) is \w+!?$`)

// versionLike is what a version looks like; anything else is not shown.
var versionLike = regexp.MustCompile(`^[\w.+-]{1,30}$`)

// About is the name and the version the solver gives on GET /, each one empty
// when it is not said (a program with the same API need not); an error when
// the solver does not answer well.
func (f *FlareSolverr) About(ctx context.Context) (name, version string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(f.URL, "/")+"/", nil)
	if err != nil {
		return "", "", fmt.Errorf("flaresolverr: %w", noAddress(err))
	}
	resp, err := f.client().Do(req)
	if err != nil {
		return "", "", fmt.Errorf("flaresolverr: %w", noAddress(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", "", fmt.Errorf("flaresolverr: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", fmt.Errorf("flaresolverr: read the answer: %w", noAddress(err))
	}
	var v struct {
		Msg     string `json:"msg"`
		Version string `json:"version"`
	}
	if json.Unmarshal(body, &v) != nil {
		return "", "", nil // a page, not the greeting: it answers all the same
	}
	if m := readyName.FindStringSubmatch(v.Msg); m != nil {
		name = m[1]
	}
	if versionLike.MatchString(v.Version) {
		version = v.Version
	}
	return name, version, nil
}

// noAddress is the cause of a network error without the address of the solver,
// which can have a user in it and goes in the log and on the pages: neither the
// URL, nor the host and the addresses the errors under it repeat.
func noAddress(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Op == "parse" {
			return errors.New("the address is not valid")
		}
		err = ue.Err
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return &quietError{"host not found: " + dns.Err, err}
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return &quietError{op.Op + ": " + op.Err.Error(), err}
	}
	var addr *net.AddrError
	if errors.As(err, &addr) {
		return &quietError{addr.Err, err}
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return &quietError{"the certificate is not valid", err}
	}
	return err
}

// quietError is err with a text of its own.
type quietError struct {
	text string
	err  error
}

func (e *quietError) Error() string { return e.text }
func (e *quietError) Unwrap() error { return e.err }

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return "?"
}

// Doer sends a request, as *http.Client does.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Client sends requests through Base and, when the answer is a challenge,
// gets the page through Solver; the cookies and the user agent of the
// solution go on the next requests to that host, until a challenge comes
// back.
type Client struct {
	Base    Doer
	Solver  Solver // nil: a challenge is ErrChallenge
	MaxBody int64  // the largest answer read to look for a challenge; 0 is 8 MiB
	// Always sends every request through Solver, not only after a
	// challenge (the solver mode "always" of an indexer).
	Always bool
	// OnSolved, when set, is called with what a solution gave for a host
	// (to keep it), and OnCleared when a challenge came back on a host that
	// had it (to forget it). They run on the goroutine of Do.
	OnSolved  func(host string, cookies []*http.Cookie, userAgent string)
	OnCleared func(host string)
	// Check, when set, is asked before an address is given to the solver,
	// which connects by itself; an error refuses it.
	Check func(ctx context.Context, u *url.URL) error

	mu    sync.Mutex
	hosts map[string]clearance
}

type clearance struct {
	cookies   []*http.Cookie
	userAgent string
}

// Seed gives a host the cookies and the user agent of an earlier solution:
// they go on the requests to it until a challenge comes back.
func (c *Client) Seed(host string, cookies []*http.Cookie, userAgent string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hosts == nil {
		c.hosts = map[string]clearance{}
	}
	c.hosts[host] = clearance{cookies: cookies, userAgent: userAgent}
}

type sensitiveKey struct{}

// Sensitive marks the requests of ctx as carrying credentials (a login):
// they are never sent through the solver, which would get the form and could
// follow a redirect anywhere. On a challenge the solver gets a plain GET of
// the address, and the request goes again directly with the clearance.
func Sensitive(ctx context.Context) context.Context {
	return context.WithValue(ctx, sensitiveKey{}, true)
}

// IsSensitive tells whether ctx was marked by Sensitive.
func IsSensitive(ctx context.Context) bool {
	b, _ := ctx.Value(sensitiveKey{}).(bool)
	return b
}

// Do implements Doer.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	if IsSensitive(req.Context()) {
		return c.doSensitive(req)
	}
	host := req.URL.Host
	c.mu.Lock()
	cl, cleared := c.hosts[host]
	c.mu.Unlock()
	out := req
	if cleared {
		out = req.Clone(req.Context())
		for _, k := range cl.cookies {
			out.AddCookie(&http.Cookie{Name: k.Name, Value: k.Value})
		}
		if cl.userAgent != "" {
			out.Header.Set("User-Agent", cl.userAgent)
		}
	}
	var post string
	if req.GetBody != nil && req.Method == http.MethodPost {
		b, err := req.GetBody()
		if err == nil {
			data, _ := io.ReadAll(io.LimitReader(b, 1<<20))
			b.Close()
			post = string(data)
		}
	}
	if !c.Always {
		resp, err := c.Base.Do(out)
		if err != nil {
			return nil, err
		}
		max := c.MaxBody
		if max <= 0 {
			max = 8 << 20
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", host, err)
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		if !IsChallenge(resp.StatusCode, resp.Header, body) {
			return resp, nil
		}
		if cleared {
			c.mu.Lock()
			delete(c.hosts, host)
			c.mu.Unlock()
			if c.OnCleared != nil {
				c.OnCleared(host)
			}
		}
	}
	if c.Solver == nil {
		return nil, fmt.Errorf("challenge on %s, no solver: %w", host, ErrChallenge)
	}
	if err := c.check(req); err != nil {
		return nil, err
	}
	sol, err := c.Solver.Solve(req.Context(), Request{Method: req.Method, URL: req.URL.String(), PostData: post})
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.hosts == nil {
		c.hosts = map[string]clearance{}
	}
	c.hosts[host] = clearance{cookies: sol.Cookies, userAgent: sol.UserAgent}
	c.mu.Unlock()
	if c.OnSolved != nil {
		c.OnSolved(host, sol.Cookies, sol.UserAgent)
	}
	final := req.URL
	if u, err := url.Parse(sol.FinalURL); err == nil && u.Host != "" {
		final = u
	}
	freq := req.Clone(req.Context())
	freq.URL = final
	h := sol.Headers.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Del("Content-Encoding") // the solver gives the page decoded
	h.Del("Content-Length")
	return &http.Response{
		Status: http.StatusText(sol.Status), StatusCode: sol.Status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: h, Body: io.NopCloser(bytes.NewReader(sol.HTML)), ContentLength: int64(len(sol.HTML)), Request: freq,
	}, nil
}

func (c *Client) check(req *http.Request) error {
	if c.Check == nil {
		return nil
	}
	return c.Check(req.Context(), req.URL)
}

// withClearance is req with the cookies and the user agent the solver got
// for its host, and a body of its own.
func (c *Client) withClearance(req *http.Request) (*http.Request, bool, error) {
	c.mu.Lock()
	cl, cleared := c.hosts[req.URL.Host]
	c.mu.Unlock()
	out := req.Clone(req.Context())
	if req.GetBody != nil {
		b, err := req.GetBody()
		if err != nil {
			return nil, false, fmt.Errorf("request body: %w", err)
		}
		out.Body = b
	}
	if cleared {
		for _, k := range cl.cookies {
			out.AddCookie(&http.Cookie{Name: k.Name, Value: k.Value})
		}
		if cl.userAgent != "" {
			out.Header.Set("User-Agent", cl.userAgent)
		}
	}
	return out, cleared, nil
}

// doSensitive sends a request with credentials directly; on a challenge
// the solver gets a GET of the address without them, and the request goes
// again, directly, with the clearance. Always does not apply.
func (c *Client) doSensitive(req *http.Request) (*http.Response, error) {
	host := req.URL.Host
	try := func() (*http.Response, bool, error) {
		out, _, err := c.withClearance(req)
		if err != nil {
			return nil, false, err
		}
		resp, err := c.Base.Do(out)
		if err != nil {
			return nil, false, err
		}
		max := c.MaxBody
		if max <= 0 {
			max = 8 << 20
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
		resp.Body.Close()
		if err != nil {
			return nil, false, fmt.Errorf("read %s: %w", host, err)
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		return resp, IsChallenge(resp.StatusCode, resp.Header, body), nil
	}
	resp, challenged, err := try()
	if err != nil || !challenged {
		return resp, err
	}
	if c.Solver == nil {
		return nil, fmt.Errorf("challenge on %s, no solver: %w", host, ErrChallenge)
	}
	if err := c.check(req); err != nil {
		return nil, err
	}
	u := *req.URL
	u.RawQuery = "" // a login by GET has the credentials there
	sol, err := c.Solver.Solve(req.Context(), Request{Method: http.MethodGet, URL: u.String()})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrChallenge, err)
	}
	c.mu.Lock()
	if c.hosts == nil {
		c.hosts = map[string]clearance{}
	}
	c.hosts[host] = clearance{cookies: sol.Cookies, userAgent: sol.UserAgent}
	c.mu.Unlock()
	if c.OnSolved != nil {
		c.OnSolved(host, sol.Cookies, sol.UserAgent)
	}
	resp, challenged, err = try()
	if err != nil {
		return nil, err
	}
	if challenged {
		return nil, fmt.Errorf("challenge on %s after the solver: %w", host, ErrChallenge)
	}
	return resp, nil
}
