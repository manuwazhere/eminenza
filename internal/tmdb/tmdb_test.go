package tmdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "tmdb-test-token-abc123"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return b
}

func serveJSON(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

// newTestClient returns a client for h. Rate-limit waits are recorded, not slept.
func newTestClient(t *testing.T, h http.Handler, waits *[]time.Duration) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(Options{Token: testToken, BaseURL: srv.URL + "/3"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.wait = func(_ context.Context, d time.Duration) error {
		if waits != nil {
			*waits = append(*waits, d)
		}
		return nil
	}
	return c
}

func TestSearchMoviesRequestAndResults(t *testing.T) {
	var gotAuth, gotAccept, gotPath string
	var gotQuery url.Values
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotAccept = r.Header.Get("Authorization"), r.Header.Get("Accept")
		gotPath, gotQuery = r.URL.Path, r.URL.Query()
		serveJSON(w, fixture(t, "search_movie.json"))
	}), nil)

	res, err := c.SearchMovies(context.Background(), "  Il nome della rosa & co ", SearchOptions{Year: 1986, Page: 2})
	if err != nil {
		t.Fatalf("SearchMovies: %v", err)
	}
	if gotAuth != "Bearer "+testToken || gotAccept != "application/json" {
		t.Errorf("headers: Authorization=%q Accept=%q", gotAuth, gotAccept)
	}
	if gotPath != "/3/search/movie" {
		t.Errorf("path = %q", gotPath)
	}
	for k, want := range map[string]string{
		"language": "it-IT", "include_adult": "false", "query": "Il nome della rosa & co",
		"year": "1986", "page": "2",
	} {
		if got := gotQuery.Get(k); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}

	// The result without a title is dropped; missing date gives Year 0.
	if len(res) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(res), res)
	}
	r := res[0]
	if r.Kind != KindMovie || r.ID != 11870 || r.Title != "Il nome della rosa" || r.OriginalTitle != "The Name of the Rose" {
		t.Errorf("result 0 = %+v", r)
	}
	if r.Year != 1986 || r.ReleaseDate.Format(time.DateOnly) != "1986-09-24" {
		t.Errorf("date: year=%d release=%v", r.Year, r.ReleaseDate)
	}
	if r.Popularity != 21.5 || r.VoteAverage != 7.7 || r.PosterPath != "/rosa.jpg" {
		t.Errorf("result 0 = %+v", r)
	}
	if res[1].Year != 0 || !res[1].ReleaseDate.IsZero() || res[1].PosterPath != "" {
		t.Errorf("result 1 = %+v", res[1])
	}
}

func TestSearchShowsYearParameter(t *testing.T) {
	var gotQuery url.Values
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		serveJSON(w, fixture(t, "search_tv.json"))
	}), nil)

	res, err := c.SearchShows(context.Background(), "rosa", SearchOptions{Year: 2019})
	if err != nil {
		t.Fatalf("SearchShows: %v", err)
	}
	if gotQuery.Get("first_air_date_year") != "2019" || gotQuery.Has("year") || gotQuery.Has("page") {
		t.Errorf("query = %v", gotQuery)
	}
	if len(res) != 1 || res[0].Kind != KindShow || res[0].Title != "Il nome della rosa" || res[0].Year != 2019 {
		t.Errorf("results = %+v", res)
	}
}

func TestSearchMergesByPopularity(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/search/movie":
			serveJSON(w, fixture(t, "search_movie.json"))
		case "/3/search/tv":
			serveJSON(w, fixture(t, "search_tv.json"))
		default:
			http.NotFound(w, r)
		}
	}), nil)

	res, err := c.Search(context.Background(), "rosa", SearchOptions{})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	var order []string
	for _, r := range res {
		order = append(order, string(r.Kind))
	}
	if got := strings.Join(order, ","); got != "tv,movie,movie" {
		t.Errorf("order = %s, want tv,movie,movie", got)
	}
}

