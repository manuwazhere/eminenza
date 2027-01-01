package web

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Who directed a film, or created a show, is in the row of its facts after the
// stars, linked to their page; two names at most, and nothing without them
// (message 650, 3).
func TestWhoMadeTheTitle(t *testing.T) {
	a, b, c, d := tmdb.Name{ID: 1, Name: "Anna"}, tmdb.Name{ID: 2, Name: "Bruno"}, tmdb.Name{ID: 3, Name: "Carla"}, tmdb.Name{Name: "Dario"}
	link := func(id, name string) string { return `<a href="persone/` + id + `">` + name + `</a>` }
	for _, tc := range []struct {
		names []tmdb.Name
		want  string
	}{
		{nil, ""},
		{[]tmdb.Name{a}, link("1", "Anna")},
		{[]tmdb.Name{a, d}, link("1", "Anna") + " e Dario"},
		{[]tmdb.Name{a, b, c}, link("1", "Anna") + ", " + link("2", "Bruno") + " e un altro"},
		{[]tmdb.Name{a, b, c, d}, link("1", "Anna") + ", " + link("2", "Bruno") + " e altri 2"},
	} {
		e := newEnv(t)
		e.tmdb.directors = tc.names
		show := e.tmdb.shows[87108]
		show.Creators = tc.names
		e.tmdb.shows[87108] = show
		for path, label := range map[string]string{"/titolo/movie/192": "Regia: ", "/titolo/tv/87108": "Ideata da: "} {
			body := e.get(path).Body.String()
			_, facts, ok := strings.Cut(body, `<div class="facts">`)
			if !ok {
				t.Fatalf("%s: no facts", path)
			}
			_, got, there := strings.Cut(facts, `<span class="madeby">`)
			got, _, _ = strings.Cut(got, "</span>")
			if there != (tc.want != "") || there && got != label+tc.want {
				t.Errorf("%s with %v = %q, want %q", path, tc.names, got, label+tc.want)
			}
		}
	}
}
