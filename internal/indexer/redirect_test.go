package indexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// otherHost records the headers of the requests it gets: it stands for a
// tracker, or any site a redirect leads to.
type otherHost struct {
	mu      sync.Mutex
	headers []http.Header
	body    string
}

func (o *otherHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	o.headers = append(o.headers, r.Header.Clone())
	o.mu.Unlock()
	w.Write([]byte(o.body))
}

// leaks returns the headers that carry a secret (or the address of the page
// before, which carries it in its query).
func (o *otherHost) leaks(t *testing.T, secrets ...string) []string {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.headers) == 0 {
		t.Fatal("the redirect was not followed")
	}
	var out []string
	for _, h := range o.headers {
		for name, values := range h {
			for _, v := range values {
				bad := name == "Referer" || name == "Cookie" || name == "Authorization" || name == "X-Api-Key"
				for _, s := range secrets {
					bad = bad || strings.Contains(v, s)
				}
				if bad {
					out = append(out, name+": "+v)
				}
			}
		}
	}
	return out
}

// redirector sends every request to target, keeping the path.
func redirector(target string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusFound)
	})
}

// Prowlarr may answer a download with a redirect to the tracker (the
// "Redirect" option of an indexer): the tracker gets the request, but not the
// API key, which the client would put in Referer (the previous address, with
// its query).
func TestDownloadRedirectCarriesNoKey(t *testing.T) {
	tracker := &otherHost{body: singleFile}
	b := httptest.NewServer(tracker)
	defer b.Close()
	a := httptest.NewServer(redirector(b.URL))
	defer a.Close()
	p, err := NewProwlarr(ProwlarrOptions{URL: a.URL, APIKey: apiKey, Prefer: PreferTorrent})
	if err != nil {
		t.Fatal(err)
	}
	pl, err := p.Download(context.Background(), Release{Title: "x", DownloadURL: a.URL + "/1/download?link=abc"})
	if err != nil || string(pl.Torrent) != singleFile {
		t.Fatalf("payload = %+v, %v", pl, err)
	}
	if l := tracker.leaks(t, apiKey); len(l) > 0 {
		t.Errorf("the tracker got %v", l)
	}
}

// The API calls send the key in X-Api-Key: a header of ours, which the
// client copies on a redirect even to another host.
func TestAPIRedirectCarriesNoKeyHeader(t *testing.T) {
	other := &otherHost{body: "[]"}
	b := httptest.NewServer(other)
	defer b.Close()
	a := httptest.NewServer(redirector(b.URL))
	defer a.Close()
	p, err := NewProwlarr(ProwlarrOptions{URL: a.URL, APIKey: apiKey})
	if err != nil {
		t.Fatal(err)
	}
	p.Indexers(context.Background())
	if l := other.leaks(t, apiKey); len(l) > 0 {
		t.Errorf("the other host got %v", l)
	}
}

// A .torrent address pasted by hand often holds a passkey: it is fetched
// from its own host only, a redirect elsewhere is refused (and carries
// nothing anyway).
func TestFetchSourceRedirectCarriesNoPasskey(t *testing.T) {
	tracker := &otherHost{body: singleFile}
	b := httptest.NewServer(tracker)
	defer b.Close()
	a := httptest.NewServer(redirector(b.URL))
	defer a.Close()
	if _, err := FetchSource(context.Background(), SourceOptions{Prowlarr: a.URL}, a.URL+"/get.torrent?passkey=SECRETPASS"); err == nil {
		t.Error("a redirect to another host was followed")
	}
	if len(tracker.headers) != 0 {
		t.Errorf("the other host got %d requests", len(tracker.headers))
	}
}
