package indexer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SourceTimeout is how long FetchSource waits for a .torrent URL.
const SourceTimeout = 30 * time.Second

// SourceOptions say how FetchSource reaches a .torrent address.
type SourceOptions struct {
	// Prowlarr is PROWLARR_URL: its host and port are the only ones on the
	// machine itself (loopback or the addresses of its interfaces) or
	// link-local that may be fetched.
	Prowlarr string
	// Services are QBT_URL and FLARESOLVERR_URL (empty ones are skipped):
	// their host and port are never fetched, Prowlarr's address or not.
	// qBittorrent lets the app in without a password and lives in another
	// container, which is not an address of the machine.
	Services []string
	// Transport replaces the one that refuses those addresses; for tests.
	Transport http.RoundTripper
	// Interfaces lists the addresses of the machine's interfaces;
	// net.InterfaceAddrs when nil. For tests.
	Interfaces func() ([]net.Addr, error)
}

// errNotFetched is the one error of an address that gave no .torrent: the
// same whatever went wrong (refused, unreachable, not found, a page...), so
// that the form cannot be used to probe the network.
var errNotFetched = errors.New("da quell'indirizzo non si è potuto scaricare un file .torrent")

// errLocalAddress is an address on the machine itself or link-local.
var errLocalAddress = errors.New("address on the machine itself or link-local")

