package solver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	challengePage = `<!DOCTYPE html><html><head><title>Just a moment...</title></head><body><script>window._cf_chl_opt={}</script></body></html>`
	realPage      = `<html><body><p>la pagina vera</p></body></html>`
	solvedUA      = "Mozilla/5.0 (finto) Chrome/120"
)

// challengeSite answers with a challenge unless the request has the cookie
// and the user agent of the fake solver.
func challengeSite(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		c, err := r.Cookie("cf_clearance")
		if err == nil && c.Value == "ok" && r.UserAgent() == solvedUA {
			_, _ = w.Write([]byte(realPage))
			return
		}
		w.Header().Set("Server", "cloudflare")
		w.Header().Set("Cf-Mitigated", "challenge")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(challengePage))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fakeFlareSolverr answers /v1 with the page given by answer, and / with a
// version.
func fakeFlareSolverr(t *testing.T, calls *atomic.Int32, answer func(fsRequest) any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			_, _ = w.Write([]byte(`{"msg":"FlareSolverr is ready!","version":"3.3.21","userAgent":"x"}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("solver request %s %s", r.Method, r.URL)
		}
		calls.Add(1)
		var req fsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(answer(req))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func solved(req fsRequest) any {
	return map[string]any{"status": "ok", "message": "Challenge solved!", "solution": map[string]any{
		"url": req.URL, "status": 200, "headers": map[string]string{"Content-Type": "text/html", "Content-Encoding": "gzip"},
		"response": realPage, "userAgent": solvedUA,
		"cookies": []map[string]any{{"name": "cf_clearance", "value": "ok", "domain": "127.0.0.1", "path": "/"}},
	}}
}

func TestClientSolvesOnceAndReusesTheClearance(t *testing.T) {
	var hits, calls atomic.Int32
	site := challengeSite(t, &hits)
	var asked []fsRequest
	fs := fakeFlareSolverr(t, &calls, func(r fsRequest) any { asked = append(asked, r); return solved(r) })
	c := &Client{Base: http.DefaultClient, Solver: &FlareSolverr{URL: fs.URL}}
	for i, path := range []string{"/cerca/uno", "/cerca/due"} {
		req, _ := http.NewRequest(http.MethodGet, site.URL+path, nil)
		req.Header.Set("User-Agent", "il nostro")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		body, _ := io.ReadAll(resp.Body)
		if string(body) != realPage || resp.StatusCode != 200 {
			t.Errorf("request %d: %d %q", i, resp.StatusCode, body)
		}
		if resp.Header.Get("Content-Encoding") != "" {
			t.Errorf("request %d: Content-Encoding %q kept", i, resp.Header.Get("Content-Encoding"))
		}
	}
	if calls.Load() != 1 || hits.Load() != 2 {
		t.Errorf("solver calls %d, site hits %d; want 1 and 2 (the second request goes with the cookie)", calls.Load(), hits.Load())
	}
	if len(asked) == 1 && (asked[0].Cmd != "request.get" || asked[0].URL != site.URL+"/cerca/uno" || asked[0].MaxTimeout != 60000) {
		t.Errorf("solver asked %+v", asked[0])
	}
}

func TestClientWithoutSolver(t *testing.T) {
	var hits atomic.Int32
	site := challengeSite(t, &hits)
	c := &Client{Base: http.DefaultClient}
	req, _ := http.NewRequest(http.MethodGet, site.URL+"/", nil)
	if _, err := c.Do(req); !errors.Is(err, ErrChallenge) {
		t.Errorf("Do = %v, want ErrChallenge", err)
	}
}

func TestSolverThatDoesNotPass(t *testing.T) {
	var calls atomic.Int32
	still := fakeFlareSolverr(t, &calls, func(r fsRequest) any {
		return map[string]any{"status": "ok", "solution": map[string]any{"url": r.URL, "status": 403,
			"headers": map[string]string{"Server": "cloudflare"}, "response": challengePage}}
	})
	_, err := (&FlareSolverr{URL: still.URL}).Solve(context.Background(), Request{URL: "https://x.example/"})
	if !errors.Is(err, ErrChallenge) {
		t.Errorf("still a challenge: %v, want ErrChallenge", err)
	}
	failed := fakeFlareSolverr(t, &calls, func(fsRequest) any {
		return map[string]any{"status": "error", "message": "Error: Error solving the challenge. Timeout after 60.0 seconds."}
	})
	_, err = (&FlareSolverr{URL: failed.URL}).Solve(context.Background(), Request{URL: "https://x.example/"})
	if err == nil || errors.Is(err, ErrChallenge) || !strings.Contains(err.Error(), "Timeout after 60.0 seconds") {
		t.Errorf("solver error: %v, want its message", err)
	}
}

func TestPostGoesAsPostData(t *testing.T) {
	var hits, calls atomic.Int32
	site := challengeSite(t, &hits)
	var asked fsRequest
	fs := fakeFlareSolverr(t, &calls, func(r fsRequest) any { asked = r; return solved(r) })
	c := &Client{Base: http.DefaultClient, Solver: &FlareSolverr{URL: fs.URL}}
	req, _ := http.NewRequest(http.MethodPost, site.URL+"/login", strings.NewReader("user=a&pass=b"))
	if _, err := c.Do(req); err != nil {
		t.Fatal(err)
	}
	if asked.Cmd != "request.post" || asked.PostData != "user=a&pass=b" {
		t.Errorf("solver asked %+v", asked)
	}
}

func TestAbout(t *testing.T) {
	var calls atomic.Int32
	fs := fakeFlareSolverr(t, &calls, solved)
	if name, v, err := (&FlareSolverr{URL: fs.URL + "/"}).About(context.Background()); err != nil || v != "3.3.21" || name != "FlareSolverr" {
		t.Errorf("About = %q, %q, %v", name, v, err)
	}
}

// A program with the same API that answers well is there, whatever it says of
// itself; any other answer is an error of the service.
func TestAboutOfOthers(t *testing.T) {
	for _, c := range []struct {
		status        int
		body          string
		name, version string
		ok            bool
	}{
		{200, `{"msg":"ready"}`, "", "", true},
		{200, `{"version":""}`, "", "", true},
		{200, `{"msg":"Byparr is working!","version":"2.1.0"}`, "Byparr", "2.1.0", true},
		{200, `{"msg":"Byparr is ready!"}`, "Byparr", "", true},
		{200, `{"msg":"<b>x</b> is ready!","version":"see http://10.0.0.5/"}`, "", "", true},
		{200, `{"msg":7}`, "", "", true},
		{200, `<html>pronto</html>`, "", "", true},
		{204, ``, "", "", true},
		{500, `{"msg":"ready"}`, "", "", false},
		{404, `{"version":"3.3.21"}`, "", "", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		name, v, err := (&FlareSolverr{URL: srv.URL}).About(context.Background())
		srv.Close()
		if name != c.name || v != c.version || (err == nil) != c.ok {
			t.Errorf("%d %q: About = %q, %q, %v", c.status, c.body, name, v, err)
		}
	}
}

func TestIsChallenge(t *testing.T) {
	cf := http.Header{"Server": {"cloudflare"}}
	for _, c := range []struct {
		name   string
		status int
		h      http.Header
		body   string
		want   bool
	}{
		{"cf-mitigated", 200, http.Header{"Cf-Mitigated": {"challenge"}}, "", true},
		{"cloudflare 503 page", 503, cf, challengePage, true},
		{"cloudflare 403 attention", 403, cf, "<title>Attention Required! | Cloudflare</title>", true},
		{"ddos-guard", 403, http.Header{"Server": {"ddos-guard"}}, "<title>DDoS-Guard</title>", true},
		{"cloudflare 403 without markers", 403, cf, "<p>vietato</p>", false},
		{"403 of another server", 403, http.Header{"Server": {"nginx"}}, challengePage, false},
		{"page of cloudflare", 200, cf, challengePage, false},
	} {
		if got := IsChallenge(c.status, c.h, []byte(c.body)); got != c.want {
			t.Errorf("%s: IsChallenge = %v, want %v", c.name, got, c.want)
		}
	}
}

// solverFunc is a Solver made of a function.
type solverFunc func(context.Context, Request) (Solution, error)

func (f solverFunc) Solve(ctx context.Context, r Request) (Solution, error) { return f(ctx, r) }

// doerFunc is a Doer made of a function.
type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// With Always every request goes to the solver and never to the site; the
// solution is handed to OnSolved.
func TestClientAlways(t *testing.T) {
	base := doerFunc(func(*http.Request) (*http.Response, error) {
		t.Error("request sent to the site with Always")
		return nil, errors.New("no")
	})
	var solved []string
	c := &Client{Base: base, Always: true,
		Solver: solverFunc(func(_ context.Context, r Request) (Solution, error) {
			return Solution{HTML: []byte("pagina"), Status: 200, FinalURL: r.URL, Cookies: []*http.Cookie{{Name: "k", Value: "v"}}, UserAgent: "UA"}, nil
		}),
		OnSolved: func(host string, cs []*http.Cookie, ua string) { solved = append(solved, host+" "+cs[0].Value+" "+ua) },
	}
	req, _ := http.NewRequest(http.MethodGet, "https://finto.example/cerca", nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "pagina" || len(solved) != 1 || solved[0] != "finto.example v UA" {
		t.Errorf("body %q, solved %v", body, solved)
	}
	if _, err := (&Client{Base: base, Always: true}).Do(req); !errors.Is(err, ErrChallenge) {
		t.Errorf("Always without a solver: %v", err)
	}
}

// A request marked Sensitive (a login) never goes to the solver with its
// body or its query: the solver gets a GET of the address, and the request
// goes again directly, with the clearance and its body.
func TestSensitiveRequestNeverGoesToTheSolver(t *testing.T) {
	var hits, calls atomic.Int32
	var bodies []string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		c, err := r.Cookie("cf_clearance")
		if err == nil && c.Value == "ok" && r.UserAgent() == solvedUA {
			bodies = append(bodies, string(b))
			_, _ = w.Write([]byte(realPage))
			return
		}
		w.Header().Set("Server", "cloudflare")
		w.Header().Set("Cf-Mitigated", "challenge")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(challengePage))
	}))
	defer site.Close()
	var got []fsRequest
	fs := fakeFlareSolverr(t, &calls, func(r fsRequest) any { got = append(got, r); return solved(r) })
	for _, always := range []bool{false, true} {
		got, bodies = nil, nil
		c := &Client{Base: http.DefaultClient, Solver: &FlareSolverr{URL: fs.URL}, Always: always}
		req, _ := http.NewRequestWithContext(Sensitive(context.Background()), http.MethodPost, site.URL+"/entra?pwd=segreta", strings.NewReader("uid=u&pwd=segreta"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("always %v: %v", always, err)
		}
		resp.Body.Close()
		if len(got) != 1 || got[0].Cmd != "request.get" || got[0].PostData != "" || strings.Contains(got[0].URL, "segreta") {
			t.Errorf("always %v: the solver got %+v", always, got)
		}
		if len(bodies) != 1 || bodies[0] != "uid=u&pwd=segreta" {
			t.Errorf("always %v: the site got the bodies %q", always, bodies)
		}
	}
}

// The errors of the network say what went wrong, never the address nor who is in
// it.
func TestErrorsWithoutTheAddress(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	l.Close()
	hold := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hold }))
	defer slow.Close()
	defer close(hold)
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		c.(*net.TCPConn).SetLinger(0)
		c.Close()
	}))
	defer cut.Close()
	safe := httptest.NewTLSServer(http.NotFoundHandler())
	safe.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer safe.Close()
	noHost := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "solver.example", Server: "192.0.2.53:53", IsNotFound: true}}
	}}}
	with := func(raw string) string { return strings.Replace(raw, "://", "://pippo:pluto@", 1) }
	for _, c := range []struct {
		name, url string
		client    *http.Client
		want      string
		is        error
	}{
		{"refused", with("http://" + closed), nil, "connection refused", syscall.ECONNREFUSED},
		{"no host", with("http://solver.example:8191"), noHost, "no such host", nil},
		{"no answer", with(slow.URL), nil, "deadline exceeded", context.DeadlineExceeded},
		{"cut", with(cut.URL), nil, "", nil},
		{"certificate", with(safe.URL), nil, "certificate is not valid", nil},
		{"address", "http://pippo:pluto@solver.example:porta", nil, "address is not valid", nil},
	} {
		f := &FlareSolverr{URL: c.url, Client: c.client}
		for _, call := range []func(context.Context) error{
			func(ctx context.Context) error { _, _, err := f.About(ctx); return err },
			func(ctx context.Context) error {
				_, err := f.Solve(ctx, Request{URL: "http://sito.example/"})
				return err
			},
		} {
			limit := 30 * time.Second // on a loaded machine a TLS handshake takes its time
			if c.is == context.DeadlineExceeded {
				limit = 200 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			err := call(ctx)
			cancel()
			if err == nil || !strings.Contains(err.Error(), c.want) || c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("%s: %v, want %q", c.name, err, c.want)
				continue
			}
			for _, not := range []string{"pippo", "pluto", "127.0.0.1", "solver.example", "porta", "192.0.2.53"} {
				if strings.Contains(err.Error(), not) {
					t.Errorf("%s: %q has %q", c.name, err, not)
				}
			}
		}
	}
}