func TestSearchFailsIfEitherSideFails(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/3/search/tv" {
			http.Error(w, `{"status_code":11,"status_message":"Internal error: Something went wrong."}`, http.StatusInternalServerError)
			return
		}
		serveJSON(w, fixture(t, "search_movie.json"))
	}), nil)

	_, err := c.Search(context.Background(), "rosa", SearchOptions{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 500 || apiErr.Code != 11 {
		t.Fatalf("err = %v, want APIError 500/11", err)
	}
}

func TestSearchEmptyQuery(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	}), nil)
	if _, err := c.Search(context.Background(), "   ", SearchOptions{}); err == nil {
		t.Fatal("want error for empty query")
	}
	if calls.Load() != 0 {
		t.Error("empty query reached the server")
	}
}

func TestMovieDetails(t *testing.T) {
	var gotQuery url.Values
	var gotPath string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.Query()
		serveJSON(w, fixture(t, "movie_detail.json"))
	}), nil)

	m, err := c.Movie(context.Background(), 11870)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if gotPath != "/3/movie/11870" || gotQuery.Get("append_to_response") != "external_ids,alternative_titles,translations" || gotQuery.Get("language") != "it-IT" {
		t.Errorf("request: path=%q query=%v", gotPath, gotQuery)
	}
	if m.OverviewLanguage != "it-IT" {
		t.Errorf("OverviewLanguage = %q, want it-IT", m.OverviewLanguage)
	}
	if m.Title != "Il nome della rosa" || m.OriginalTitle != "The Name of the Rose" || m.Runtime != 131 {
		t.Errorf("movie = %+v", m)
	}
	if m.ReleaseDate.Format(time.DateOnly) != "1986-09-24" || m.Year != 1986 {
		t.Errorf("date: %v / %d", m.ReleaseDate, m.Year)
	}
	if got := strings.Join(m.Genres, ","); got != "Dramma,Mistero" {
		t.Errorf("genres = %s", got)
	}
	if m.IMDbID != "tt0091605" {
		t.Errorf("IMDbID = %q", m.IMDbID)
	}
	// The US English translation wins over the British one.
	if m.OriginalLanguage != "en" || m.EnglishTitle != "The Name of the Rose" {
		t.Errorf("OriginalLanguage = %q, EnglishTitle = %q", m.OriginalLanguage, m.EnglishTitle)
	}
	// The blank alternative title is dropped.
	if len(m.AlternativeTitles) != 2 || m.AlternativeTitles[1] != (AlternativeTitle{Title: "Der Name der Rose", Country: "DE"}) {
		t.Errorf("alternative titles = %+v", m.AlternativeTitles)
	}
}

func TestShowDetails(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/tv/1" {
			http.NotFound(w, r)
			return
		}
		serveJSON(w, fixture(t, "tv_detail.json"))
	}), nil)

	s, err := c.Show(context.Background(), 1)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if s.Title != "Il nome della rosa" || s.Year != 2019 || s.EpisodeRuntime != 55 {
		t.Errorf("show = %+v", s)
	}
	if s.TVDBID != 354001 || s.IMDbID != "tt5421602" || s.NumberOfSeasons != 1 || s.NumberOfEpisodes != 8 || s.Status != "Ended" {
		t.Errorf("show ids/counts = %+v", s)
	}
	if len(s.Seasons) != 2 || s.Seasons[1] != (SeasonSummary{Number: 1, Name: "Stagione 1", EpisodeCount: 8, AirDate: parseDate("2019-03-04")}) {
		t.Errorf("seasons = %+v", s.Seasons)
	}
	if len(s.AlternativeTitles) != 1 || s.AlternativeTitles[0].Title != "The Name of the Rose" {
		t.Errorf("alternative titles = %+v", s.AlternativeTitles)
	}
	if s.OriginalLanguage != "it" || s.EnglishTitle != "The Name of the Rose" {
		t.Errorf("OriginalLanguage = %q, EnglishTitle = %q", s.OriginalLanguage, s.EnglishTitle)
	}
}

// Il Gattopardo: "The Leopard" is not among the alternative titles, only in
// the translations, which come with the details in the same request.
func TestShowEnglishTitleFromTranslations(t *testing.T) {
	calls := 0
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/3/tv/225399" || !strings.Contains(r.URL.Query().Get("append_to_response"), "translations") {
			t.Errorf("request %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		serveJSON(w, fixture(t, "tv_detail_gattopardo.json"))
	}), nil)

	s, err := c.Show(context.Background(), 225399)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if calls != 1 {
		t.Errorf("%d requests, want 1", calls)
	}
	for _, a := range s.AlternativeTitles {
		if a.Title == "The Leopard" {
			t.Fatal("fixture should not have the English title among the alternative titles")
		}
	}
	if s.EnglishTitle != "The Leopard" || s.TVDBID != 439776 || s.OriginalLanguage != "it" {
		t.Errorf("EnglishTitle = %q, TVDBID = %d, OriginalLanguage = %q", s.EnglishTitle, s.TVDBID, s.OriginalLanguage)
	}
}

