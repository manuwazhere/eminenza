package tmdb

import (
	"strings"
	"time"
)

// Kind tells movies and TV shows apart.
type Kind string

const (
	KindMovie Kind = "movie"
	KindShow  Kind = "tv"
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { return k == KindMovie || k == KindShow }

// Image sizes accepted by ImageURL (a subset of what TMDB serves).
const (
	PosterMedium = "w342"
	PosterLarge  = "w500"
)

// ImageURL returns the full URL of an image path such as "/abc.jpg", or ""
// when path is empty.
func ImageURL(path, size string) string {
	if path == "" {
		return ""
	}
	if size == "" {
		size = PosterMedium
	}
	return "https://image.tmdb.org/t/p/" + size + path
}

// SearchResult is a movie or TV show found by a search.
type SearchResult struct {
	Kind          Kind
	ID            int
	Title         string
	OriginalTitle string
	Overview      string
	PosterPath    string
	BackdropPath  string    // the wide picture; empty when TMDB has none
	ReleaseDate   time.Time // zero when unknown
	Year          int       // 0 when unknown
	Popularity    float64
	VoteAverage   float64
	VoteCount     int
	// OriginalLanguage is the ISO 639-1 code of the original language ("en",
	// "ja"...); empty when TMDB does not say.
	OriginalLanguage string
}

// SearchPage is one page of the results of a search for one kind.
type SearchPage struct {
	Results    []SearchResult
	Page       int // 1-based
	TotalPages int
}

// More reports whether TMDB has pages after this one.
func (p SearchPage) More() bool { return p.Page < p.TotalPages }

// AlternativeTitle is a title in another country or language.
type AlternativeTitle struct {
	Title   string
	Country string // ISO 3166-1, may be empty
	Type    string // may be empty
}

// Details holds the fields shared by movie and TV show details.
type Details struct {
	ID                int
	Title             string
	OriginalTitle     string
	OriginalLanguage  string // ISO 639-1, e.g. "en"; empty when unknown
	EnglishTitle      string // English translation of the title; empty when unknown
	Overview          string
	OverviewLanguage  string // language of Overview (e.g. "it-IT", or the fallback); empty if none
	PosterPath        string
	BackdropPath      string
	ReleaseDate       time.Time // first air date for shows; zero when unknown
	Year              int       // 0 when unknown
	Genres            []string
	Creators          []Name  // who created a show; none for a movie
	GenreList         []Genre // the same with their ids (those of the kind of the title)
	Popularity        float64
	VoteAverage       float64
	IMDbID            string // "tt…", empty when unknown
	AlternativeTitles []AlternativeTitle
}

// GenreAnimation is the TMDB id of the genre «Animation», the same for movies
// and shows.
const GenreAnimation = 16

// Animation reports whether the title has the genre Animation; false when no
// genre was read.
func (d Details) Animation() bool {
	for _, g := range d.GenreList {
		if g.ID == GenreAnimation {
			return true
		}
	}
	return false
}

// Movie is a movie with its details.
type Movie struct {
	Details
	Runtime    int           // minutes, 0 when unknown
	Collection CollectionRef // the saga it belongs to; ID 0 when none
}

// CollectionRef names the saga (collection) a movie belongs to.
type CollectionRef struct {
	ID   int
	Name string
}

// Collection is a saga: its name and its movies.
type Collection struct {
	ID    int
	Name  string
	Parts []SearchResult
}

// Show is a TV show with its details.
type Show struct {
	Details
	TVDBID           int // 0 when unknown
	EpisodeRuntime   int // typical episode length in minutes, 0 when unknown
	NumberOfSeasons  int
	NumberOfEpisodes int
	Status           string
	Seasons          []SeasonSummary // season 0 (specials) included when TMDB lists it
}

// SeasonSummary is a season as listed in the details of a show.
type SeasonSummary struct {
	Number       int
	Name         string
	EpisodeCount int
	AirDate      time.Time // zero when unknown
}

// Episode is an episode of a season.
type Episode struct {
	Number  int
	Name    string
	AirDate time.Time // zero when unknown or not scheduled
	Runtime int       // minutes, 0 when unknown
}

// Season is a season of a show with its episodes.
type Season struct {
	Number   int
	Name     string
	AirDate  time.Time
	Episodes []Episode
}

// Aired returns the episodes that aired on or before now.
func (s Season) Aired(now time.Time) []Episode {
	var out []Episode
	for _, e := range s.Episodes {
		if !e.AirDate.IsZero() && !e.AirDate.After(now) {
			out = append(out, e)
		}
	}
	return out
}

// Complete reports whether every episode of the season has aired. A season
// with no episodes, or with an episode without a date, is not complete.
func (s Season) Complete(now time.Time) bool {
	return len(s.Episodes) > 0 && len(s.Aired(now)) == len(s.Episodes)
}

// Runtime returns the usual episode length in minutes: the most common one
// among the episodes that have it (the longest on a tie), or 0 when none has.
func (s Season) Runtime() int {
	counts := map[int]int{}
	for _, e := range s.Episodes {
		if e.Runtime > 0 {
			counts[e.Runtime]++
		}
	}
	best, bestN := 0, 0
	for m, n := range counts {
		if n > bestN || n == bestN && m > best {
			best, bestN = m, n
		}
	}
	return best
}

// parseDate parses a TMDB date ("2006-01-02"). Missing or malformed dates
// give the zero time.
func parseDate(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func yearOf(t time.Time) int {
	if t.IsZero() {
		return 0
	}
	return t.Year()
}

type genreDTO struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// genreList is the genres with their ids, for linking to a genre.
func genreList(gs []genreDTO) []Genre {
	var out []Genre
	for _, g := range gs {
		if g.ID > 0 && g.Name != "" {
			out = append(out, Genre{ID: g.ID, Name: g.Name})
		}
	}
	return out
}

func genreNames(gs []genreDTO) []string {
	names := make([]string, 0, len(gs))
	for _, g := range gs {
		if g.Name != "" {
			names = append(names, g.Name)
		}
	}
	return names
}

type altTitleDTO struct {
	Title   string `json:"title"`
	Country string `json:"iso_3166_1"`
	Type    string `json:"type"`
}

func altTitles(dtos []altTitleDTO) []AlternativeTitle {
	var out []AlternativeTitle
	for _, d := range dtos {
		if strings.TrimSpace(d.Title) != "" {
			out = append(out, AlternativeTitle{Title: d.Title, Country: d.Country, Type: d.Type})
		}
	}
	return out
}
