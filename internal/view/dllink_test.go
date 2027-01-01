package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

func TestSuggestRequest(t *testing.T) {
	t.Parallel()
	reqs := []store.Request{
		{ID: 1, Kind: "movie", Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", Year: 1986},
		{ID: 2, Kind: "tv", Title: "L'amica geniale", OriginalTitle: "My Brilliant Friend", Year: 2018},
		{ID: 3, Kind: "movie", Title: "Dune", Year: 1984},
		{ID: 4, Kind: "movie", Title: "Dune", Year: 2021},
		{ID: 5, Kind: "movie", Title: "La città incantata", OriginalTitle: "Sen to Chihiro no Kamikakushi", Year: 2001},
	}
	for name, want := range map[string]int64{
		"Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP": 1,
		"The.Name.of.the.Rose.1986.720p.ITA.ENG":            1,
		"Il.Nome.Della.Rosa.1999.1080p":                     0, // another year
		"L.Amica.Geniale.S02E03.ITA.1080p":                  2,
		"Dune.2021.2160p.ITA":                               4,
		"Dune.1080p.ITA":                                    0, // no year: two fit
		"La.Citta.Incantata.2001.ITA":                       5, // accents
		"debian-13.2.0-amd64-DVD-1.iso":                     0,
		"Il nome della rosa (1986) [tmdbid-192] 1080p":      1,
	} {
		if got := SuggestRequest(name, reqs); got != want {
			t.Errorf("SuggestRequest(%q) = %d, want %d", name, got, want)
		}
	}
	choices := LinkChoices("Dune.2021.2160p.ITA", reqs)
	if len(choices) != 5 || choices[0].Label != "Dune (1984), film" || !choices[1].Suggested || choices[0].Suggested {
		t.Errorf("choices = %+v", choices)
	}
}
