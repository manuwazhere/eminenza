package tmdb

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Default lifetimes of cached answers: lists and details change slowly,
// and every page of the interface would otherwise ask TMDB again.
const (
	DefaultTTL     = 10 * time.Minute // searches, details, credits, videos, lists
	DefaultLongTTL = 30 * time.Minute // genres and configuration
	maxCached      = 1000
)

// Cache keeps the answers of a Client in memory for a few minutes, so that
// the same question within the lifetime is not asked of TMDB twice, and
// several pages asking at once make one call. Errors are never kept. It is
// safe for concurrent use.
type Cache struct {
	Client  *Client
	TTL     time.Duration // 0 = DefaultTTL
	LongTTL time.Duration // 0 = DefaultLongTTL
	Now     func() time.Time

	mu       sync.Mutex
	entries  map[string]cacheEntry
	inflight map[string]*flight
}

type cacheEntry struct {
	value   any
	expires time.Time
}

type flight struct {
	done  chan struct{}
	value any
	err   error
}

func (c *Cache) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Cache) ttl() time.Duration {
	if c.TTL > 0 {
		return c.TTL
	}
	return DefaultTTL
}

func (c *Cache) longTTL() time.Duration {
	if c.LongTTL > 0 {
		return c.LongTTL
	}
	return DefaultLongTTL
}

// cached returns the kept value for key, or calls fn once (also for callers
// that ask meanwhile) and keeps its answer for ttl.
func cached[T any](ctx context.Context, c *Cache, key string, ttl time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && c.now().Before(e.expires) {
		c.mu.Unlock()
		return e.value.(T), nil
	}
	if f, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
			return zero, ctx.Err()
		}
		if f.err != nil {
			return zero, f.err
		}
		return f.value.(T), nil
	}
	f := &flight{done: make(chan struct{})}
	if c.inflight == nil {
		c.inflight = map[string]*flight{}
	}
	c.inflight[key] = f
	c.mu.Unlock()

	// The call is not tied to the context of the first caller: others may be
	// waiting for it. The client has its own timeout.
	v, err := fn(context.WithoutCancel(ctx))
	c.mu.Lock()
	delete(c.inflight, key)
	if err == nil {
		if c.entries == nil || len(c.entries) >= maxCached {
			c.sweep()
		}
		c.entries[key] = cacheEntry{value: v, expires: c.now().Add(ttl)}
	}
	c.mu.Unlock()
	f.value, f.err = v, err
	close(f.done)
	return v, err
}

// sweep drops the expired entries, all of them if that is not enough.
func (c *Cache) sweep() {
	if c.entries == nil {
		c.entries = map[string]cacheEntry{}
		return
	}
	now := c.now()
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) >= maxCached {
		c.entries = map[string]cacheEntry{}
	}
}

func key(parts ...any) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteByte('|')
		}
		fmt.Fprint(&b, p)
	}
	return b.String()
}

// Search is Client.Search, kept.
func (c *Cache) Search(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	return cached(ctx, c, key("search", strings.ToLower(strings.TrimSpace(query)), opts.Year, opts.Page), c.ttl(),
		func(ctx context.Context) ([]SearchResult, error) { return c.Client.Search(ctx, query, opts) })
}

// SearchMovies is Client.SearchMovies, kept.
func (c *Cache) SearchMovies(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	return cached(ctx, c, key("searchmovies", strings.ToLower(strings.TrimSpace(query)), opts.Year, opts.Page), c.ttl(),
		func(ctx context.Context) ([]SearchResult, error) { return c.Client.SearchMovies(ctx, query, opts) })
}

// SearchShows is Client.SearchShows, kept.
func (c *Cache) SearchShows(ctx context.Context, query string, opts SearchOptions) ([]SearchResult, error) {
	return cached(ctx, c, key("searchshows", strings.ToLower(strings.TrimSpace(query)), opts.Year, opts.Page), c.ttl(),
		func(ctx context.Context) ([]SearchResult, error) { return c.Client.SearchShows(ctx, query, opts) })
}

