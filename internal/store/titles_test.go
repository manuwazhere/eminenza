package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// The original titles are read apart: a season saved again without them keeps
// those it had, and an episode whose Italian title is another one now is to be
// read again (message 556, 3).
func TestASeasonSavedAgainKeepsItsTitles(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir() + "/x.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, _, err := st.AddRequest(ctx, Request{Kind: "tv", TMDBID: 1, Title: "Serie"}, []Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	save := func(titles ...string) {
		t.Helper()
		var eps []Episode
		for i, title := range titles {
			eps = append(eps, Episode{Episode: i + 1, Title: title})
		}
		if err := st.ReplaceSeason(ctx, r.ID, 1, time.Time{}, eps, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when, want string, toRead int) {
		t.Helper()
		eps, err := st.Episodes(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, e := range eps {
			got += fmt.Sprintf("%s/%s/%v ", e.Title, e.Original, e.TitlesRead)
		}
		seasons, err := st.SeasonsToTitle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got != want || len(seasons) != toRead {
			t.Errorf("%s: %q, want %q; %d seasons to read, want %d", when, got, want, len(seasons), toRead)
		}
	}
	save("Uno", "Episodio 2")
	want("saved", "Uno//false Episodio 2//false ", 1)
	if err := st.SetTitles(ctx, r.ID, 1, map[int][2]string{1: {"Uno", "One"}, 9: {"Nove", "Nine"}}); err != nil {
		t.Fatal(err)
	}
	want("read, TMDB has not the 2 any more", "Uno/One/true //true ", 0)
	save("", "")
	want("by who has no titles", "Uno/One/true //true ", 0)
	save("Uno", "Due", "Tre")
	want("a title that came, a new episode", "Uno/One/true Due//false Tre//false ", 1)
}
