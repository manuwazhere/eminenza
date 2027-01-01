package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// trailerHost is the only site the pages may frame: the player of the
// trailer, which is not loaded until the person presses play.
const trailerHost = "https://www.youtube-nocookie.com"

// secure sets the headers that keep the pages to themselves: only the files
// of the app and the images of TMDB load, nothing is framed, no script runs
// but ours.
func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' https://image.tmdb.org data:; script-src 'self'; style-src 'self'; "+
			"frame-src "+trailerHost+"; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// hosts is where the app answers: the names a page may be served at. There
// is no login, so a page of another site whose name is made to resolve to the
// app (DNS rebinding) must not be able to read or change anything: its
// requests carry its own name in Host, and are refused.
//
// The app answers, with no configuration, at any IP address, at localhost
// and at the name of the machine; other names (a domain behind a reverse
// proxy, a name in the local DNS) are listed in ALLOWED_HOSTS, alone for
// every port or as host:port for one. X-Forwarded-Host is never believed.
type hosts struct {
	machine string          // os.Hostname, lowercased; "" when unknown
	names   map[string]bool // listed with no port
	ports   map[string]bool // listed as host:port
}

func newHosts(allowed []string, machine string) hosts {
	h := hosts{machine: canonicalHost(machine), names: map[string]bool{}, ports: map[string]bool{}}
	for _, a := range allowed {
		host, port := splitHostPort(a)
		if port == "" {
			h.names[host] = true
		} else {
			h.ports[net.JoinHostPort(host, port)] = true
		}
	}
	return h
}

// splitHostPort splits the value of a Host header, or an entry of
// ALLOWED_HOSTS, into the canonical host and the port ("" when there is
// none).
func splitHostPort(hostport string) (host, port string) {
	host = hostport
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		host, port = h, p
	}
	return canonicalHost(host), port
}

// canonicalHost lowercases a name and drops the brackets of an IPv6 address
// and the final dot of a fully qualified name.
func canonicalHost(h string) string {
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

// own reports whether host is one of the app's own addresses: an IP, localhost
// or the name of the machine (the long or the short form).
func (h hosts) own(host string) bool {
	if host == "localhost" || net.ParseIP(host) != nil {
		return true
	}
	if h.machine == "" {
		return false
	}
	short, _, _ := strings.Cut(h.machine, ".")
	return host == h.machine || host == short
}

// listed reports whether host:port is in ALLOWED_HOSTS. A Host with no port
// is the default one of http or https: either matches.
func (h hosts) listed(host, port string) bool {
	if h.names[host] {
		return true
	}
	if port == "" {
		return h.ports[net.JoinHostPort(host, "80")] || h.ports[net.JoinHostPort(host, "443")]
	}
	return h.ports[net.JoinHostPort(host, port)]
}

// allowed reports whether a Host header names the app.
func (h hosts) allowed(hostport string) bool {
	host, port := splitHostPort(hostport)
	return host != "" && (h.own(host) || h.listed(host, port))
}

// guard refuses with 421 every request, of any method, whose Host is not one
// of the app's names.
func (h hosts) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.allowed(r.Host) {
			http.Error(w, "Indirizzo non riconosciuto: se arrivi da un nome di dominio, aggiungilo ad ALLOWED_HOSTS.", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin refuses the requests that change something (anything but GET,
// HEAD and OPTIONS) when they come from another site: a page on the internet
// must not be able to make the browser of someone on the network post to the
// app. Without Origin, a browser says what it is doing in Sec-Fetch-Site; a
// request with neither is not a browser form and is let in.
func (h hosts) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !h.originAllowed(r) {
			http.Error(w, "Richiesta rifiutata: arriva da un altro sito.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// originAllowed checks the Origin against the list, not against Host. An
// Origin is good when it is the very address the page is served at, port
// included, and that address is one of the app's own or a listed name: another
// service on the same IP or name (the WebUI of qBittorrent) is another site.
// A listed name is also good whatever the Host (a reverse proxy may pass its
// own or the IP) at the port it is listed with or, listed with no port, at the
// default port of its scheme. Default ports are made explicit on both sides:
// a browser does not write them.
func (h hosts) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "same-origin", "none":
			return true
		}
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false // "null" and the like
	}
	def := "80"
	if u.Scheme == "https" {
		def = "443"
	}
	oHost, oPort := canonicalHost(u.Hostname()), u.Port()
	if oPort == "" {
		oPort = def
	}
	if h.ports[net.JoinHostPort(oHost, oPort)] || (h.names[oHost] && oPort == def) {
		return true
	}
	if !h.own(oHost) && !h.names[oHost] {
		return false
	}
	host, port := splitHostPort(r.Host)
	if port == "" {
		port = def
	}
	return host == oHost && port == oPort
}
