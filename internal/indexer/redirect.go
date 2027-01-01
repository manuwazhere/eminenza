package indexer

import (
	"errors"
	"net/http"
	"strings"
)

// maxRedirects is how many redirects a request follows at most.
const maxRedirects = 5

// checkRedirect is the redirect policy of every request to Prowlarr, to an
// indexer or to a .torrent address. A redirect to a magnet link stops there
// (the caller reads it from Location). No request carries a Referer: the
// client would put there the address before, with its query, where the API
// key of Prowlarr and the passkeys of the trackers are. A request to another
// host than the first one carries no credentials: cookies, Authorization and
// X-Api-Key (a header of ours, which the client would copy).
func checkRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return http.ErrUseLastResponse
	}
	if len(via) >= maxRedirects {
		return errors.New("too many redirects")
	}
	req.Header.Del("Referer")
	if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		for _, h := range []string{"Authorization", "Proxy-Authorization", "Cookie", "X-Api-Key"} {
			req.Header.Del(h)
		}
	}
	return nil
}