// Movie is Client.Movie, kept.
func (c *Cache) Movie(ctx context.Context, id int) (Movie, error) {
	return cached(ctx, c, key("movie", id), c.ttl(),
		func(ctx context.Context) (Movie, error) { return c.Client.Movie(ctx, id) })
}

// Show is Client.Show, kept.
func (c *Cache) Show(ctx context.Context, id int) (Show, error) {
	return cached(ctx, c, key("show", id), c.ttl(),
		func(ctx context.Context) (Show, error) { return c.Client.Show(ctx, id) })
}

// Season is Client.Season, kept.
func (c *Cache) Season(ctx context.Context, id, number int) (Season, error) {
	return cached(ctx, c, key("season", id, strconv.Itoa(number)), c.ttl(),
		func(ctx context.Context) (Season, error) { return c.Client.Season(ctx, id, number) })
}

// SeasonIn is Client.SeasonIn, kept.
func (c *Cache) SeasonIn(ctx context.Context, id, number int, lang string) (Season, error) {
	return cached(ctx, c, key("season", id, strconv.Itoa(number), lang), c.ttl(),
		func(ctx context.Context) (Season, error) { return c.Client.SeasonIn(ctx, id, number, lang) })
}

// EpisodeGroups is Client.EpisodeGroups, kept longer: groups change rarely.
func (c *Cache) EpisodeGroups(ctx context.Context, id int) ([]GroupSummary, error) {
	return cached(ctx, c, key("episode-groups", id), c.longTTL(),
		func(ctx context.Context) ([]GroupSummary, error) { return c.Client.EpisodeGroups(ctx, id) })
}

// EpisodeGroup is Client.EpisodeGroup, kept longer.
func (c *Cache) EpisodeGroup(ctx context.Context, gid string) (EpisodeGroup, error) {
	return cached(ctx, c, key("episode-group", gid), c.longTTL(),
		func(ctx context.Context) (EpisodeGroup, error) { return c.Client.EpisodeGroup(ctx, gid) })
}

// Credits is Client.Credits, kept.
func (c *Cache) Credits(ctx context.Context, kind Kind, id int) (Credits, error) {
	return cached(ctx, c, key("credits", kind, id), c.ttl(),
		func(ctx context.Context) (Credits, error) { return c.Client.Credits(ctx, kind, id) })
}

// Videos is Client.Videos, kept.
func (c *Cache) Videos(ctx context.Context, kind Kind, id int) ([]Video, error) {
	return cached(ctx, c, key("videos", kind, id), c.ttl(),
		func(ctx context.Context) ([]Video, error) { return c.Client.Videos(ctx, kind, id) })
}

// Backdrops is Client.Backdrops, kept.
func (c *Cache) Backdrops(ctx context.Context, kind Kind, id int) ([]Image, error) {
	return cached(ctx, c, key("backdrops", kind, id), c.longTTL(),
		func(ctx context.Context) ([]Image, error) { return c.Client.Backdrops(ctx, kind, id) })
}

// Language is the language of the client.
func (c *Cache) Language() string { return c.Client.Language() }

// SearchPage is Client.SearchPage, kept.
func (c *Cache) SearchPage(ctx context.Context, kind Kind, query string, opts SearchOptions) (SearchPage, error) {
	return cached(ctx, c, key("searchpage", kind, strings.ToLower(strings.TrimSpace(query)), opts.Year, max(opts.Page, 1)), c.ttl(),
		func(ctx context.Context) (SearchPage, error) { return c.Client.SearchPage(ctx, kind, query, opts) })
}

// TrendingPage is Client.TrendingPage, kept.
func (c *Cache) TrendingPage(ctx context.Context, page int) (Page, error) {
	return cached(ctx, c, key("trending", max(page, 1)), c.ttl(),
		func(ctx context.Context) (Page, error) { return c.Client.TrendingPage(ctx, page) })
}

