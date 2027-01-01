package web

import (
	"context"
	"regexp"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The list has no line «N titoli»: the ✓ on a poster takes a card off without
// loading the page again, and the number stayed that of the loading (3 cards
// and «4 titoli»). The cards say how many they are (R10, 29 November).
func TestListHasNoCountOfTheTitles(t *testing.T) {
	e := newEnv(t)
	for _, w := range []store.WatchItem{{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986},
		{Kind: "movie", TMDBID: 7, Title: "Senza trama", Year: 2001},
		{Kind: "tv", TMDBID: 87108, Title: "Chernobyl", Year: 2019}} {
		if err := e.st.WatchlistAdd(context.Background(), w); err != nil {
			t.Fatal(err)
		}
	}
	page := body(e.get("/lista"))
	if n := len(regexp.MustCompile(`class="cardwrap"`).FindAllString(page, -1)); n != 3 {
		t.Fatalf("%d cards on the list, want 3", n)
	}
	if m := regexp.MustCompile(`\d+ titol[oi]\.`).FindString(page); m != "" {
		t.Errorf("the list still says %q", m)
	}
}
