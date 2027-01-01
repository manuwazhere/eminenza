package tmdb

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// SearchOptions refines a search.
type SearchOptions struct {
	Year int // release year (first air year for shows); 0 for any
	Page int // 1-based; 0 means the first page
}

// resultDTO is a movie or a show as the lists and the searches of TMDB give it.
type resultDTO struct {
	ID            int     `json:"id"`
	MediaType     string  `json:"media_type"` // only in mixed lists such as trending
	Title         string  `json:"title"`
	Name          string  `json:"name"`
	OriginalTitle string  `json:"original_title"`
	OriginalName  string  `json:"original_name"`
	Overview      string  `json:"overview"`
	PosterPath    string  `json:"poster_path"`
	BackdropPath  string  `json:"backdrop_path"`
	ReleaseDate   string  `json:"release_date"`
	FirstAirDate  string  `json:"first_air_date"`
	Popularity    float64 `json:"popularity"`
	VoteAverage   float64 `json:"vote_average"`
	VoteCount     int     `json:"vote_count"`
	OriginalLang  string  `json:"original_language"`
}

type searchDTO struct {
	Results    []resultDTO `json:"results"`
	Page       int         `json:"page"`
	TotalPages int         `json:"total_pages"`
}

// resultOf converts a result of kind; mixed lists name the kind in each
// result, and what is neither a movie nor a show (a person) gives false.
func resultOf(kind Kind, r resultDTO) (SearchResult, bool) {
	if r.MediaType != "" {
		kind = Kind(r.MediaType)
	}
	if !kind.Valid() {
		return SearchResult{}, false
	}
	title, original, date := r.Title, r.OriginalTitle, r.ReleaseDate
	if kind == KindShow {
		title, original, date = r.Name, r.OriginalName, r.FirstAirDate
	}
	if strings.TrimSpace(title) == "" {
		return SearchResult{}, false
	}
	released := parseDate(date)
	return SearchResult{
		Kind: kind, ID: r.ID, Title: title, OriginalTitle: original, Overview: r.Overview, PosterPath: r.PosterPath, BackdropPath: r.BackdropPath,
		ReleaseDate: released, Year: yearOf(released), Popularity: r.Popularity, VoteAverage: r.VoteAverage,
		VoteCount: r.VoteCount, OriginalLanguage: r.OriginalLang,
	}, true
}

func resultsOf(kind Kind, dtos []resultDTO) []SearchResult {
	out := make([]SearchResult, 0, len(dtos))
	for _, r := range dtos {
		if res, ok := resultOf(kind, r); ok {
			out = append(out, res)
		}
	}
	return out
}

// SearchMovies searches movies by title.
func (c *Client) SearchMovies(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	return c.search(ctx, KindMovie, query, opts)
}

// SearchShows searches TV shows by title.
func (c *Client) SearchShows(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	return c.search(ctx, KindShow, query, opts)
}

// Search searches movies and TV shows concurrently and returns the merged
// results, most popular first.
func (c *Client) Search(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	var (
		wg           sync.WaitGroup
		movies, tv   []SearchResult
		errMov, errT error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		movies, errMov = c.SearchMovies(ctx, query, opts)
	}()
	go func() {
		defer wg.Done()
		tv, errT = c.SearchShows(ctx, query, opts)
	}()
	wg.Wait()
	if err := errors.Join(errMov, errT); err != nil {
		return nil, err
	}

	all := append(movies, tv...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Popularity > all[j].Popularity })
	return all, nil
}

func (c *Client) search(ctx context.Context, kind Kind, query string, opts SearchOptions) ([]SearchResult, error) {
	p, err := c.SearchPage(ctx, kind, query, opts)
	return p.Results, err
}

// SearchPage searches one kind of title and returns the page opts.Page asked
// for (the first by default) with the number of pages TMDB has.
func (c *Client) SearchPage(ctx context.Context, kind Kind, query string, opts SearchOptions) (SearchPage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return SearchPage{}, errors.New("search query must not be empty")
	}
	q := url.Values{
		"query":         {query},
		"include_adult": {"false"},
	}
	if kind == KindMovie {
		q.Set("region", c.region) // the release dates and the ranking of the region
	}
	if opts.Page > 1 {
		q.Set("page", strconv.Itoa(opts.Page))
	}
	if opts.Year > 0 {
		if kind == KindMovie {
			q.Set("year", strconv.Itoa(opts.Year))
		} else {
			q.Set("first_air_date_year", strconv.Itoa(opts.Year))
		}
	}

	var dto searchDTO
	if err := c.get(ctx, "search/"+string(kind), q, "", &dto); err != nil {
		return SearchPage{}, fmt.Errorf("search tmdb %s: %w", kind, err)
	}

	results := resultsOf(kind, dto.Results)
	return SearchPage{Results: results, Page: max(dto.Page, 1), TotalPages: dto.TotalPages}, nil
}
