package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// An old pack of two seasons replaced for both, by two targets: its torrent
// is considered once, at the first grab, whatever target replaces it (G2-6c,
// replacePlans shared by Adopt and «Prendi la serie completa»).
func TestReplacePlansConsiderASharedTorrentOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newAdoptEnv(t)
	hash := e.ours("Serie.Finta.S01-S02.ITA.1080p", 0.5)
	var olds []oldGrab
	for _, n := range []int{1, 2} {
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.show.ID, Season: n, ReleaseID: "vecchio", InfoHash: hash, Title: "Serie Finta S01-S02", Method: "torrent", State: store.GrabDownloading})
		if err != nil {
			t.Fatal(err)
		}
		olds = append(olds, oldGrab{Grab: g, Target: targetOf(true, n, nil)})
	}
	rps, err := e.svc.replacePlans(ctx, olds, false, savePath+"/Serie.Finta.S01-S04")
	if err != nil {
		t.Fatal(err)
	}
	if len(rps) != 2 || !rps[0].Remove || !rps[0].Files || rps[0].Note != "torrent tolto" || rps[1].Remove || rps[1].Note != "torrent già considerato" {
		t.Fatalf("plans = %+v", rps)
	}
	if rps[0].Grab.Season != 1 || rps[1].Grab.Season != 2 {
		t.Errorf("order = %d, %d", rps[0].Grab.Season, rps[1].Grab.Season)
	}
}
