package integrated

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

const (
	listPage   = `<html><body><ul class="lista"><li><a class="nome" href="/t/1">Il Film 2024 1080p WEB-DL ITA</a> <span class="dim">2.1 GB</span> <span class="semi">40</span> <span class="peer">3</span></li></ul></body></html>`
	detailPage = `<html><body><a href="magnet:?xt=urn:btih:00112233445566778899aabbccddeeff00112233&dn=x">magnet</a></body></html>`
)

// site is the made-up tracker. With clearance set, a request without the
// cookie cf_clearance of that value gets a challenge; delay slows every
// answer.
type site struct {
	srv       *httptest.Server
	hits      atomic.Int32
	mu        sync.Mutex
	clearance string
	delay     time.Duration
}

func newSite(t *testing.T) *site {
	s := &site{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		want, delay := s.clearance, s.delay
		s.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if c, err := r.Cookie("cf_clearance"); want != "" && (err != nil || c.Value != want) {
			w.Header().Set("Server", "cloudflare")
			w.Header().Set("Cf-Mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`<html><head><title>Just a moment...</title></head></html>`))
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/cerca/"):
			w.Write([]byte(listPage))
		case r.URL.Path == "/t/1":
			w.Write([]byte(detailPage))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *site) set(clearance string, delay time.Duration) {
	s.mu.Lock()
	s.clearance, s.delay = clearance, delay
	s.mu.Unlock()
}

// solverFor is a fake FlareSolverr that passes the challenges of s: it
// answers with the page and the cookie s wants at that moment.
func solverFor(t *testing.T, s *site, calls *atomic.Int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct{ URL string }
		json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		c := s.clearance
		s.mu.Unlock()
		page := listPage
		if strings.HasSuffix(req.URL, "/t/1") {
			page = detailPage
		}
		json.NewEncoder(w).Encode(map[string]any{"status": "ok", "solution": map[string]any{
			"url": req.URL, "status": 200, "response": page, "userAgent": "UA finto",
			"cookies": []map[string]any{{"name": "cf_clearance", "value": c}},
		}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func openStore(t *testing.T) *store.Store {
	AllowLocalSites(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func definition(t *testing.T) []byte {
	b, err := os.ReadFile("testdata/finto.yml")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// add puts the made-up tracker in the table, at the address of s.
func add(t *testing.T, st *store.Store, s *site, defID string, def []byte, mod func(*store.Indexer)) int64 {
	ix := store.Indexer{DefID: defID, Origin: "catalog", Schema: 11, DefSHA: catalog.BlobSHA(def), DefYAML: def, Name: "Tracker " + defID, BaseURL: s.srv.URL, Enabled: true}
	if mod != nil {
		mod(&ix)
	}
	id, err := st.AddIndexer(context.Background(), ix)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

var film = indexer.Query{Titles: []string{"Il Film"}, Year: 2024}

func TestSearchAndDownload(t *testing.T) {
	st, s := openStore(t), newSite(t)
	id := add(t, st, s, "finto", definition(t), nil)
	set := New(Options{Store: st, Suffix: indexer.EmbeddedSuffix, Trackers: []string{"udp://tracker.finto.example:1/announce"}})
	var each []indexer.Status
	asked := 0
	rels, sts, err := set.SearchEach(indexer.WithAsked(context.Background(), func(n int) { asked = n }), film, func(rs []indexer.Release, st indexer.Status) { each = append(each, st) })
	if asked != len(sts) || asked == 0 {
		t.Errorf("asks %d indexers, %d answered or failed", asked, len(sts))
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 1 || rels[0].Indexer != "Tracker finto · integrato" || rels[0].Title != "Il Film 2024 1080p WEB-DL ITA" || rels[0].Seeders != 40 {
		t.Fatalf("releases %+v", rels)
	}
	if len(sts) != 1 || !sts[0].OK() || sts[0].Done != sts[0].Planned || sts[0].Queries[0].Params != `q="Il Film 2024"` || len(each) != 1 {
		t.Errorf("statuses %+v, each %d", sts, len(each))
	}
	ix, _ := st.FindIndexer(context.Background(), "finto")
	if ix.ID != id || ix.LastAt.IsZero() || !ix.LastOK || ix.LastCount != 1 || ix.LastError != "" {
		t.Errorf("last search not recorded: at %v ok %v count %d error %q", ix.LastAt, ix.LastOK, ix.LastCount, ix.LastError)
	}
	pl, err := set.Download(context.Background(), rels[0])
	if err != nil || !strings.HasPrefix(pl.Magnet, "magnet:?xt=urn:btih:0011") {
		t.Errorf("download: %+v %v", pl, err)
	}
}

// The timeout of an indexer is its own when set, INDEXER_TIMEOUT otherwise.
func TestTimeoutOfEachIndexer(t *testing.T) {
	st, s := openStore(t), newSite(t)
	s.set("", 1500*time.Millisecond)
	id := add(t, st, s, "finto", definition(t), nil)
	set := New(Options{Store: st, Timeout: time.Second})
	_, sts, err := set.Search(context.Background(), film)
	if err != nil {
		t.Fatal(err)
	}
	if sts[0].Timeout != time.Second || sts[0].SearchTimedOut || sts[0].OK() {
		t.Errorf("with INDEXER_TIMEOUT 1s: %+v", sts[0])
	}
	if ix, _ := st.FindIndexer(context.Background(), "finto"); ix.LastOK || !strings.Contains(ix.LastError, "1s") {
		t.Errorf("timeout not recorded: ok %v error %q", ix.LastOK, ix.LastError)
	}
	if err := st.SetIndexerTimeout(context.Background(), id, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	rels, sts, err := set.Search(context.Background(), film)
	if err != nil || len(rels) != 1 || !sts[0].OK() {
		t.Errorf("with its own 5s: %d releases, %+v, %v", len(rels), sts, err)
	}
}

// The cookies of a solution are kept in the table and go on the requests
// of the next process; a challenge that comes back is solved again.
func TestCookiesAreReusedAndAChallengeComesBack(t *testing.T) {
	st, s := openStore(t), newSite(t)
	s.set("primo", 0)
	var calls atomic.Int32
	fsr := solverFor(t, s, &calls)
	id := add(t, st, s, "finto", definition(t), nil)
	opts := Options{Store: st, SolverURL: fsr.URL}
	rels, _, err := New(opts).Search(context.Background(), film)
	if err != nil || len(rels) != 1 || calls.Load() != 1 {
		t.Fatalf("first search: %d releases, %d solver calls, %v", len(rels), calls.Load(), err)
	}
	cs, _ := st.IndexerCookies(context.Background(), id)
	host := strings.TrimPrefix(s.srv.URL, "http://")
	if c := cs[host]; len(c.Cookies) != 1 || c.Cookies[0].Value != "primo" || c.UserAgent != "UA finto" {
		t.Fatalf("cookies kept: %+v", cs)
	}
	// Another process: the cookie of the table, no solver.
	rels, _, err = New(opts).Search(context.Background(), film)
	if err != nil || len(rels) != 1 || calls.Load() != 1 {
		t.Errorf("second process: %d releases, %d solver calls, %v", len(rels), calls.Load(), err)
	}
	// The site wants another cookie: challenge, solved again, the new one kept.
	s.set("secondo", 0)
	rels, sts, err := New(opts).Search(context.Background(), film)
	if err != nil || len(rels) != 1 || calls.Load() != 2 || !sts[0].OK() {
		t.Errorf("challenge back: %d releases, %d solver calls, %+v, %v", len(rels), calls.Load(), sts, err)
	}
	if cs, _ = st.IndexerCookies(context.Background(), id); cs[host].Cookies[0].Value != "secondo" {
		t.Errorf("cookie after the second solution: %+v", cs)
	}
	// solver=never: the challenge is an error, the solver is not called.
	s.set("terzo", 0)
	st.SetIndexerSolver(context.Background(), id, store.SolverNever)
	_, sts, _ = New(opts).Search(context.Background(), film)
	if calls.Load() != 2 || len(sts[0].Errors) == 0 || !strings.Contains(sts[0].Errors[0].Error(), "challenge") {
		t.Errorf("solver never: %d calls, %+v", calls.Load(), sts)
	}
}

// A disabled indexer is not searched; with none enabled the search fails.
func TestDisabledIndexer(t *testing.T) {
	st, s := openStore(t), newSite(t)
	id := add(t, st, s, "finto", definition(t), func(ix *store.Indexer) { ix.Enabled = false })
	if _, _, err := New(Options{Store: st}).Search(context.Background(), film); !errors.Is(err, ErrNoIndexers) {
		t.Errorf("only a disabled one: %v", err)
	}
	if s.hits.Load() != 0 {
		t.Errorf("%d requests to a disabled indexer", s.hits.Load())
	}
	// -only searches it anyway (the test search of the command line).
	if rels, _, err := New(Options{Store: st, Only: id}).Search(context.Background(), film); err != nil || len(rels) != 1 {
		t.Errorf("only: %d releases, %v", len(rels), err)
	}
}

// A def_yaml that does not read any more is an error of that indexer; the
// others search.
func TestDefinitionThatDoesNotReadAnyMore(t *testing.T) {
	st, s := openStore(t), newSite(t)
	add(t, st, s, "finto", definition(t), nil)
	add(t, st, s, "rotto", []byte("id: [rotto\n"), nil)
	rels, sts, err := New(Options{Store: st}).Search(context.Background(), film)
	if err != nil || len(rels) != 1 || len(sts) != 2 {
		t.Fatalf("%d releases, %+v, %v", len(rels), sts, err)
	}
	if sts[1].Indexer != "Tracker rotto" || len(sts[1].Errors) != 1 || !strings.Contains(sts[1].Errors[0].Error(), "non più leggibile") {
		t.Errorf("status of the broken one: %+v", sts[1])
	}
	if ix, _ := st.FindIndexer(context.Background(), "rotto"); ix.LastOK || !strings.Contains(ix.LastError, "non più leggibile") {
		t.Errorf("broken one recorded as ok %v error %q", ix.LastOK, ix.LastError)
	}
}