func TestDetailsFallbackLanguage(t *testing.T) {
	var langs []string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := r.URL.Query().Get("language")
		langs = append(langs, lang)
		if lang == "en-US" {
			if r.URL.Query().Has("append_to_response") {
				t.Error("fallback call should not append extra data")
			}
			serveJSON(w, fixture(t, "movie_detail_en.json"))
			return
		}
		serveJSON(w, fixture(t, "movie_detail_no_overview.json"))
	}), nil)

	m, err := c.Movie(context.Background(), 7)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if got := strings.Join(langs, ","); got != "it-IT,en-US" {
		t.Errorf("languages = %s", got)
	}
	if m.OverviewLanguage != "en-US" {
		t.Errorf("OverviewLanguage = %q, want en-US", m.OverviewLanguage)
	}
	if m.Overview != "A small film." || m.Title != "Titolo minore" {
		t.Errorf("movie = %+v (Italian title must be kept, overview from fallback)", m)
	}
}

func TestDetailsFallbackIsBestEffort(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("language") == "en-US" {
			http.Error(w, "boom", http.StatusBadGateway)
			return
		}
		serveJSON(w, fixture(t, "movie_detail_no_overview.json"))
	}), nil)

	m, err := c.Movie(context.Background(), 7)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if m.Title != "Titolo minore" || m.Overview != "" || m.OverviewLanguage != "" {
		t.Errorf("movie = %+v", m)
	}
}

func TestDetailsNoFallbackWhenComplete(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		serveJSON(w, fixture(t, "movie_detail.json"))
	}), nil)
	if _, err := c.Movie(context.Background(), 11870); err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		check  func(t *testing.T, err error)
	}{
		{"unauthorized", 401, `{"status_code":7,"status_message":"Invalid API key"}`, func(t *testing.T, err error) {
			if !errors.Is(err, ErrUnauthorized) {
				t.Errorf("err = %v, want ErrUnauthorized", err)
			}
		}},
		{"not found", 404, `{"status_code":34,"status_message":"The resource you requested could not be found."}`, func(t *testing.T, err error) {
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		}},
		{"server error", 503, `{"status_code":24,"status_message":"Your request to the backend server timed out."}`, func(t *testing.T, err error) {
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != 503 || apiErr.Code != 24 || !strings.Contains(apiErr.Message, "timed out") {
				t.Errorf("err = %v, want APIError 503/24", err)
			}
		}},
		{"non-json error body", 502, `<html>bad gateway</html>`, func(t *testing.T, err error) {
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != 502 {
				t.Errorf("err = %v, want APIError 502", err)
			}
		}},
		{"malformed json", 200, `{"results": [`, func(t *testing.T, err error) {
			if err == nil || !strings.Contains(err.Error(), "decode") {
				t.Errorf("err = %v, want decode error", err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			}), nil)
			_, err := c.SearchMovies(context.Background(), "x", SearchOptions{})
			tt.check(t, err)
			if err != nil && strings.Contains(err.Error(), testToken) {
				t.Errorf("error leaks the token: %v", err)
			}
		})
	}
}

