package indexer

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func basicCaps(t *testing.T, feeds map[string]string) *fakeProwlarr {
	return &fakeProwlarr{t: t, caps: map[string]string{"1": "caps_basic.xml", "2": "caps_basic.xml"}, feeds: feeds}
}

// searchOne runs one text search on indexer 1 and returns what it found by
// title, with the status.
func searchOne(t *testing.T, feed string) (map[string]Release, Status) {
	t.Helper()
	f := basicCaps(t, map[string]string{"1": feed})
	p := newClient(t, f, 1)
	rs, sts, err := p.Search(context.Background(), Query{Titles: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	byTitle := map[string]Release{}
	for _, r := range rs {
		byTitle[r.Title] = r
	}
	return byTitle, sts[0]
}

func val(p *int) string {
	if p == nil {
		return "nil"
	}
	return strconv.Itoa(*p)
}

func TestGrabsAndLeechersRead(t *testing.T) {
	rs, st := searchOne(t, "search_attrs.xml")
	if len(rs) != 3 {
		t.Fatalf("releases = %d, want 3", len(rs))
	}
	one := rs["Film.Uno.2001.iTA.1080p.WEB-DL-GRP"]
	if one.Grabs == nil || *one.Grabs != 12 || one.Leechers == nil || *one.Leechers != 2 {
		t.Errorf("one: grabs %s leechers %s, want 12 and 2", val(one.Grabs), val(one.Leechers))
	}
	if one.Seeders != 5 || one.Peers != 9 {
		t.Errorf("one: seeders %d peers %d, want 5 and 9 (unchanged)", one.Seeders, one.Peers)
	}
	// A real zero is not "not given".
	two := rs["Film.Due.2002.iTA.1080p.WEB-DL-GRP"]
	if two.Grabs == nil || *two.Grabs != 0 || two.Leechers == nil || *two.Leechers != 0 {
		t.Errorf("two: grabs %s leechers %s, want 0 and 0, not nil", val(two.Grabs), val(two.Leechers))
	}
	// Not a number: nil, and nothing is derived (no peers either).
	three := rs["Film.Tre.2003.iTA.1080p.WEB-DL-GRP"]
	if three.Grabs != nil || three.Leechers != nil {
		t.Errorf("three: grabs %s leechers %s, want nil and nil", val(three.Grabs), val(three.Leechers))
	}
	if three.Seeders != 7 {
		t.Errorf("three: seeders %d, want 7", three.Seeders)
	}

	want := map[string]int{"seeders": 3, "peers": 2, "leechers": 3, "grabs": 3, "infohash": 2}
	if !maps.Equal(st.Attrs, want) {
		t.Errorf("Attrs = %v, want %v", st.Attrs, want)
	}
	if got, want := AttrsLine(st.Attrs), "grabs:3,infohash:2,leechers:3,peers:2,seeders:3"; got != want {
		t.Errorf("AttrsLine = %q, want %q", got, want)
	}
}

func TestLeechersFromPeersAndSeeders(t *testing.T) {
	rs, st := searchOne(t, "search_peers_only.xml")
	check := func(title string, want *int) {
		t.Helper()
		got := rs[title].Leechers
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("%s: leechers %s, want %s", title, val(got), val(want))
		}
		if rs[title].Grabs != nil {
			t.Errorf("%s: grabs %s, want nil", title, val(rs[title].Grabs))
		}
	}
	three, zero := 3, 0
	check("Serie.Uno.S01E01.iTA.1080p.WEB-DL-GRP", &three)  // 8 - 5
	check("Serie.Due.S01E02.iTA.1080p.WEB-DL-GRP", nil)     // peers below seeders
	check("Serie.Tre.S01E03.iTA.1080p.WEB-DL-GRP", &zero)   // 2 - 2 is a zero, not nil
	check("Serie.Quattro.S01E04.iTA.1080p.WEB-DL-GRP", nil) // peers without seeders
	if want := map[string]int{"seeders": 3, "peers": 4}; !maps.Equal(st.Attrs, want) {
		t.Errorf("Attrs = %v, want %v", st.Attrs, want)
	}
}

func TestAttrsSumOverQueries(t *testing.T) {
	f := basicCaps(t, map[string]string{"1": "search_attrs.xml"})
	p := newClient(t, f, 1)
	_, sts, err := p.Search(context.Background(), Query{Titles: []string{"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if sts[0].Done != 2 || sts[0].Attrs["grabs"] != 6 || sts[0].Attrs["infohash"] != 4 {
		t.Errorf("done %d, attrs %v, want two queries summed", sts[0].Done, sts[0].Attrs)
	}
}

func TestAttrsLine(t *testing.T) {
	if got := AttrsLine(nil); got != "" {
		t.Errorf("nil: %q", got)
	}
	if got := AttrsLine(map[string]int{}); got != "" {
		t.Errorf("empty: %q", got)
	}
	got := AttrsLine(map[string]int{"seeders": 100, "grabs": 100, "peers": 100, "infohash": 97})
	if want := "grabs:100,infohash:97,peers:100,seeders:100"; got != want {
		t.Errorf("AttrsLine = %q, want %q", got, want)
	}
}

// slowSecond serves indexer 1 at once and holds every search on indexer 2
// until release is closed or the client gives up.
func slowSecond(t *testing.T, release <-chan struct{}) http.Handler {
	f := basicCaps(t, map[string]string{"1": "search_movie.xml", "2": "search_movie_b.xml"})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/2/") && r.URL.Query().Get("t") != "caps" {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		f.ServeHTTP(w, r)
	})
}

func TestSearchEachFastBeforeSlow(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(slowSecond(t, release))
	defer srv.Close()
	p, err := NewProwlarr(ProwlarrOptions{URL: srv.URL, APIKey: apiKey, RequestTimeout: 400 * time.Millisecond, SearchTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	type call struct {
		rs []Release
		st Status
	}
	var calls []call // each is serialised: no lock needed (the race detector checks)
	var returned atomic.Bool
	var firstBeforeReturn atomic.Bool
	first := make(chan struct{})
	done := make(chan struct{})
	var kept []Release
	var sts []Status
	var serr error
	go func() {
		defer close(done)
		kept, sts, serr = p.SearchEach(context.Background(), Query{Titles: []string{"x"}}, func(rs []Release, st Status) {
			if len(calls) == 0 {
				firstBeforeReturn.Store(!returned.Load())
				close(first)
			}
			calls = append(calls, call{rs, st})
		})
		returned.Store(true)
	}()

	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("each not called for the fast indexer")
	}
	select {
	case <-done:
		t.Fatal("SearchEach returned before the slow indexer finished")
	default:
	}
	<-done
	if serr != nil {
		t.Fatal(serr)
	}
	if !firstBeforeReturn.Load() {
		t.Error("the first each call came after SearchEach returned")
	}
	if len(calls) != 2 {
		t.Fatalf("each called %d times, want 2", len(calls))
	}
	fast, slow := calls[0], calls[1]
	if fast.st.Indexer != "Tracker A" || len(fast.rs) != 2 || fast.st.Distinct != 2 || fast.st.Elapsed <= 0 || !fast.st.OK() {
		t.Errorf("fast call: %+v, %d releases", fast.st, len(fast.rs))
	}
	if slow.st.Indexer != "Tracker B" || slow.st.Timeout != 400*time.Millisecond || len(slow.rs) != 0 {
		t.Errorf("slow call: %+v, %d releases", slow.st, len(slow.rs))
	}
	if len(kept) != 2 || !sts[0].OK() || sts[1].Timeout != 400*time.Millisecond {
		t.Errorf("result: %d kept, statuses %+v", len(kept), sts)
	}
}

func TestSearchEachNilIsSearch(t *testing.T) {
	f := &fakeProwlarr{t: t, feeds: map[string]string{"1": "search_movie.xml", "2": "search_movie_b.xml"}}
	p := newClient(t, f)
	q := Query{Titles: []string{"il nome della rosa"}, Year: 1986}
	r1, s1, err1 := p.Search(context.Background(), q)
	r2, s2, err2 := p.SearchEach(context.Background(), q, nil)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	var withEach []Release
	asked := 0
	r3, s3, err3 := p.SearchEach(WithAsked(context.Background(), func(n int) { asked = n }), q, func(rs []Release, _ Status) { withEach = append(withEach, rs...) })
	if asked != len(s3) || asked == 0 {
		t.Errorf("asks %d indexers, %d answered or failed", asked, len(s3))
	}
	if err3 != nil {
		t.Fatal(err3)
	}
	norm := func(ss []Status) []Status {
		out := make([]Status, len(ss))
		for i, s := range ss {
			s.Elapsed = 0
			qs := make([]QueryStatus, len(s.Queries))
			for j, q := range s.Queries {
				q.Elapsed = 0
				qs[j] = q
			}
			s.Queries = qs
			out[i] = s
		}
		return out
	}
	if !reflect.DeepEqual(r1, r2) || !reflect.DeepEqual(norm(s1), norm(s2)) {
		t.Errorf("Search and SearchEach(nil) differ:\n%+v\n%+v", r1, r2)
	}
	if !reflect.DeepEqual(r1, r3) || !reflect.DeepEqual(norm(s1), norm(s3)) {
		t.Errorf("SearchEach with each changed the result:\n%+v\n%+v", r1, r3)
	}
	if len(withEach) <= len(r3) {
		t.Errorf("each got %d releases, want the undeduplicated ones (kept %d)", len(withEach), len(r3))
	}
	var _ Each = p
}

// The page of a release on its indexer: the comments of Torznab, else the
// GUID when it is an address, else none; only http and https, never an
// address with a key in it.
func TestDetailsOfTheReleaseRead(t *testing.T) {
	rs, _ := searchOne(t, "search_details.xml")
	for title, want := range map[string]string{
		"Film.Uno.2001.iTA.1080p.WEB-DL-GRP":     "https://tracker.example/details/1",
		"Film.Due.2002.iTA.1080p.WEB-DL-GRP":     "https://alfa.example/torrent/2/Film-Due/",
		"Film.Tre.2003.iTA.1080p.WEB-DL-GRP":     "",
		"Film.Quattro.2004.iTA.1080p.WEB-DL-GRP": "",
		"Film.Cinque.2005.iTA.1080p.WEB-DL-GRP":  "http://lime.example/5.html",
		"Film.Sei.2006.iTA.1080p.WEB-DL-GRP":     "",
	} {
		r, ok := rs[title]
		if !ok {
			t.Errorf("%s not found", title)
			continue
		}
		if r.Details != want {
			t.Errorf("%s: details %q, want %q", title, r.Details, want)
		}
	}
	for _, bad := range []string{"//tracker.example/x", "https:///x", "https://user:pw@tracker.example/x", "https://t.example/x?passkey=1", " JavaScript:alert(1)", "vbscript:x"} {
		if got := DetailsURL(bad, ""); got != "" {
			t.Errorf("DetailsURL(%q) = %q, want none", bad, got)
		}
	}
}
