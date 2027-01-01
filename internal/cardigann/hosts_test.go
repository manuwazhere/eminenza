package cardigann

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// Every address written whole in the definition is a host of it: the
// domains, the old ones, and the paths of the search, the login, its test
// and the request before a download, with the settings of the user.
func TestHostsOfADefinition(t *testing.T) {
	d := loadLogin(t, func(d *Definition) {
		d.LegacyLinks = []string{"https://vecchio.example/"}
		d.Settings = append(d.Settings, Setting{Name: "api", Type: "text", Default: "api.example"})
		d.Search.Paths = append(d.Search.Paths, Path{Path: "https://{{ .Config.api }}/q"},
			Path{Path: "{{ if .Keywords }}https://parole.example/{{ else }}https://vuota.example/{{ end }}"})
		d.Login.Path = "https://login.example/entra"
		d.Login.Submitpath = "https://invio.example/entra"
		d.Login.Test.Path = "https://prova.example/"
		d.Download = &Download{Before: &Before{Path: "https://Prima.example/grazie"}}
	})
	want := []string{"finto.example", "vecchio.example", "mio.example", "vuota.example", "parole.example",
		"login.example", "invio.example", "prova.example", "prima.example"}
	if got := d.Hosts("", map[string]string{"api": "mio.example"}); !slices.Equal(got, want) {
		t.Errorf("hosts %v\nwant  %v", got, want)
	}
}

func TestPublicAddresses(t *testing.T) {
	for ip, want := range map[string]bool{"1.1.1.1": true, "2606:4700:4700::1111": true, "127.0.0.1": false, "10.1.2.3": false,
		"192.168.50.4": false, "172.16.0.1": false, "169.254.169.254": false, "100.100.1.1": false, "0.0.0.0": false, "::1": false,
		"fe80::1": false, "fd00::1": false, "::ffff:192.168.50.4": false, "64:ff9b::c0a8:3204": false, "224.0.0.1": false} {
		if got := public(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s public %v, want %v", ip, got, want)
		}
	}
}

// A definition of the catalog connects to no address of the local network,
// whatever name leads there; an own one only to the ones of its links.
func TestNoRequestToTheLocalNetwork(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, "<html></html>")
	}))
	defer srv.Close()
	byName := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	for _, c := range []struct {
		link    string
		private []string
		ok      bool
	}{{srv.URL, nil, false}, {byName, nil, false}, {srv.URL, []string{"https://altro.example/"}, false}, {srv.URL, []string{srv.URL + "/"}, true}} {
		hits.Store(0)
		d := loadLogin(t, func(d *Definition) { d.Links, d.Login = []string{c.link + "/"}, nil })
		e, err := New(d, Options{PublicOnly: true, PrivateLinks: c.private})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.Search(context.Background(), Query{Keywords: "x"})
		if c.ok != (err == nil) || !c.ok && !errors.Is(err, ErrPrivateAddress) || c.ok != (hits.Load() == 1) {
			t.Errorf("%s with %v: %v, %d requests", c.link, c.private, err, hits.Load())
		}
		u, _ := url.Parse(c.link)
		if err := CheckPublic(context.Background(), u, c.private); c.ok != (err == nil) {
			t.Errorf("CheckPublic(%s, %v): %v", c.link, c.private, err)
		}
	}
}

// With a login or a key no redirect goes from https to http, and no cookie
// of the session goes in clear.
func TestNoRedirectInClear(t *testing.T) {
	from, _ := http.NewRequest("GET", "https://finto.example/a", nil)
	to, _ := http.NewRequest("GET", "http://finto.example/a", nil)
	for _, c := range []struct {
		edit func(*Definition)
		ok   bool
	}{{nil, false}, {func(d *Definition) { d.Login, d.Settings = nil, []Setting{{Name: "apikey", Type: "text"}} }, false},
		{func(d *Definition) { d.Login, d.Settings = nil, nil }, true}} {
		e, err := New(loadLogin(t, c.edit), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.checkRedirect(to, []*http.Request{from}); c.ok != (err == nil) {
			t.Errorf("login %v: %v", e.def.Login != nil, err)
		}
		e.jar.SetCookies(from.URL, []*http.Cookie{{Name: "sid", Value: "1"}})
		if n := len(e.jar.Cookies(from.URL)); n != 1 {
			t.Errorf("%d cookies on https", n)
		}
		if n := len(e.jar.Cookies(to.URL)); n != 0 {
			t.Errorf("%d cookies in clear", n)
		}
	}
}

// inClear answers every request with body and keeps those in http.
type inClear struct {
	body  string
	all   int
	http  []string
	https []string // whole
}

func (c *inClear) Do(r *http.Request) (*http.Response, error) {
	c.all++
	if r.URL.Scheme == "http" {
		c.http = append(c.http, r.Method+" "+r.URL.Path)
	} else {
		c.https = append(c.https, r.Method+" "+r.URL.String())
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(c.body)), Request: r}, nil
}