func TestNoToken(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	c, err := New(Options{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ctx := context.Background()
	if _, err := c.Search(ctx, "x", SearchOptions{}); !errors.Is(err, ErrNoToken) {
		t.Errorf("Search err = %v, want ErrNoToken", err)
	}
	if _, err := c.Movie(ctx, 1); !errors.Is(err, ErrNoToken) {
		t.Errorf("Movie err = %v, want ErrNoToken", err)
	}
	if err := c.Check(ctx); !errors.Is(err, ErrNoToken) {
		t.Errorf("Check err = %v, want ErrNoToken", err)
	}
	if errors.Is(ErrNoToken, ErrUnauthorized) {
		t.Error("ErrNoToken and ErrUnauthorized must be distinct")
	}
	if calls.Load() != 0 {
		t.Errorf("%d requests made without a token", calls.Load())
	}
}

func TestRateLimitRetry(t *testing.T) {
	t.Run("retry succeeds", func(t *testing.T) {
		var calls atomic.Int32
		var waits []time.Duration
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			serveJSON(w, fixture(t, "search_tv.json"))
		}), &waits)

		res, err := c.SearchShows(context.Background(), "rosa", SearchOptions{})
		if err != nil || len(res) != 1 {
			t.Fatalf("res=%v err=%v", res, err)
		}
		if calls.Load() != 2 || len(waits) != 1 || waits[0] != 2*time.Second {
			t.Errorf("calls=%d waits=%v", calls.Load(), waits)
		}
	})

	t.Run("second 429 gives an error", func(t *testing.T) {
		var calls atomic.Int32
		c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		}), nil)

		_, err := c.SearchShows(context.Background(), "rosa", SearchOptions{})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != 429 {
			t.Fatalf("err = %v, want APIError 429", err)
		}
		if calls.Load() != 2 {
			t.Errorf("calls = %d, want 2", calls.Load())
		}
	})

	t.Run("long or missing Retry-After is not retried", func(t *testing.T) {
		for _, header := range []string{"", "60", "soon"} {
			var calls atomic.Int32
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if header != "" {
					w.Header().Set("Retry-After", header)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}), nil)
			_, err := c.SearchShows(context.Background(), "rosa", SearchOptions{})
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.Status != 429 || calls.Load() != 1 {
				t.Errorf("Retry-After %q: err=%v calls=%d", header, err, calls.Load())
			}
		}
	})
}

func TestContextCanceled(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.SearchMovies(ctx, "x", SearchOptions{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want DeadlineExceeded", err)
	}
}

func TestDefaultTimeout(t *testing.T) {
	c, err := New(Options{Token: testToken})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.http.Timeout != defaultTimeout || defaultTimeout <= 0 {
		t.Errorf("timeout = %v", c.http.Timeout)
	}
}

func TestResponseTooLarge(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results":[],"pad":"`))
		w.Write([]byte(strings.Repeat("a", maxBodySize)))
		w.Write([]byte(`"}`))
	}), nil)
	_, err := c.SearchMovies(context.Background(), "x", SearchOptions{})
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("err = %v, want size error", err)
	}
}

func TestCheck(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/configuration" {
			http.NotFound(w, r)
			return
		}
		serveJSON(w, []byte(`{"images":{"secure_base_url":"https://image.tmdb.org/t/p/"}}`))
	}), nil)
	if err := c.Check(context.Background()); err != nil {
		t.Errorf("Check: %v", err)
	}
}

func TestNewInvalidURL(t *testing.T) {
	for _, u := range []string{"api.themoviedb.org", "http://"} {
		if _, err := New(Options{Token: testToken, BaseURL: u}); err == nil {
			t.Errorf("New(%q) succeeded, want error", u)
		}
	}
}

func TestImageURL(t *testing.T) {
	if got := ImageURL("/abc.jpg", PosterLarge); got != "https://image.tmdb.org/t/p/w500/abc.jpg" {
		t.Errorf("ImageURL = %q", got)
	}
	if got := ImageURL("/abc.jpg", ""); got != "https://image.tmdb.org/t/p/w342/abc.jpg" {
		t.Errorf("default size: %q", got)
	}
	if got := ImageURL("", PosterLarge); got != "" {
		t.Errorf("empty path: %q", got)
	}
}

