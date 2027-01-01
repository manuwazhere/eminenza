package requests

import (
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The quality of a title against the settings (message 654, 1): what a season of
// three episodes takes. An episode of 50 minutes has 4.2 GiB in 1080p H.264 and
// 8.5 in 2160p H.265.
func TestTheQualityOfATitle(t *testing.T) {
	t.Parallel()
	pack2160, pack1080 := pack("ITA.2160p.WEB-DL.x265-PACK", gibs(40)), pack("ITA.1080p.WEB-DL.x264-PACK", gibs(9))
	eps := func(tail string, size float64) map[int][]indexer.Release {
		out := map[int][]indexer.Release{}
		for n := 1; n <= 3; n++ {
			out[n] = []indexer.Release{ep(n, tail, gibs(size))}
		}
		return out
	}
	for _, c := range []struct {
		name          string
		quality, most int
		packs         []indexer.Release
		eps           map[int][]indexer.Release
		want          string
		n             int
	}{
		{"automatic, settings 1080p", 0, 1080, []indexer.Release{pack2160, pack1080}, nil, "1080p.WEB-DL.x264-PACK", 1},
		{"automatic, settings 2160p", 0, 2160, []indexer.Release{pack2160, pack1080}, nil, "1080p.WEB-DL.x264-PACK", 1},
		{"1080p, settings 2160p", 1080, 2160, []indexer.Release{pack("ITA.2160p.WEB-DL.x265-IN", gibs(20)), pack1080}, nil, "1080p.WEB-DL.x264-PACK", 1},
		{"2160p over, settings 1080p", 2160, 1080, []indexer.Release{pack2160, pack1080}, nil, "2160p.WEB-DL.x265-PACK", 1},
		{"2160p over and 1080p episodes", 2160, 1080, []indexer.Release{pack2160, pack1080}, eps("ITA.1080p.WEB-DL.x264-E", 3), "2160p.WEB-DL.x265-PACK", 1},
		{"2160p episodes and a 1080p pack", 2160, 1080, []indexer.Release{pack1080}, eps("ITA.2160p.WEB-DL.x265-E", 12), "2160p.WEB-DL.x265-E", 3},
		{"2160p episodes within, the pack over", 2160, 1080, []indexer.Release{pack2160}, eps("ITA.2160p.WEB-DL.x265-E", 7), "2160p.WEB-DL.x265-E", 3},
		{"no 2160p: the pack before the episodes", 2160, 1080, []indexer.Release{pack1080}, eps("ITA.1080p.WEB-DL.x264-E", 3), "1080p.WEB-DL.x264-PACK", 1},
		{"no 2160p, no episode", 2160, 1080, []indexer.Release{pack1080}, nil, "1080p.WEB-DL.x264-PACK", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.svc.Profile = maxProfile(t)
			e.svc.MaxResolution = func(context.Context, bool) (int, error) { return c.most, nil }
			e.tmdb.seasons[1] = season(1, 3, "2025-01-01")
			e.ix.search = showIndexer(c.packs, c.eps)
			req := e.showRequest(t, 1)
			if err := e.st.SetQuality(ctx, req.ID, c.quality); err != nil {
				t.Fatal(err)
			}
			res, err := e.svc.Process(ctx, req.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			o := res.Outcomes[0]
			if o.State != store.StateSent || len(o.Picks) != c.n {
				t.Fatalf("%s %q: %d sent, want %d", o.State, o.Note, len(o.Picks), c.n)
			}
			for _, p := range o.Picks {
				if !strings.Contains(p.Release.Title, c.want) {
					t.Errorf("sent %s, want %s", p.Release.Title, c.want)
				}
			}
		})
	}
}

// A list saved before the quality changed is read with the one of now.
func TestASavedListHasTheQualityOfNow(t *testing.T) {
	row := func(id, title string, size float64, over bool, refused string) store.FoundRelease {
		f := store.FoundRelease{ReleaseID: id, Title: title, Size: gibs(size), OverLimit: over, Status: store.FoundAccepted}
		if refused != "" {
			f.Status, f.ReasonCode, f.Reason = store.FoundRejected, refused, "no"
		}
		return f
	}
	saved := []store.FoundRelease{
		row("1080", "Show.S01.ITA.1080p.WEB-DL.x264-A", 9, false, ""),
		row("heavy", "Show.S01.ITA.2160p.BluRay.x265-A", 90, true, scoring.CodeOverMax),
		row("light", "Show.S01.ITA.2160p.WEB-DL.x265-A", 40, true, scoring.CodeOverMax),
		row("seeders", "Show.S01.ITA.2160p.WEB-DL.x265-B", 40, false, "seeders"),
	}
	for _, c := range []struct {
		quality, most int
		want          string
	}{
		{0, 1080, "1080 -heavy -light -seeders"},
		{1080, 1080, "1080 -heavy -light -seeders"},
		{2160, 2160, "light heavy 1080 -seeders"},
	} {
		var got []string
		for _, f := range ByTier(OverMax(saved, c.most, store.Request{Kind: "tv", Quality: c.quality}), c.quality) {
			if f.Status != store.FoundAccepted {
				f.ReleaseID = "-" + f.ReleaseID
			}
			got = append(got, f.ReleaseID)
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("quality %d: %s, want %s", c.quality, s, c.want)
		}
	}
	if r := OverMax(saved, 1080, store.Request{Kind: "tv", Quality: 1080})[1].Reason; r != "2160p: per questa serie il massimo è 1080p" {
		t.Error(r)
	}
}

// Below the quality of the title nothing takes the place of episodes that have it.
func TestBelowTheQualityLeavesTheEpisodesThatHaveIt(t *testing.T) {
	p := maxProfile(t)
	g := store.Grab{ID: 1, Season: 1, Title: "Show.S01.ITA.1080p.BluRay.x265-P", Size: gibs(9)}
	in2160 := store.Grab{ID: 2, Season: 1, Episode: 1, State: store.GrabCompleted, Title: "Show.S01E01.ITA.2160p.WEB-DL.x265-E", Size: gibs(12)}
	in1080 := store.Grab{ID: 3, Season: 1, Episode: 2, State: store.GrabCompleted, Title: "Show.S01E02.ITA.1080p.BluRay.x265-E", Size: gibs(1)}
	for _, c := range []struct {
		prefer int
		old    store.Grab
		worse  bool
	}{{0, in2160, false}, {2160, in2160, true}, {2160, in1080, false}} {
		why := worseThanThere(p, scoring.Target{Original: "en", Minutes: 50, Episodes: 3, Prefer: c.prefer}, g, []store.Grab{c.old}, nil)
		if (why != "") != c.worse {
			t.Errorf("prefer %d against %s: %q", c.prefer, c.old.Title, why)
		}
	}
}
