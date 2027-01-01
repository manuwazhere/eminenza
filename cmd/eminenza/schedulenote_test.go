package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// After a send that failed because qBittorrent does not answer, the note the
// scheduler saved in the row of search_schedule is a sentence in Italian,
// and it is what schedule -dry-run and request show print.
func TestScheduleSavesItalianNoteWhenQBittorrentIsDown(t *testing.T) {
	e := searchSetup(t, false)
	torrent := "d4:infod4:name4:rosae8:announce3:fooe"
	var srvURL string
	var feeds atomic.Int32 // searches that reached the feed
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/indexer":
			w.Write([]byte(`[{"id": 7, "name": "tracker", "enable": true, "protocol": "torrent"}]`))
		case r.URL.Path == "/dl":
			w.Write([]byte(torrent))
		case r.URL.Query().Get("t") == "caps":
			w.Write([]byte(`<caps><searching><search available="yes" supportedParams="q"/><movie-search available="yes" supportedParams="q,imdbid"/></searching></caps>`))
		default:
			feeds.Add(1)
			fmt.Fprintf(w, `<rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><item><title>Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP</title><guid>g1</guid>`+
				`<size>5368709120</size><enclosure url="%s/dl" length="5368709120" type="application/x-bittorrent"/><torznab:attr name="seeders" value="9"/></item></channel></rss>`, srvURL)
		}
	}))
	t.Cleanup(px.Close)
	srvURL = px.URL
	t.Setenv("PROWLARR_URL", px.URL)
	t.Setenv("QBT_URL", "http://127.0.0.1:1") // nothing listens

	st := e.open(t)
	now := time.Now().Truncate(time.Second)
	if err := st.SetMeta(context.Background(), e.id, "", now.AddDate(-1, 0, 0), now); err != nil {
		t.Fatal(err)
	}
	row := e.row
	row.NextAt = now.Add(-time.Hour) // due
	if err := st.SaveSchedule(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if err := runSchedule(nil, &out, &errOut); err != nil {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	after := e.schedule(t)
	const want = "qBittorrent non risponde: riprova più tardi."
	if after.Failures != 1 || after.Attempts != row.Attempts || after.LastNote != want {
		t.Fatalf("row = %+v\n%s\n%s", after, out.String(), errOut.String())
	}

	// The next round retries from the saved search: Prowlarr is not asked again.
	searched := feeds.Load()
	if searched == 0 {
		t.Fatal("the first round did not search")
	}
	st = e.open(t)
	row = e.schedule(t)
	row.NextAt = time.Now().Add(-time.Minute)
	if err := st.SaveSchedule(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := runSchedule(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if n := feeds.Load(); n != searched {
		t.Errorf("the retry searched again: %d feed requests, %d before", n, searched)
	}
	if after = e.schedule(t); after.Failures != 2 || after.LastNote != want {
		t.Errorf("row after the retry = %+v", after)
	}

	var dry, show bytes.Buffer
	if err := runSchedule([]string{"-dry-run"}, &dry, &errOut); err != nil {
		t.Fatal(err)
	}
	st = e.open(t)
	defer st.Close()
	rows, err := st.Schedules(context.Background(), e.id)
	if err != nil {
		t.Fatal(err)
	}
	printAutomatic(&show, rows, "movie")
	for name, text := range map[string]string{"schedule -dry-run": dry.String(), "request show": show.String()} {
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks the note:\n%s", name, text)
		}
		for _, bad := range []string{"http", "127.0.0.1", "dial", "api/v2"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s shows %q:\n%s", name, bad, text)
			}
		}
	}
}
