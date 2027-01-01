package indexer

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The origin of a torrent added by hand (message 485, A): the hosts it
// names, compared with the domains of the indexers. Only hosts leave here:
// never an address whole, which may carry a passkey.

// TorrentHosts are the hosts a .torrent names: of its trackers (announce
// and announce-list), of the addresses in its comment, and of its source
// (info.source) when that is an address or a host. Each once, in order.
func TorrentHosts(torrent []byte) ([]string, error) {
	v, _, err := bdecode(torrent, 0, 0)
	if err != nil {
		return nil, err
	}
	top, _ := v.(map[string]any)
	var hosts []string
	add := func(h string) {
		if h != "" && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	if s, ok := top["announce"].(string); ok {
		add(Host(s))
	}
	if tiers, ok := top["announce-list"].([]any); ok {
		for _, tier := range tiers {
			list, _ := tier.([]any)
			for _, t := range list {
				if s, ok := t.(string); ok {
					add(Host(s))
				}
			}
		}
	}
	if s, ok := top["comment"].(string); ok {
		for _, h := range TextHosts(s) {
			add(h)
		}
	}
	if info, ok := top["info"].(map[string]any); ok {
		if s, ok := info["source"].(string); ok {
			for _, h := range TextHosts(s) {
				add(h)
			}
		}
	}
	return hosts, nil
}

// MagnetHosts are the hosts of the trackers of a magnet (tr=).
func MagnetHosts(magnet string) []string {
	u, err := url.Parse(magnet)
	if err != nil || u.Scheme != "magnet" {
		return nil
	}
	var hosts []string
	for _, tr := range u.Query()["tr"] {
		if h := Host(tr); h != "" && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// hostWord is a host written in a text: an address, or a bare name with a
// dot and a top-level domain of letters («[isoladoro.example] IsolaDoro»).
var hostWord = regexp.MustCompile(`(?i)\b(?:[a-z][a-z0-9+.-]*://)?(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}(?::\d+)?(?:/\S*)?`)

// TextHosts are the hosts written in a text (the comment or the source of
// a torrent): every address and every bare host in it.
func TextHosts(s string) []string {
	var hosts []string
	for _, w := range hostWord.FindAllString(s, -1) {
		if h := Host(w); h != "" && !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// Host is the host of an address, or of a bare host: lower case, without
// the port, the path and a leading «www.»; "" when there is none.
func Host(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return strings.TrimPrefix(h, "www.")
}
