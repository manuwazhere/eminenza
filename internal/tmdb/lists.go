package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Page is a page of a list of titles.
type Page struct {
	Results    []SearchResult
	Page       int
	TotalPages int
}

// listPage reads a page of a list of titles from path; page 0 is the first.
func (c *Client) listPage(ctx context.Context, kind Kind, path string, q url.Values, page int) (Page, error) {
	if q == nil {
		q = url.Values{}
	}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	var dto searchDTO
	if err := c.get(ctx, path, q, "", &dto); err != nil {
		return Page{}, fmt.Errorf("get tmdb %s: %w", path, err)
	}
	return Page{Results: resultsOf(kind, dto.Results), Page: max(dto.Page, 1), TotalPages: dto.TotalPages}, nil
}

// TrendingPage returns a page of the movies and shows people watch this week.
func (c *Client) TrendingPage(ctx context.Context, page int) (Page, error) {
	return c.listPage(ctx, "", "trending/all/week", nil, page)
}

// TrendingKindPage returns a page of the movies or the shows people watch
// this week: the trending list of one kind, not the mixed one.
func (c *Client) TrendingKindPage(ctx context.Context, kind Kind, page int) (Page, error) {
	return c.listPage(ctx, kind, "trending/"+string(kind)+"/week", nil, page)
}

// PopularPage returns a page of the popular movies or shows (for movies, in the region).
func (c *Client) PopularPage(ctx context.Context, kind Kind, page int) (Page, error) {
	q := url.Values{}
	if kind == KindMovie {
		q.Set("region", c.region)
	}
	return c.listPage(ctx, kind, string(kind)+"/popular", q, page)
}

// UpcomingPage returns a page of the movies that come out soon in the
// region, the nearest release first within the page.
func (c *Client) UpcomingPage(ctx context.Context, page int) (Page, error) {
	p, err := c.listPage(ctx, KindMovie, "movie/upcoming", url.Values{"region": {c.region}}, page)
	if err != nil {
		return Page{}, err
	}
	sort.SliceStable(p.Results, func(i, j int) bool {
		a, b := p.Results[i].ReleaseDate, p.Results[j].ReleaseDate
		if a.IsZero() != b.IsZero() {
			return !a.IsZero()
		}
		return a.Before(b)
	})
	return p, nil
}

// RecommendationsPage returns a page of the titles TMDB recommends to who
// liked a movie or a show.
func (c *Client) RecommendationsPage(ctx context.Context, kind Kind, id, page int) (Page, error) {
	return c.listPage(ctx, kind, string(kind)+"/"+strconv.Itoa(id)+"/recommendations", nil, page)
}

// Collection returns a saga with its movies, in the order TMDB gives.
func (c *Client) Collection(ctx context.Context, id int) (Collection, error) {
	var dto struct {
		ID    int         `json:"id"`
		Name  string      `json:"name"`
		Parts []resultDTO `json:"parts"`
	}
	if err := c.get(ctx, "collection/"+strconv.Itoa(id), nil, "", &dto); err != nil {
		return Collection{}, fmt.Errorf("get tmdb collection %d: %w", id, err)
	}
	return Collection{ID: dto.ID, Name: dto.Name, Parts: resultsOf(KindMovie, dto.Parts)}, nil
}

// DiscoverSort is how a discover is ordered.
type DiscoverSort int

const (
	SortPopularity DiscoverSort = iota // the most popular first
	SortVote                           // the best voted first (needs MinVotes)
	SortNewest                         // the most recent first (only what is out already)
	SortUpcoming                       // what comes out in the next months, the most popular first
)

// upcomingMonths is how far ahead SortUpcoming looks.
const upcomingMonths = 6

// DiscoverOptions narrows a discover: a genre and/or a streaming platform in
// the region.
type DiscoverOptions struct {
	Genre    int // genre id of the kind; 0 for any
	Provider int // watch provider id; 0 for any
	// Streaming: only what is in a subscription (flatrate) on any platform
	// in the region; Provider narrows it to one.
	Streaming bool
	// OriginalLanguage: only titles in this original language ("it");
	// empty for any.
	OriginalLanguage string
	// Sort orders the titles. A title with few votes can have a perfect
	// average, so SortVote needs MinVotes.
	Sort     DiscoverSort
	MinVotes int       // only titles with at least this many votes
	Since    time.Time // only titles released on or after this day; zero for any
	Page     int       // 1-based; 0 is the first
}

