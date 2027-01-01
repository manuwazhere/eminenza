package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// «Potrebbe piacerti» leaves out the titles of «Dalla stessa saga» (and the
// title itself, and a title twice).
func TestRecommendedLeavesOutTheSaga(t *testing.T) {
	e := newEnv(t)
	e.tmdb.recExtra = []tmdb.SearchResult{
		{Kind: tmdb.KindMovie, ID: 193, Title: "Il seguito", PosterPath: "/seg.jpg"},      // in the saga (193 and 191 are)
		{Kind: tmdb.KindMovie, ID: 191, Title: "Il prequel", PosterPath: "/pre.jpg"},      // in the saga
		{Kind: tmdb.KindMovie, ID: 4100, Title: "Consigliato uno", PosterPath: "/c1.jpg"}, // twice in the row
	}
	w := e.get("/titolo/movie/192/riga/consigliati-movie-192")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Consigliato uno", "Chernobyl")
	mustNotContain(t, w, `href="titolo/movie/192"`, `href="titolo/movie/193"`, `href="titolo/movie/191"`, "Il seguito", "Il prequel")
	if n := strings.Count(body(w), `href="titolo/movie/4100"`); n != 1 {
		t.Errorf("«Consigliato uno» %d times in the row, want 1", n)
	}
	// the saga row has its own
	mustContain(t, e.get("/titolo/movie/192/riga/saga-10-192"), "Il seguito", "Il prequel")
	// TMDB failing to say the saga: the row keeps what TMDB recommends
	e2 := newEnv(t)
	e2.tmdb.recExtra = e.tmdb.recExtra
	e2.tmdb.movies[8] = tmdb.Movie{Details: tmdb.Details{ID: 8, Title: "Solo", OriginalTitle: "Solo", Year: 1995}}
	mustContain(t, e2.get("/titolo/movie/8/riga/consigliati-movie-8"), "Il seguito", "Il prequel")
}