func TestSeason(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/tv/42/season/1" || r.URL.Query().Get("language") != "it-IT" {
			http.NotFound(w, r)
			return
		}
		serveJSON(w, fixture(t, "season.json"))
	}), nil)

	s, err := c.Season(context.Background(), 42, 1)
	if err != nil {
		t.Fatalf("Season: %v", err)
	}
	if s.Number != 1 || len(s.Episodes) != 5 || s.Episodes[1].Name != "Due" || s.Episodes[2].Runtime != 48 {
		t.Errorf("season = %+v", s)
	}
	if got := s.Runtime(); got != 52 {
		t.Errorf("Runtime = %d, want the most common one, 52", got)
	}
	day := func(d string) time.Time { return parseDate(d) }
	if n := len(s.Aired(day("2024-03-10"))); n != 2 {
		t.Errorf("aired on 10 March = %d, want 2", n)
	}
	if n := len(s.Aired(day("2024-04-01"))); n != 4 {
		t.Errorf("aired on 1 April = %d, want 4 (episode 5 has no date)", n)
	}
	if s.Complete(day("2024-04-01")) {
		t.Error("a season with an undated episode is not complete")
	}
	s.Episodes = s.Episodes[:4]
	if s.Complete(day("2024-03-10")) || !s.Complete(day("2024-03-22")) {
		t.Error("Complete: want false before the last episode aired, true on its day")
	}
	if (Season{}).Complete(day("2030-01-01")) || (Season{}).Runtime() != 0 {
		t.Error("an empty season is not complete and has no runtime")
	}
}

func TestSeasonErrors(t *testing.T) {
	c := newTestClient(t, http.NotFoundHandler(), nil)
	if _, err := c.Season(context.Background(), 1, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestEpisodeGroups(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/tv/720/episode_groups":
			serveJSON(w, fixture(t, "episode_groups_720.json"))
		case "/3/tv/episode_group/6b0a958b44b801d1f3d117a7":
			serveJSON(w, fixture(t, "episode_group_joined_it.json"))
		case "/3/tv/episode_group/shuffled":
			serveJSON(w, []byte(`{"id":"shuffled","name":"S","type":2,"groups":[
				{"order":2,"episodes":[{"season_number":2,"episode_number":1,"order":0,"name":"C"}]},
				{"order":1,"episodes":[{"season_number":1,"episode_number":2,"order":1,"name":"B"},
					{"season_number":1,"episode_number":1,"order":0,"name":"A","air_date":"1987-09-18"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}), nil)
	ctx := context.Background()

	gs, err := c.EpisodeGroups(ctx, 720)
	if err != nil {
		t.Fatalf("EpisodeGroups: %v", err)
	}
	if len(gs) != 3 || gs[0] != (GroupSummary{ID: "6b0a958b44b801d1f3d117a7", Name: "Joined Order", Type: 1, EpisodeCount: 101, GroupCount: 4}) {
		t.Errorf("groups = %+v", gs)
	}

	g, err := c.EpisodeGroup(ctx, "6b0a958b44b801d1f3d117a7")
	if err != nil {
		t.Fatalf("EpisodeGroup: %v", err)
	}
	if g.Name != "Joined Order" || g.Type != 1 || len(g.Episodes) != 101 {
		t.Fatalf("group = %s type %d, %d episodes", g.Name, g.Type, len(g.Episodes))
	}
	if e := g.Episodes[50]; e.Season != 1 || e.Number != 51 || e.Name != "Lo specchio magico" {
		t.Errorf("absolute 51 = %+v", e)
	}
	if e := g.Episodes[66]; e.Season != 2 || e.Number != 1 {
		t.Errorf("absolute 67 = %+v, want S02E01", e)
	}

	g, err = c.EpisodeGroup(ctx, "shuffled")
	if err != nil {
		t.Fatalf("EpisodeGroup: %v", err)
	}
	var got []string
	for _, e := range g.Episodes {
		got = append(got, e.Name)
	}
	if strings.Join(got, ",") != "A,B,C" || g.Episodes[0].AirDate != "1987-09-18" {
		t.Errorf("order = %v (%+v), want A,B,C by the groups' and episodes' order", got, g.Episodes)
	}

	if _, err := c.EpisodeGroup(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing group: err = %v, want ErrNotFound", err)
	}
}

func TestSeasonIn(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/tv/42/season/1" || r.URL.Query().Get("language") != "en-US" {
			http.NotFound(w, r)
			return
		}
		serveJSON(w, fixture(t, "season.json"))
	}), nil)
	if s, err := c.SeasonIn(context.Background(), 42, 1, "en-US"); err != nil || len(s.Episodes) != 5 {
		t.Fatalf("SeasonIn = %+v, %v", s, err)
	}
	if _, err := c.Season(context.Background(), 42, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Season without a language asks it-IT: err = %v, want ErrNotFound here", err)
	}
}
