package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// hostReq sends a request with the Host and the headers given, straight to
// the handler: the test env's do always says arr.lan.
func hostReq(e *env, method, target, host string, header map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var body *strings.Reader
	if method == http.MethodPost {
		body = strings.NewReader(url.Values{}.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, target, body)
	r.Host = host
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

// A page on another site whose name is made to resolve to the app (DNS
// rebinding) sends its own name as Host and as Origin: both are refused, on
// reading as on changing.
func TestUnknownHostIsRefused(t *testing.T) {
	e := newEnv(t)
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		for _, host := range []string{"evil.example:8787", "evil.example", "arr.lan.evil.example", "localhost.evil.example"} {
			h := map[string]string{"Origin": "http://" + host}
			if w := hostReq(e, method, "/titolo/movie/192/richiedi", host, h); w.Code != http.StatusMisdirectedRequest {
				t.Errorf("%s with Host %s: status %d, want 421", method, host, w.Code)
			}
			if w := hostReq(e, method, "/stato", host, nil); w.Code != http.StatusMisdirectedRequest {
				t.Errorf("%s /stato with Host %s: status %d, want 421", method, host, w.Code)
			}
		}
	}
	// A forwarded name is not believed: only Host counts.
	if w := hostReq(e, http.MethodGet, "/", "evil.example", map[string]string{"X-Forwarded-Host": "192.168.50.10:8787"}); w.Code != http.StatusMisdirectedRequest {
		t.Errorf("X-Forwarded-Host: status %d, want 421", w.Code)
	}
	if requestCount(t, e.st) != 0 {
		t.Error("a refused request changed the requests")
	}
}

// testMachine is the name of the machine in the tests, the same everywhere:
// the tests do not depend on the one they run on.
const testMachine = "media-box.home.lan"

// Without any configuration the app answers at its addresses: any IP
// literal, localhost and the name of the machine; and at the names listed in
// ALLOWED_HOSTS (arr.lan in the test env), with any port or the one given.
func TestKnownHostIsAccepted(t *testing.T) {
	e := newEnvWith(t, func(o *Options) {
		o.Config.AllowedHosts = []string{"arr.lan", "media.example.org:443", "proxy.lan:8443"}
	})
	hosts := []string{"192.168.50.10:8787", "192.168.50.10", "127.0.0.1:8787", "[::1]:8787", "[fd00::5]", "localhost:8787", "LOCALHOST",
		"arr.lan:8787", "ARR.LAN.", "arr.lan:9999", "media.example.org", "media.example.org:443", "proxy.lan:8443",
		testMachine + ":8787", "MEDIA-BOX:8787", "media-box"} // the name of the machine, long and short
	for _, host := range hosts {
		if w := hostReq(e, http.MethodGet, "/", host, nil); w.Code != http.StatusOK {
			t.Errorf("GET with Host %s: status %d, want 200", host, w.Code)
		}
	}
	for _, host := range []string{"media.example.org:8443", "proxy.lan", "proxy.lan:8787"} {
		if w := hostReq(e, http.MethodGet, "/", host, nil); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("GET with Host %s (listed with another port): status %d, want 421", host, w.Code)
		}
	}
	for _, host := range []string{"other-box:8787", "media-box.other.lan", "box:8787"} {
		if w := hostReq(e, http.MethodGet, "/", host, nil); w.Code != http.StatusMisdirectedRequest {
			t.Errorf("GET with Host %s (not the machine): status %d, want 421", host, w.Code)
		}
	}
}

// The Origin is checked against the same list, not against Host: an address
// of the machine must be the very one the page is served at (another service
// on the same IP is another site), while a listed name is good from any Host
// at its default port (a reverse proxy may pass its own Host or the IP).
func TestOriginIsCheckedAgainstTheList(t *testing.T) {
	e := newEnvWith(t, func(o *Options) {
		o.Config.AllowedHosts = []string{"arr.lan", "media.example.org"}
	})
	cases := []struct {
		host, origin string
		want         int
	}{
		{"192.168.50.10:8787", "http://192.168.50.10:8787", http.StatusSeeOther},
		{"192.168.50.10", "http://192.168.50.10", http.StatusSeeOther},
		{"192.168.50.10", "http://192.168.50.10:80", http.StatusSeeOther},   // default port, written or not
		{"192.168.50.10:80", "http://192.168.50.10", http.StatusSeeOther},   // same, the other way
		{"192.168.50.10", "https://192.168.50.10", http.StatusSeeOther},     // behind TLS the browser writes no port
		{"192.168.50.10:443", "https://192.168.50.10", http.StatusSeeOther}, // and Host may have it
		{"localhost:8787", "http://localhost:8787", http.StatusSeeOther},
		{"[::1]:8787", "http://[::1]:8787", http.StatusSeeOther},
		{"192.168.50.10:8787", "https://media.example.org", http.StatusSeeOther}, // listed: good from any Host
		{"arr.lan:8787", "http://media.example.org", http.StatusSeeOther},
		{"arr.lan:8787", "http://arr.lan:8787", http.StatusSeeOther},              // listed, served at that very address
		{"arr.lan:8787", "http://arr.lan:9999", http.StatusForbidden},             // listed, but another port of it
		{"arr.lan:8787", "http://media.example.org:8080", http.StatusForbidden},   // listed with no port: default port only
		{"192.168.50.10:8787", "http://192.168.50.10:8080", http.StatusForbidden}, // qBittorrent's port on the same IP
		{"192.168.50.10:8787", "http://192.168.50.11:8787", http.StatusForbidden}, // another machine
		{"192.168.50.10:8787", "http://localhost:8787", http.StatusForbidden},
		{"localhost:8787", "http://127.0.0.1:8787", http.StatusForbidden},
		{"192.168.50.10", "http://192.168.50.10:443", http.StatusForbidden}, // 443 is not http's default
		{"192.168.50.10:8787", "http://evil.example:8787", http.StatusForbidden},
		{"arr.lan:8787", "http://evil.example:8787", http.StatusForbidden},
		{"192.168.50.10:8787", "null", http.StatusForbidden},
		{"192.168.50.10:8787", "ftp://192.168.50.10:8787", http.StatusForbidden},
	}
	for _, c := range cases {
		w := hostReq(e, http.MethodPost, "/titolo/movie/192/richiedi", c.host, map[string]string{"Origin": c.origin})
		if w.Code != c.want {
			t.Errorf("Host %s, Origin %s: status %d, want %d", c.host, c.origin, w.Code, c.want)
		}
		deleteAllRequests(t, e)
	}
}

func deleteAllRequests(t *testing.T, e *env) {
	t.Helper()
	rs, err := e.st.Requests(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if err := e.st.DeleteRequest(context.Background(), r.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// Guard puts the same check in front of a handler of the server that is not
// the interface's (/healthz).
func TestGuardOfAnotherHandler(t *testing.T) {
	e := newEnv(t)
	h := e.srv.Guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for host, want := range map[string]int{"evil.example:8787": http.StatusMisdirectedRequest, "127.0.0.1:8787": http.StatusNoContent, "arr.lan": http.StatusNoContent} {
		r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Host %s: status %d, want %d", host, w.Code, want)
		}
	}
}
