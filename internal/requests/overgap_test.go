package requests

import (
	"fmt"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A release over the size limit with missing episodes and others that are there
// is the very last choice (message 656, 1). Season of 6, E01-E03 are there.
func TestAReleaseOverTheLimitForTheMissingEpisodes(t *testing.T) {
	t.Parallel()
	name := func(eps, tags string) string { return "Serie.Finta.S01" + eps + ".ITA." + tags + ".WEB-DL.x264-" }
	pack, light := name("", "1080p")+"PACK", name("", "1080p")+"LIGHT"
	low, half := name("", "720p")+"LOW", name("E03-E05", "1080p")+"HALF"
	alone, two := name("E05", "1080p")+"ONE", name("E03-E06", "1080p")+"MOST"
	for _, c := range []struct {
		name   string
		site   map[string]float64
		silent []string
		room   int64 // the free space asked for, in GiB
		aired  int
		want   string
	}{
		{"the pack", map[string]float64{pack: 60}, nil, 0, 6, pack},
		{"the lightest of two packs", map[string]float64{pack: 60, light: 50}, nil, 0, 6, light},
		{"the class before the weight", map[string]float64{pack: 60, low: 40}, nil, 0, 6, pack},
		{"the one with more missing episodes", map[string]float64{half: 24, pack: 60}, nil, 0, 6, pack},
		{"several episodes", map[string]float64{two: 34}, nil, 0, 6, two},
		{"season not over", map[string]float64{two: 34}, nil, 0, 6, two},
		{"one is found alone, its file not had", map[string]float64{pack: 60, alone: 2}, nil, 0, 6, ""},
		{"an indexer silent", map[string]float64{pack: 60}, []string{"MagnetoDue"}, 0, 6, ""},
		{"no room", map[string]float64{pack: 60}, nil, 1 << 30, 6, ""},
		{"several seasons", map[string]float64{"Serie.Finta.S01-S02.ITA.1080p.WEB-DL.x264-ALL": 120}, nil, 0, 6, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			n := 6
			if c.name == "season not over" {
				n = 8
			}
			w := newWorld(t, n, c.aired)
			w.svc.UpgradeMinFree = c.room * gib
			w.svc.Bands = func(string) schedule.Policy {
				return schedule.Policy{Fast: 6 * time.Hour, FastFor: 72 * time.Hour, DailyFor: 14 * 24 * time.Hour}
			}
			for i := 1; i <= 3; i++ {
				r := rel(fmt.Sprintf("Serie.Finta.S01E%02d.ITA.720p.WEB-DL.x264-OLD", i), gibs(1), 10)
				if _, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: 1, Episode: i, ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: r.Title, Size: r.Size, Quality: "WEBDL-720p", Method: "torrent", State: store.GrabDownloading}); err != nil {
					t.Fatal(err)
				}
				if err := w.st.SetItem(ctx, w.req.ID, 1, i, store.StateSent, ""); err != nil {
					t.Fatal(err)
				}
			}
			for title, size := range c.site {
				r := rel(title, gibs(size), 10)
				var files []string
				first, last := 1, c.aired
				fmt.Sscanf(title, "Serie.Finta.S01E%d-E%d", &first, &last)
				if title == alone {
					first, last = 5, 5
				}
				for e := first; e <= last; e++ {
					files = append(files, fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e))
				}
				w.ix.payloads[title] = indexer.Payload{Torrent: torrentWith(title, files)}
				r.InfoHash = ""
				w.site = append(w.site, r)
			}
			w.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}}
			for _, s := range c.silent {
				w.ix.statuses = append(w.ix.statuses, indexer.Status{Indexer: s, Planned: 1, Timeout: time.Minute})
			}
			w.ix.failTitle = map[string]bool{alone: true}
			res, err := w.svc.Process(ctx, w.req.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			for _, g := range grabs[3:] {
				got += g.Title
			}
			if got != c.want {
				t.Fatalf("sent %q, want %q (%+v)", got, c.want, res.Outcomes)
			}
			if c.want == pack && res.Outcomes[0].Note != OverGapNote {
				t.Errorf("note %q", res.Outcomes[0].Note)
			}
			if c.name == "an indexer silent" {
				// The same by the scheduler, from the lists just saved: it waits,
				// and with everybody there it is sent.
				res, err := w.svc.SendOverLimitPack(ctx, w.req.ID, 1)
				if err != nil || res.Silence == nil || len(res.Waiting) != 4 {
					t.Fatalf("%+v, %v", res, err)
				}
				for e := range 7 {
					if err := w.st.SaveItemSearch(ctx, w.req.ID, 1, e, nil); err != nil {
						t.Fatal(err)
					}
				}
				res, err = w.svc.SendOverLimitPack(ctx, w.req.ID, 1)
				if err != nil || res.Status != ItemSent || res.Pick.Release.Title != pack {
					t.Fatalf("%+v, %v", res, err)
				}
			}
		})
	}
}
