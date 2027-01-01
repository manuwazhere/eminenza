package cardigann

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// Secret says whether a setting is a secret: a password, or a text whose
// name is in indexer.SecretNames (the settings of type text that are keys or
// cookies, messages 473 and 475; the same list names the keys of a link).
func (s Setting) Secret() bool {
	return s.Type == "password" || (s.Type == "text" && slices.Contains(indexer.SecretNames, strings.ToLower(s.Name)))
}

// Credentials tells whether the definition is given something of the user: a
// login, or a secret among its settings.
func (d *Definition) Credentials() bool {
	return d.Login != nil || slices.ContainsFunc(d.Settings, Setting.Secret)
}

// Hosts are the hosts a definition can send requests to, with base as the
// domain chosen ("" is the first link) and these settings: the domains, and
// the addresses written whole in the paths of the search, of the login, of
// its test and of the request before a download. The only place where they
// are worked out (message 516): what the engine lets through, what the page
// shows before a confirmation and what an update is compared by. An address
// that only an answer or the words searched would give is not here, and the
// engine refuses it.
func (d *Definition) Hosts(base string, settings map[string]string) []string {
	return d.hostsOf(base, settings, false)
}

// HTTPSHosts are those of Hosts that the definition has in https, whatever
// else it has there.
func (d *Definition) HTTPSHosts(base string, settings map[string]string) []string {
	return d.hostsOf(base, settings, true)
}

func (d *Definition) hostsOf(base string, settings map[string]string, https bool) []string {
	var out []string
	add := func(raw string) {
		if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Host != "" && (!https || u.Scheme == "https") {
			if h := strings.ToLower(u.Host); !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	if base == "" && len(d.Links) > 0 {
		base = d.Links[0]
	}
	add(base)
	for _, l := range d.Links {
		add(l)
	}
	for _, l := range d.LegacyLinks {
		add(l)
	}
	var paths []string
	for _, p := range d.Search.Paths {
		paths = append(paths, p.Path)
	}
	if l := d.Login; l != nil {
		paths = append(paths, l.Path, l.Submitpath)
		if l.Test != nil {
			paths = append(paths, l.Test.Path)
		}
	}
	if d.Download != nil && d.Download.Before != nil {
		paths = append(paths, d.Download.Before.Path)
	}
	config := d.config(settings)
	if _, ok := config["sitelink"]; !ok {
		config["sitelink"] = base
	}
	for _, p := range paths {
		for _, kw := range []string{"", "x"} {
			v := vars{Config: config, Query: map[string]string{"Keywords": kw}, Result: map[string]string{}, Keywords: kw}
			if r, err := renderText(p, v, url.QueryEscape, time.Now().Year()); err == nil {
				add(r)
			}
		}
	}
	return out
}

// ErrPrivateAddress is a request of a definition to the local network.
var ErrPrivateAddress = errors.New("indirizzo della rete locale: una definizione del catalogo non può usarlo")

var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // shared address space (a VPN between the machines of the user)
}

// public tells whether an address is of the Internet: not private, not of
// the machine, not of its link.
func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if nat64 := netip.MustParsePrefix("64:ff9b::/96"); nat64.Contains(ip) {
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte(b[12:]))
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// addrOf is host:port of an address.
func addrOf(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func privateAddrs(links []string) []string {
	var out []string
	for _, l := range links {
		if u, err := url.Parse(l); err == nil && u.Host != "" {
			out = append(out, addrOf(u))
		}
	}
	return out
}

// guardedTransport connects only to addresses of the Internet, looked at
// when the connection is made (after the name is resolved, at a redirect
// too), and to the host and port of private. A proxy of the environment is
// reached wherever it is: it is the user's.
func guardedTransport(private []string) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	allowed := privateAddrs(private)
	var proxies sync.Map
	if proxy := tr.Proxy; proxy != nil {
		tr.Proxy = func(r *http.Request) (*url.URL, error) {
			u, err := proxy(r)
			if u != nil {
				proxies.Store(addrOf(u), true)
			}
			return u, err
		}
	}
	free := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	guarded := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("address %q: %w", address, err)
		}
		if !public(ap.Addr()) {
			return ErrPrivateAddress
		}
		return nil
	}}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, proxy := proxies.Load(addr); proxy || slices.Contains(allowed, strings.ToLower(addr)) {
			return free.DialContext(ctx, network, addr)
		}
		return guarded.DialContext(ctx, network, addr)
	}
	return tr
}

// CheckPublic is the same rule for a page another process gets (the solver):
// the name is resolved here, and every address of it must be of the Internet.
func CheckPublic(ctx context.Context, u *url.URL, private []string) error {
	if slices.Contains(privateAddrs(private), addrOf(u)) {
		return nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return fmt.Errorf("name %s: %w", u.Hostname(), err)
	}
	for _, ip := range ips {
		if !public(ip) {
			return ErrPrivateAddress
		}
	}
	return nil
}