// TrendingKindPage is Client.TrendingKindPage, kept.
func (c *Cache) TrendingKindPage(ctx context.Context, kind Kind, page int) (Page, error) {
	return cached(ctx, c, key("trending", kind, max(page, 1)), c.ttl(),
		func(ctx context.Context) (Page, error) { return c.Client.TrendingKindPage(ctx, kind, page) })
}

// PopularPage is Client.PopularPage, kept.
func (c *Cache) PopularPage(ctx context.Context, kind Kind, page int) (Page, error) {
	return cached(ctx, c, key("popular", kind, max(page, 1)), c.ttl(),
		func(ctx context.Context) (Page, error) { return c.Client.PopularPage(ctx, kind, page) })
}

// UpcomingPage is Client.UpcomingPage, kept.
func (c *Cache) UpcomingPage(ctx context.Context, page int) (Page, error) {
	return cached(ctx, c, key("upcoming", max(page, 1)), c.ttl(),
		func(ctx context.Context) (Page, error) { return c.Client.UpcomingPage(ctx, page) })
}

// DiscoverPage is Client.DiscoverPage, kept.
func (c *Cache) DiscoverPage(ctx context.Context, kind Kind, opts DiscoverOptions) (Page, error) {
	return cached(ctx, c, discoverKey(kind, opts), c.ttl(),
		func(ctx context.Context) (Page, error) { return c.Client.DiscoverPage(ctx, kind, opts) })
}

// discoverKey is the cache key of a discover: every field of DiscoverOptions
// that changes the answer is in it (TestDiscoverKeyHasEveryOption fails if one
// is added to the struct and left out here).
func discoverKey(kind Kind, opts DiscoverOptions) string {
	return key("discover", kind, opts.Genre, opts.Provider, opts.Streaming, opts.OriginalLanguage,
		int(opts.Sort), opts.MinVotes, opts.Since.Unix(), max(opts.Page, 1))
}

// RecommendationsPage is Client.RecommendationsPage, kept.
func (c *Cache) RecommendationsPage(ctx context.Context, kind Kind, id, page int) (Page, error) {
	return cached(ctx, c, key("recommendations", kind, id, max(page, 1)), c.ttl(),
		func(ctx context.Context) (Page, error) { return c.Client.RecommendationsPage(ctx, kind, id, page) })
}

// Collection is Client.Collection, kept.
func (c *Cache) Collection(ctx context.Context, id int) (Collection, error) {
	return cached(ctx, c, key("collection", id), c.ttl(),
		func(ctx context.Context) (Collection, error) { return c.Client.Collection(ctx, id) })
}

// Genres is Client.Genres, kept for the long lifetime.
func (c *Cache) Genres(ctx context.Context, kind Kind) ([]Genre, error) {
	return cached(ctx, c, key("genres", kind), c.longTTL(),
		func(ctx context.Context) ([]Genre, error) { return c.Client.Genres(ctx, kind) })
}

// Providers is Client.Providers, kept for the long lifetime.
func (c *Cache) Providers(ctx context.Context, kind Kind) ([]Provider, error) {
	return cached(ctx, c, key("providers", kind), c.longTTL(),
		func(ctx context.Context) ([]Provider, error) { return c.Client.Providers(ctx, kind) })
}

// WatchProviders is Client.WatchProviders, kept.
func (c *Cache) WatchProviders(ctx context.Context, kind Kind, id int) (Availability, error) {
	return cached(ctx, c, key("watch", kind, id), c.ttl(),
		func(ctx context.Context) (Availability, error) { return c.Client.WatchProviders(ctx, kind, id) })
}

// Person is Client.Person, kept.
func (c *Cache) Person(ctx context.Context, id int) (Person, error) {
	return cached(ctx, c, key("person", id), c.ttl(),
		func(ctx context.Context) (Person, error) { return c.Client.Person(ctx, id) })
}

// PersonCredits is Client.PersonCredits, kept.
func (c *Cache) PersonCredits(ctx context.Context, id int) (Filmography, error) {
	return cached(ctx, c, key("personcredits", id), c.ttl(),
		func(ctx context.Context) (Filmography, error) { return c.Client.PersonCredits(ctx, id) })
}
