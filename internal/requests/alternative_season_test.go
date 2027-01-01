package requests

import (
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Story 190 of the test at random (message 591, 1): a choice by hand of two
// episodes blocks and the pack of the season goes in its place. The season is
// sent with it, and the episode the choice did not have is not searched.
func TestTheSeasonIsSentUnderThePackInThePlaceOfAChoiceOfSomeEpisodes(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	h := w.put(t, "Serie.Finta.S01E01-E02.1080p.WEB-DL.x264.ENG-H", episodeFiles(1, 2), true)
	w.takeHand(t, h, 1, 2)
	for i := range w.qbt.Entries { // no seeds
		if w.qbt.Entries[i].Hash == h.InfoHash {
			w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
		}
	}
	alt := w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-A", episodeFiles(1, 2, 3), true)
	w.mute[alt.InfoHash] = true // its files are read when it ends
	for range 20 {
		if w.sentGroup(t, "A") {
			break
		}
		w.now = w.now.Add(7 * time.Hour)
		w.check(t)
		w.blockedRound(t)
	}
	if !w.sentGroup(t, "A") {
		t.Fatalf("setup: no alternative: sent %q\n%s", w.groups(t), w.told(t))
	}
	season := func(when string) {
		items, err := w.st.Items(ctx, w.req.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if it.Season == 1 && it.State != store.StateSent {
				t.Errorf("%s: %+v, want it sent under the pack", when, it)
			}
		}
	}
	season("on its way")
	w.ends(t, "A")
	season("in the library")
	if out := w.searchedThere(t); len(out) > 0 {
		t.Errorf("episodes %v are in the library and still searched", out)
	}
}
