package titles

import (
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

func TestNames(t *testing.T) {
	tests := []struct {
		name string
		d    tmdb.Details
		want []string
	}{
		{
			"italian, original and english, without duplicates",
			tmdb.Details{
				Title: "Il nome della rosa", OriginalTitle: "The Name of the Rose", EnglishTitle: "The Name of the Rose",
				AlternativeTitles: []tmdb.AlternativeTitle{
					{Title: "Der Name der Rose", Country: "DE"},
					{Title: "The Name Of The Rose", Country: "US"},
					{Title: "Il Nome della Rosa", Country: "IT"},
				},
			},
			[]string{"Il nome della rosa", "The Name of the Rose"},
		},
		{
			"non-latin original dropped, romanized kept",
			tmdb.Details{
				Title: "La città incantata", OriginalTitle: "千と千尋の神隠し", EnglishTitle: "Spirited Away",
				AlternativeTitles: []tmdb.AlternativeTitle{
					{Title: "Sen to Chihiro no Kamikakushi", Country: "JP", Type: "Romaji"},
					{Title: "千と千尋", Country: "JP"},
					{Title: "Il viaggio di Chihiro", Country: "IT"},
					{Title: "Spirited Away", Country: "US"},
					{Title: "Chihiros Reise ins Zauberland", Country: "DE"},
				},
			},
			[]string{"La città incantata", "Spirited Away", "Sen to Chihiro no Kamikakushi", "Il viaggio di Chihiro"},
		},
		{
			// Il Gattopardo (TMDB tv 225399): the English title is only in the translations.
			"english title from translations",
			tmdb.Details{
				Title: "Il Gattopardo", OriginalTitle: "Il Gattopardo", EnglishTitle: "The Leopard",
				AlternativeTitles: []tmdb.AlternativeTitle{{Title: "Il gattopardo", Country: "IT"}},
			},
			[]string{"Il Gattopardo", "The Leopard"},
		},
		{
			"same title in every language",
			tmdb.Details{Title: "Heat - La sfida", OriginalTitle: "Heat", EnglishTitle: "Heat"},
			[]string{"Heat - La sfida", "Heat"},
		},
		{
			"accents and punctuation do not make a new name",
			tmdb.Details{Title: "Amélie", OriginalTitle: "Le Fabuleux Destin d'Amélie Poulain", EnglishTitle: "Amelie",
				AlternativeTitles: []tmdb.AlternativeTitle{{Title: "Le fabuleux destin d’Amélie Poulain", Country: "IT"}}},
			[]string{"Amélie", "Le Fabuleux Destin d'Amélie Poulain"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Names(tt.d); !slices.Equal(got, tt.want) {
				t.Errorf("Names = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestQueryText(t *testing.T) {
	tests := map[string]string{
		"Il nome della rosa":                     "il nome della rosa",
		"Wake Up Dead Man: A Knives Out Mystery": "wake up dead man a knives out mystery",
		"Schindler's List":                       "schindlers list",
		"L'uomo che uccise Liberty Valance":      "l uomo che uccise liberty valance",
		"Amélie":                                 "amelie",
		"Fast & Furious":                         "fast furious",
		"Ocean’s Eleven":                         "oceans eleven",
		"Straße":                                 "strasse",
		"  WALL·E  ":                             "wall e",
	}
	for in, want := range tests {
		if got := QueryText(in); got != want {
			t.Errorf("QueryText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQueries(t *testing.T) {
	names := []string{"Il nome della rosa", "The Name of the Rose", "Il Nome Della Rosa!"}
	if got, want := Queries(names), []string{"il nome della rosa", "the name of the rose"}; !slices.Equal(got, want) {
		t.Errorf("queries = %q, want %q", got, want)
	}
}

func TestMatches(t *testing.T) {
	names := []string{"Il nome della rosa", "The Name of the Rose"}
	tests := []struct {
		release string
		year    int
		want    bool
	}{
		{"Il.Nome.Della.Rosa.1986.iTA.1080p.BluRay.x264-GRP", 1986, true},
		{"The.Name.of.the.Rose.1986.ITA.ENG.1080p.BluRay.x264-GRP", 1986, true},
		{"The.Name.of.the.Rose.1987.ITA.1080p.BluRay.x264-GRP", 1986, true}, // one year off
		{"The.Name.of.the.Rose.ITA.1080p.BluRay.x264-GRP", 1986, true},      // no year
		{"Il.Nome.Della.Rosa.2019.ITA.1080p.WEB-DL.x264-GRP", 1986, false},  // the 2019 series
		{"Il.Nome.Della.Rosa.2019.ITA.1080p.WEB-DL.x264-GRP", 0, true},
		{"Il.Nome.Della.Rosa.Extended.1986.ITA.1080p.BluRay.x264-GRP", 1986, true},
		{"The.Rose.1979.ITA.1080p.BluRay.x264-GRP", 0, false},
		{"Il nome della rosa - The Name of the Rose (1986) 1080p ITA ENG BluRay.mkv", 1986, true},
		{"Der Name der Rose - Making Of (1986) 1080p ITA.mkv", 1986, false},
		{"Il Nome della Rosa (The Name of The Rose) (Annaud, 1986) (French Remaster) (Ita Audio Fixed) (BDRip - 1080p x264 - ITA AC3 2.0 ENG 5.1 AAC VL from DTSMA - SubITA SubLAT SubENG).mkv", 1986, true},
	}
	for _, tt := range tests {
		if got := Matches(release.Parse(tt.release), names, tt.year); got != tt.want {
			t.Errorf("Matches(%q, %d) = %v, want %v", tt.release, tt.year, got, tt.want)
		}
	}
}

func TestContainsName(t *testing.T) {
	names := []string{"Il nome della rosa", "The Name of the Rose"}
	tests := map[string]bool{
		"Il Nome della Rosa The Name of The Rose Annaud 1986 French Remaster Ita Audio Fixed BDRip 1080p x264 ITA AC3 2.0 ENG 5 1 AAC VL from DTSMA SubITA SubLAT SubENG-mkv": true,
		"Der Name Der Rose 1986 1080p ENG ITA MultiSub x265 BluRay Il Nome Della Rosa The Name Of The-Rose":                                                                   true,
		"The Name of the Rose   Il Nome Della Rosa (1986).720p.H264.italian.english.Ac3.sub.ita.eng-MONCrew":                                                                  true,
		"Il.Nome.Della.Rosa.1986.iTA.1080p.BluRay.x264-GRP":                                                                                                                   true,
		"The.Rose.1979.ITA.1080p.BluRay.x264-GRP":                                                                                                                             false,
		"Il.Nome.Della.Rosalba.1986.ITA.1080p":                                                                                                                                false, // whole words only
		"Name.of.the.Rose.1986.ITA.1080p":                                                                                                                                     false,
	}
	for text, want := range tests {
		if got := ContainsName(text, names); got != want {
			t.Errorf("ContainsName(%q) = %v, want %v", text, got, want)
		}
	}
	if !ContainsName("Fast.and.Furious.2009", []string{"Fast & Furious"}) || !ContainsName("L'Amica Geniale S01", []string{"L’amica geniale"}) {
		t.Error("ampersand or apostrophe not normalised")
	}
}

func TestKey(t *testing.T) {
	for _, s := range []string{"L'uomo", "L.Uomo", "LUomo", "l’uomo"} {
		if got := Key(s); got != "luomo" {
			t.Errorf("Key(%q) = %q", s, got)
		}
	}
	if Key("Fast & Furious") != Key("Fast.and.Furious") {
		t.Error(`"&" and "and" should give the same key`)
	}
}
