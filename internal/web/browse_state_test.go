package web

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
)

// Message 616, 1: one line for each moment of a search.
func TestTheLineOfTheSearch(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	chips := func(good, bad int) (out []browseChip) {
		for range good {
			out = append(out, browseChip{})
		}
		for range bad {
			out = append(out, browseChip{Bad: true})
		}
		return out
	}
	for _, c := range []struct {
		name        string
		job         *browseJob
		had         int
		first, then string
		polls, news bool
	}{
		{"queued", &browseJob{until: now.Add(29500 * time.Millisecond), asked: 6}, 0, "In coda: parte fra 30 s", "", false, false},
		{"no answer", &browseJob{asked: 6}, 0, "Ricerca in corso…", "", false, false},
		{"only an error", &browseJob{asked: 6, chips: chips(0, 1)}, 0, "Ricerca in corso…", "", false, false},
		{"one", &browseJob{asked: 6, chips: chips(1, 0)}, 0, "Ricerca in corso…", "ha risposto 1 indexer su 6.", false, false},
		{"some, one in error", &browseJob{asked: 6, chips: chips(3, 1)}, 0, "Ricerca in corso…", "hanno risposto 3 indexer su 6.", false, false},
		{"no total", &browseJob{chips: chips(3, 1)}, 0, "Ricerca in corso…", "hanno risposto 3 indexer.", false, false},
		{"over, comparing", &browseJob{done: true, asked: 6, chips: chips(6, 0), comparing: true, compared: 3, toComp: 8}, 0, "Hanno risposto 6 indexer su 6.", "Confronto le copie: 3 di 8…", true, false},
		{"all over", &browseJob{done: true, asked: 6, chips: chips(6, 0), compared: 8, toComp: 8}, 0, "Hanno risposto 6 indexer su 6.", "Copie confrontate: 8 di 8.", false, false},
		{"joined", &browseJob{done: true, asked: 6, chips: chips(6, 0), compared: 8, toComp: 8, joined: 2}, 1, "Hanno risposto 6 indexer su 6.", "Copie confrontate: 8 di 8.", false, true},
		{"nothing to compare", &browseJob{done: true, asked: 6, chips: chips(6, 0)}, 0, "Hanno risposto 6 indexer su 6.", "", false, false},
		{"over, one in error", &browseJob{done: true, asked: 6, chips: chips(5, 1)}, 0, "Hanno risposto 5 indexer su 6.", "", false, false},
		{"over, one answer", &browseJob{done: true, asked: 6, chips: chips(1, 5)}, 0, "Ha risposto 1 indexer su 6.", "", false, false},
		{"over, no total before", &browseJob{done: true, chips: chips(3, 1)}, 0, "Hanno risposto 3 indexer su 4.", "", false, false},
		{"failed", &browseJob{done: true, asked: 6, chips: chips(1, 0), failed: "x"}, 0, "", "", false, false},
	} {
		st := c.job.state(browseParams{token: "t"}, now, c.had)
		if st.First != c.first || st.Then != c.then || (st.Poll != "") != c.polls || (st.New != "") != c.news {
			t.Errorf("%s: %+v, want %q %q, asks %v, new %v", c.name, st, c.first, c.then, c.polls, c.news)
		}
	}
}

// askedBrowser says how many indexers it asks, as the integrated ones do.
type askedBrowser struct {
	*fakeBrowser
	n int
}

func (b askedBrowser) BrowseTorrents(ctx context.Context, text string, burst *requests.Burst, each func([]indexer.Release, indexer.Status), onWait func(time.Time)) ([]indexer.Status, error) {
	indexer.TellAsked(ctx, b.n)
	return b.fakeBrowser.BrowseTorrents(ctx, text, burst, each, onWait)
}

// In the page: the line is over the indexers, and with one in error the number
// said during the search does not go down at the end.
func TestTheLineIsOverTheIndexersAndNeverGoesDown(t *testing.T) {
	b := askedBrowser{newFakeBrowser(t,
		browseGroup{okStatus("alpha"), []indexer.Release{browseRel("alpha", "Fast ITA", 3, time.Hour, time.Now())}},
		browseGroup{indexer.Status{Indexer: "beta", Errors: []error{errors.New("x")}}, nil},
		browseGroup{okStatus("gamma"), nil}), 3}
	e := newEnvWith(t, func(o *Options) { o.TorrentBrowser = b })
	pg := openPage(t, e, "/cerca-torrent?q=x", nil)
	poll := pollOf(t, pg)
	b.open(0)
	b.open(1)
	var mid string
	eventually(t, "two indexers", func() bool {
		mid = getRef(t, e, pg, poll, map[string]string{"HX-Request": "true"}).page.body
		return strings.Contains(mid, "beta: errore")
	})
	line := regexp.MustCompile(`(?s)<p class="ctstate" role="status">(.*?)</p>.*<ul class="ctchips"`)
	want := `<span class="busy">Ricerca in corso…</span> <span class="busy">ha risposto 1 indexer su 3.</span>`
	if m := line.FindStringSubmatch(mid); m == nil || m[1] != want {
		t.Fatalf("line = %q, want %q over the indexers", m, want)
	}
	b.openAll()
	done := settle(t, e, pg, poll).body
	if m := line.FindStringSubmatch(done); m == nil || m[1] != `<span>Hanno risposto 2 indexer su 3.</span>` {
		t.Fatalf("line at the end = %q", m)
	}
	if n := strings.Count(done, "risposto"); n != 1 {
		t.Errorf("told %d times", n)
	}
}