// With the domain chosen in https and a login or a key, nothing goes in http
// to the hosts of the definition: the form of the login page and a download
// link go in https (part 3, 3-bis), a search is an error, and no new login.
// Without credentials, or with the domain in http, it goes (message 531, part
// 2, 4).
func TestNoRequestInClear(t *testing.T) {
	ctx := context.Background()
	open := `<a href="logout.php">Esci</a>`
	form := func(d *Definition) { d.Login.Method, d.Login.Form = "form", "" }
	search := func(d *Definition) { d.Search.Paths = []Path{{Path: "http://finto.example/cerca"}} }
	link := func(e *Engine) error { _, _, err := e.Get(ctx, "http://finto.example/scarica/1"); return err }
	look := func(e *Engine) error { _, err := e.Search(ctx, Query{Keywords: "x"}); return err }
	key := func(d *Definition) { d.Login, d.Settings = nil, []Setting{{Name: "apikey", Type: "text"}} }
	free := func(d *Definition) { d.Login, d.Settings = nil, nil }
	both := func(a, b func(*Definition)) func(*Definition) { return func(d *Definition) { a(d); b(d) } }
	for name, c := range map[string]struct {
		edit func(*Definition)
		base string
		page string
		do   func(*Engine) error
		all  int
		want string // the first request in http; "" none, with the error
		sec  string // the start of a request that came in https instead of http, with no error of http
	}{
		"form of the login":            {form, "", open + `<form method="post" action="http://finto.example/entra?a=1"><input name="x"></form>`, look, 4, "", "POST https://finto.example/entra?a=1"},
		"form of the login, by GET":    {form, "", open + `<form method="get" action="http://finto.example/entra"><input name="x"></form>`, look, 4, "", "GET https://finto.example/entra?"},
		"search":                       {search, "", open, look, 2, "", ""},
		"download":                     {nil, "", open, link, 3, "", "GET https://finto.example/scarica/1"},
		"search, a key":                {both(key, search), "", open, look, 0, "", ""},
		"download, a key":              {key, "", open, link, 1, "", "GET https://finto.example/scarica/1"},
		"search, no credentials":       {both(free, search), "", open, look, 1, "GET /cerca", ""},
		"download, no credentials":     {free, "", open, link, 1, "GET /scarica/1", ""},
		"download, the domain in http": {nil, "http://finto.example/", open, link, 3, "POST /entra", ""},
	} {
		t.Run(name, func(t *testing.T) {
			c2 := &inClear{body: c.page}
			e, err := New(loadLogin(t, c.edit), Options{Settings: goodCredentials, Client: c2, BaseURL: c.base})
			if err != nil {
				t.Fatal(err)
			}
			err = c.do(e)
			if refused := err != nil && strings.Contains(err.Error(), "in http on finto.example refused"); refused != (c.want == "" && c.sec == "") {
				t.Errorf("error %v", err)
			}
			if c2.all != c.all || strings.Join(c2.http[:min(1, len(c2.http))], "") != c.want {
				t.Errorf("%d requests, want %d; in http %v, want %q", c2.all, c.all, c2.http, c.want)
			}
			if c.sec != "" && !slices.ContainsFunc(c2.https, func(r string) bool { return strings.HasPrefix(r, c.sec) }) {
				t.Errorf("requests in https %v, want %q", c2.https, c.sec)
			}
		})
	}
}

// Which links in http are asked in https (message 531, part 3, 3-bis): the
// path and the parameters stay, and so does the refusal of another port, of a
// host the definition has only in http, and of an address the definition
// writes itself.
func TestLinksAskedInHTTPS(t *testing.T) {
	ctx := context.Background()
	key := func(d *Definition) { d.Login, d.Settings = nil, []Setting{{Name: "apikey", Type: "text"}} }
	with := func(edit func(*Definition)) func(*Definition) { return func(d *Definition) { key(d); edit(d) } }
	const page = `<a class="dl" href="http://finto.example/file/1?k=a%2Fb">x</a>`
	selector := with(func(d *Definition) {
		d.Download = &Download{Selectors: []Selector{{Selector: "a.dl", Attribute: "href"}}}
	})
	for name, c := range map[string]struct {
		edit  func(*Definition)
		link  string
		https []string // all the requests; none is a refusal
	}{
		"path and parameters":       {key, "http://finto.example/s/%C3%A8?id=1&k=a%2Fb+c", []string{"GET https://finto.example/s/%C3%A8?id=1&k=a%2Fb+c"}},
		"port 80, capitals":         {key, "http://Finto.example:80/s", []string{"GET https://Finto.example/s"}},
		"the page and its link":     {selector, "http://finto.example/s", []string{"GET https://finto.example/s", "GET https://finto.example/file/1?k=a%2Fb"}},
		"another port":              {key, "http://finto.example:8080/s", nil},
		"port of https in http":     {key, "http://finto.example:443/s", nil},
		"a host only in http":       {with(func(d *Definition) { d.LegacyLinks = []string{"http://vecchio.example/"} }), "http://vecchio.example/s", nil},
		"a host not its own":        {key, "http://altro.example/s", nil},
		"the request before, by it": {with(func(d *Definition) { d.Download = &Download{Before: &Before{Path: "http://finto.example/grazie"}} }), "https://finto.example/s", nil},
	} {
		t.Run(name, func(t *testing.T) {
			site, told := &inClear{body: page}, 0
			e, err := New(loadLogin(t, c.edit), Options{Client: site, OnSecured: func() { told++ }})
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = e.Get(ctx, c.link)
			if refused := err != nil && (strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "outside the links")); refused != (c.https == nil) {
				t.Errorf("error %v", err)
			}
			if !slices.Equal(site.https, c.https) || len(site.http) != 0 || told != len(c.https) {
				t.Errorf("in https %v, want %v; in http %v; told %d times", site.https, c.https, site.http, told)
			}
		})
	}
}