// DiscoverPage returns a page of the titles of a kind that have the genre
// and are on the platform (a subscription: flatrate) in the region, in the
// order of opts.Sort.
func (c *Client) DiscoverPage(ctx context.Context, kind Kind, opts DiscoverOptions) (Page, error) {
	dateField := "primary_release_date"
	if kind == KindShow {
		dateField = "first_air_date"
	}
	q := url.Values{"sort_by": {"popularity.desc"}, "include_adult": {"false"}}
	switch opts.Sort {
	case SortVote:
		q.Set("sort_by", "vote_average.desc")
	case SortNewest:
		q.Set("sort_by", dateField+".desc")
		q.Set(dateField+".lte", c.now().Format("2006-01-02")) // not what is not out yet
	case SortUpcoming:
		// from today to a few months ahead, the most awaited first: by date the page would be full of what nobody knows yet
		q.Set(dateField+".gte", c.now().Format("2006-01-02"))
		q.Set(dateField+".lte", c.now().AddDate(0, upcomingMonths, 0).Format("2006-01-02"))
	}
	if opts.MinVotes > 0 {
		q.Set("vote_count.gte", strconv.Itoa(opts.MinVotes))
	}
	if !opts.Since.IsZero() && opts.Sort != SortUpcoming {
		q.Set(dateField+".gte", opts.Since.Format("2006-01-02"))
	}
	if opts.Genre > 0 {
		q.Set("with_genres", strconv.Itoa(opts.Genre))
	}
	if opts.Provider > 0 || opts.Streaming {
		if opts.Provider > 0 {
			q.Set("with_watch_providers", strconv.Itoa(opts.Provider))
		}
		q.Set("watch_region", c.region)
		q.Set("with_watch_monetization_types", "flatrate")
	}
	if opts.OriginalLanguage != "" {
		q.Set("with_original_language", opts.OriginalLanguage)
	}
	if kind == KindMovie {
		q.Set("region", c.region)
	}
	return c.listPage(ctx, kind, "discover/"+string(kind), q, opts.Page)
}

// Genre is a genre of movies or of shows (the ids are not the same).
type Genre struct {
	ID   int
	Name string
}

// Genres returns the genres of a kind, named in the language of the client.
func (c *Client) Genres(ctx context.Context, kind Kind) ([]Genre, error) {
	var dto struct {
		Genres []struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		} `json:"genres"`
	}
	if err := c.get(ctx, "genre/"+string(kind)+"/list", nil, "", &dto); err != nil {
		return nil, fmt.Errorf("get tmdb %s genres: %w", kind, err)
	}
	out := make([]Genre, 0, len(dto.Genres))
	for _, g := range dto.Genres {
		out = append(out, Genre{ID: g.ID, Name: g.Name})
	}
	return out, nil
}

// Provider is a streaming platform.
type Provider struct {
	ID       int
	Name     string
	LogoPath string // an image path for ImageURL
	Priority int    // display priority in the region: lower is more prominent
}

type providerDTO struct {
	ID       int    `json:"provider_id"`
	Name     string `json:"provider_name"`
	LogoPath string `json:"logo_path"`
	Priority int    `json:"display_priority"`
}

func providersOf(dtos []providerDTO) []Provider {
	out := make([]Provider, 0, len(dtos))
	for _, p := range dtos {
		out = append(out, Provider{ID: p.ID, Name: p.Name, LogoPath: p.LogoPath, Priority: p.Priority})
	}
	return out
}

// Providers returns the streaming platforms TMDB knows in the region for a
// kind, the ones on top of the list first.
func (c *Client) Providers(ctx context.Context, kind Kind) ([]Provider, error) {
	var dto struct {
		Results []providerDTO `json:"results"`
	}
	if err := c.get(ctx, "watch/providers/"+string(kind), url.Values{"watch_region": {c.region}}, "", &dto); err != nil {
		return nil, fmt.Errorf("get tmdb %s watch providers: %w", kind, err)
	}
	out := providersOf(dto.Results)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Priority < out[j].Priority })
	return out, nil
}

// Availability is where a title can be watched in the region.
type Availability struct {
	Flatrate []Provider // in a subscription
	Rent     []Provider
	Buy      []Provider
	Link     string // the page of TMDB (JustWatch) with the offers
}

// Any reports whether there is any offer.
func (a Availability) Any() bool { return len(a.Flatrate)+len(a.Rent)+len(a.Buy) > 0 }

// WatchProviders returns where a movie or a show can be watched in the
// region. The data is JustWatch's, and must be credited.
func (c *Client) WatchProviders(ctx context.Context, kind Kind, id int) (Availability, error) {
	var dto struct {
		Results map[string]struct {
			Link     string        `json:"link"`
			Flatrate []providerDTO `json:"flatrate"`
			Rent     []providerDTO `json:"rent"`
			Buy      []providerDTO `json:"buy"`
		} `json:"results"`
	}
	path := string(kind) + "/" + strconv.Itoa(id) + "/watch/providers"
	if err := c.get(ctx, path, nil, "", &dto); err != nil {
		return Availability{}, fmt.Errorf("get tmdb %s %d watch providers: %w", kind, id, err)
	}
	r := dto.Results[strings.ToUpper(c.region)]
	return Availability{Flatrate: providersOf(r.Flatrate), Rent: providersOf(r.Rent), Buy: providersOf(r.Buy), Link: r.Link}, nil
}