// localAddress reports whether ip is one the server must not fetch from on
// someone's word: loopback, link-local (169.254/16, fe80::/10, the cloud
// metadata services among them), unspecified or multicast. The private
// networks (10/8, 192.168/16...) are allowed: indexers live there.
func localAddress(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// ownAddresses are the addresses of the machine's own interfaces: its LAN
// address, the bridge of its containers... Services there (qBittorrent may
// let in the app's own address without a password) are as near as loopback.
func (o SourceOptions) ownAddresses() ([]net.IP, error) {
	list := o.Interfaces
	if list == nil {
		list = net.InterfaceAddrs
	}
	addrs, err := list()
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	for _, a := range addrs {
		switch v := a.(type) {
		case *net.IPNet:
			ips = append(ips, v.IP)
		case *net.IPAddr:
			ips = append(ips, v.IP)
		}
	}
	return ips, nil
}

// refused reports whether the server must not connect to ip: an address on
// the machine itself (local or one of own) unless it is Prowlarr's (trusted).
// The rest of the LAN is allowed: indexers live there.
func refused(ip net.IP, own []net.IP, trusted bool) bool {
	if trusted {
		return false
	}
	return localAddress(ip) || slices.ContainsFunc(own, ip.Equal)
}

// hostPort is the host and port of an address, the port made explicit.
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// TorrentFile is a file listed in a .torrent.
type TorrentFile struct {
	Path string // relative to the torrent's folder, "/" separated; for a single-file torrent its name
	Size int64
}

// TorrentInfo is what a .torrent says about its content.
type TorrentInfo struct {
	Name  string
	Files []TorrentFile
}

// ReadTorrent reads the name and the files of a .torrent file.
func ReadTorrent(torrent []byte) (TorrentInfo, error) {
	v, _, err := bdecode(torrent, 0, 0)
	if err != nil {
		return TorrentInfo{}, err
	}
	top, _ := v.(map[string]any)
	info, _ := top["info"].(map[string]any)
	if info == nil {
		return TorrentInfo{}, errors.New("torrent has no info dictionary")
	}
	name, _ := info["name"].(string)
	out := TorrentInfo{Name: name}
	if list, ok := info["files"].([]any); ok {
		for _, f := range list {
			fm, _ := f.(map[string]any)
			size, _ := fm["length"].(int64)
			parts, _ := fm["path"].([]any)
			var path []string
			for _, p := range parts {
				if s, ok := p.(string); ok {
					path = append(path, s)
				}
			}
			if len(path) == 0 {
				continue
			}
			out.Files = append(out.Files, TorrentFile{Path: name + "/" + strings.Join(path, "/"), Size: size})
		}
		return out, nil
	}
	if size, ok := info["length"].(int64); ok {
		out.Files = []TorrentFile{{Path: name, Size: size}}
	}
	return out, nil
}

// bdecode decodes the bencoded value at pos: integers as int64, strings as
// string, lists as []any and dictionaries as map[string]any.
func bdecode(b []byte, pos, depth int) (any, int, error) {
	if pos >= len(b) {
		return nil, 0, errors.New("bencode: unexpected end")
	}
	if depth > maxBencodeDepth {
		return nil, 0, errors.New("bencode: nested too deep")
	}
	switch c := b[pos]; {
	case c == 'i':
		end := pos + 1
		for end < len(b) && b[end] != 'e' {
			end++
		}
		if end >= len(b) {
			return nil, 0, errors.New("bencode: unterminated integer")
		}
		var n int64
		if _, err := fmt.Sscanf(string(b[pos+1:end]), "%d", &n); err != nil {
			return nil, 0, fmt.Errorf("bencode: bad integer at offset %d", pos)
		}
		return n, end + 1, nil
	case c == 'l':
		list := []any{}
		pos++
		for pos < len(b) && b[pos] != 'e' {
			v, next, err := bdecode(b, pos, depth+1)
			if err != nil {
				return nil, 0, err
			}
			list, pos = append(list, v), next
		}
		if pos >= len(b) {
			return nil, 0, errors.New("bencode: unterminated list")
		}
		return list, pos + 1, nil
	case c == 'd':
		dict := map[string]any{}
		pos++
		for pos < len(b) && b[pos] != 'e' {
			key, next, err := bencodeString(b, pos)
			if err != nil {
				return nil, 0, err
			}
			v, next, err := bdecode(b, next, depth+1)
			if err != nil {
				return nil, 0, err
			}
			dict[string(key)], pos = v, next
		}
		if pos >= len(b) {
			return nil, 0, errors.New("bencode: unterminated dictionary")
		}
		return dict, pos + 1, nil
	case c >= '0' && c <= '9':
		s, end, err := bencodeString(b, pos)
		return string(s), end, err
	}
	return nil, 0, fmt.Errorf("bencode: unexpected byte %q at offset %d", b[pos], pos)
}

// MagnetName returns the display name (dn) of a magnet link, empty when it
// has none.
func MagnetName(magnet string) string {
	u, err := url.Parse(magnet)
	if err != nil || u.Scheme != "magnet" {
		return ""
	}
	return u.Query().Get("dn")
}

// FetchSource reads a torrent given by the user: a magnet link, the path of a
// .torrent file, or an http(s) URL of one. The URL is fetched by the server,
// so: at most SourceTimeout and maxTorrentSize; redirects only on the same
// host (to a magnet link too); never an address on the machine itself
// (loopback, its interfaces) or link-local, but Prowlarr's; never
// qBittorrent or FlareSolverr (Services); one error for whatever went wrong,
// without the URL (it may carry a passkey).
func FetchSource(ctx context.Context, opts SourceOptions, source string) (Payload, error) {
	source = strings.TrimSpace(source)
	switch {
	case source == "":
		return Payload{}, errors.New("nessun magnet, file o URL indicato")
	case strings.HasPrefix(source, "magnet:"):
		if _, err := MagnetInfoHash(source); err != nil {
			return Payload{}, fmt.Errorf("magnet non valido: %w", err)
		}
		return Payload{Magnet: source}, nil
	case strings.HasPrefix(source, "http://"), strings.HasPrefix(source, "https://"):
		return fetchURL(ctx, opts, source)
	}
	st, err := os.Stat(source)
	if err != nil {
		return Payload{}, fmt.Errorf("non è un magnet, un URL né un file leggibile: %w", err)
	}
	if st.IsDir() || st.Size() > maxTorrentSize {
		return Payload{}, fmt.Errorf("%s: non è un file .torrent (cartella o troppo grande)", source)
	}
	body, err := os.ReadFile(source)
	if err != nil {
		return Payload{}, fmt.Errorf("leggere %s: %w", source, err)
	}
	if !isTorrentFile(body) {
		return Payload{}, fmt.Errorf("%s: non è un file .torrent", source)
	}
	return Payload{Torrent: body}, nil
}

func fetchURL(ctx context.Context, opts SourceOptions, link string) (Payload, error) {
	u, err := url.Parse(link)
	if err != nil || u.Host == "" {
		return Payload{}, errors.New("URL non valido")
	}
	// Redirects stay on the host, so the services and the exception for
	// Prowlarr are decided once, on the address given.
	if isServiceURL(u, opts.Services) {
		return Payload{}, errNotFetched
	}
	svcs := serviceAddresses(opts.Services)
	trusted := false
	if p, err := url.Parse(opts.Prowlarr); err == nil && p.Host != "" {
		trusted = hostPort(p) == hostPort(u)
	}
	tr := opts.Transport
	if tr == nil {
		// The addresses of the machine; if they cannot be read, only
		// Prowlarr's address is fetched.
		own, ownErr := opts.ownAddresses()
		dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			// The address really connected, after the name was resolved.
			host, _, err := net.SplitHostPort(address)
			if ip := net.ParseIP(host); err != nil || ip == nil || refused(ip, own, trusted) || (ownErr != nil && !trusted) || isService(address, svcs) {
				return errLocalAddress
			}
			return nil
		}}
		tr = &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second, MaxResponseHeaderBytes: 64 << 10}
	}
	c := http.Client{Timeout: SourceTimeout, Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if err := checkRedirect(req, via); err != nil {
			return err
		}
		if hostPort(req.URL) != hostPort(via[0].URL) {
			return errors.New("redirect to another host")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return Payload{}, errors.New("URL non valido")
	}
	resp, err := c.Do(req)
	if err != nil {
		return Payload{}, errNotFetched
	}
	defer resp.Body.Close()
	if loc := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 && strings.HasPrefix(loc, "magnet:") {
		if _, err := MagnetInfoHash(loc); err != nil {
			return Payload{}, fmt.Errorf("magnet non valido: %w", err)
		}
		return Payload{Magnet: loc}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Payload{}, errNotFetched
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTorrentSize+1))
	if err != nil || len(body) > maxTorrentSize || !isTorrentFile(body) {
		return Payload{}, errNotFetched
	}
	return Payload{Torrent: body}, nil
}

// serviceAddresses are the addresses of the services written as an IP, to
// check the address really connected: another name for it is refused too.
func serviceAddresses(urls []string) []net.TCPAddr {
	var out []net.TCPAddr
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		host, port, _ := net.SplitHostPort(hostPort(u))
		ip := net.ParseIP(host)
		n, err := strconv.Atoi(port)
		if ip != nil && err == nil {
			out = append(out, net.TCPAddr{IP: ip, Port: n})
		}
	}
	return out
}

// isService reports whether address (ip:port) is one of svcs.
func isService(address string, svcs []net.TCPAddr) bool {
	host, port, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	n, perr := strconv.Atoi(port)
	if err != nil || ip == nil || perr != nil {
		return false
	}
	return slices.ContainsFunc(svcs, func(a net.TCPAddr) bool { return a.Port == n && a.IP.Equal(ip) })
}

// isServiceURL reports whether u has the host and port of one of urls.
func isServiceURL(u *url.URL, urls []string) bool {
	return slices.ContainsFunc(urls, func(raw string) bool {
		s, err := url.Parse(raw)
		return err == nil && s.Host != "" && hostPort(s) == hostPort(u)
	})
}
