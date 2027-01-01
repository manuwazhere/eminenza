package tmdb

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

// route serves a body per path and records the queries.
type route struct {
	queries map[string]url.Values
	bodies  map[string]string
	hits    map[string]*atomic.Int32
}

func newRoute(bodies map[string]string) *route {
	r := &route{queries: map[string]url.Values{}, bodies: bodies, hits: map[string]*atomic.Int32{}}
	for p := range bodies {
		r.hits[p] = &atomic.Int32{}
	}
	return r
}

func (r *route) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	p := req.URL.Path[len("/3"):]
	r.queries[p] = req.URL.Query()
	b, ok := r.bodies[p]
	if !ok {
		http.NotFound(w, req)
		return
	}
	r.hits[p].Add(1)
	serveJSON(w, []byte(b))
}

func TestTrendingMixesMoviesAndShowsAndDropsPeople(t *testing.T) {
	rt := newRoute(map[string]string{"/trending/all/week": `{"results":[
		{"id":1,"media_type":"movie","title":"Film","release_date":"2026-05-01","poster_path":"/f.jpg"},
		{"id":2,"media_type":"tv","name":"Serie","first_air_date":"2025-01-01"},
		{"id":3,"media_type":"person","name":"Una persona"}]}`})
	c := newTestClient(t, rt, nil)
	p, err := c.TrendingPage(context.Background(), 1)
	got := p.Results
	if err != nil || len(got) != 2 || got[0].Kind != KindMovie || got[1].Kind != KindShow || got[1].Title != "Serie" || got[1].Year != 2025 {
		t.Fatalf("trending = %+v, %v", got, err)
	}
	if rt.queries["/trending/all/week"].Get("language") != "it-IT" {
		t.Errorf("query = %v", rt.queries["/trending/all/week"])
	}
}

func TestPopularUpcomingAndDiscoverUseTheRegion(t *testing.T) {
	list := `{"results":[{"id":1,"title":"B","release_date":"2026-12-01"},{"id":2,"title":"A","release_date":"2026-11-01"},{"id":3,"title":"Senza data"}]}`
	rt := newRoute(map[string]string{"/movie/popular": list, "/tv/popular": `{"results":[{"id":9,"name":"S"}]}`, "/movie/upcoming": list, "/discover/movie": list, "/discover/tv": `{"results":[]}`})
	c := newTestClient(t, rt, nil)
	ctx := context.Background()

	if _, err := c.PopularPage(ctx, KindMovie, 1); err != nil || rt.queries["/movie/popular"].Get("region") != "IT" {
		t.Errorf("popular movies: %v %v", err, rt.queries["/movie/popular"])
	}
	if got, err := c.PopularPage(ctx, KindShow, 1); err != nil || len(got.Results) != 1 || got.Results[0].Kind != KindShow {
		t.Errorf("popular shows: %+v %v", got, err)
	}
	p, err := c.UpcomingPage(ctx, 1)
	up := p.Results
	if err != nil || up[0].Title != "A" || up[1].Title != "B" || up[2].Title != "Senza data" || rt.queries["/movie/upcoming"].Get("region") != "IT" {
		t.Errorf("upcoming = %+v %v", up, err)
	}
	if _, err := c.DiscoverPage(ctx, KindMovie, DiscoverOptions{Genre: 35, Provider: 8}); err != nil {
		t.Fatal(err)
	}
	q := rt.queries["/discover/movie"]
	if q.Get("with_genres") != "35" || q.Get("with_watch_providers") != "8" || q.Get("watch_region") != "IT" ||
		q.Get("with_watch_monetization_types") != "flatrate" || q.Get("sort_by") != "popularity.desc" {
		t.Errorf("discover query = %v", q)
	}
	// Without provider, no region of watching is sent.
	c.DiscoverPage(ctx, KindShow, DiscoverOptions{Genre: 10765})
	if q := rt.queries["/discover/tv"]; q.Get("with_watch_providers") != "" || q.Get("watch_region") != "" || q.Get("with_genres") != "10765" {
		t.Errorf("discover tv query = %v", q)
	}
	// The best voted of the last years, with a minimum of votes.
	since := time.Date(2018, 6, 1, 0, 0, 0, 0, time.UTC)
	c.DiscoverPage(ctx, KindShow, DiscoverOptions{Genre: 18, Sort: SortVote, MinVotes: 200, Since: since})
	q = rt.queries["/discover/tv"]
	if q.Get("sort_by") != "vote_average.desc" || q.Get("vote_count.gte") != "200" || q.Get("first_air_date.gte") != "2018-06-01" {
		t.Errorf("best tv query = %v", q)
	}
	c.DiscoverPage(ctx, KindMovie, DiscoverOptions{Sort: SortVote, MinVotes: 500, Since: since})
	if q := rt.queries["/discover/movie"]; q.Get("primary_release_date.gte") != "2018-06-01" || q.Get("vote_count.gte") != "500" {
		t.Errorf("best movie query = %v", q)
	}
	// The newest: by date, and only what is out by now. A later page is asked for by number.
	c.clock = func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) }
	c.DiscoverPage(ctx, KindMovie, DiscoverOptions{Sort: SortNewest, MinVotes: 50, Page: 3})
	q = rt.queries["/discover/movie"]
	if q.Get("sort_by") != "primary_release_date.desc" || q.Get("primary_release_date.lte") != "2026-10-30" || q.Get("page") != "3" {
		t.Errorf("newest movie query = %v", q)
	}
	c.DiscoverPage(ctx, KindShow, DiscoverOptions{Sort: SortNewest})
	if q := rt.queries["/discover/tv"]; q.Get("sort_by") != "first_air_date.desc" || q.Get("first_air_date.lte") != "2026-10-30" || q.Get("page") != "" {
		t.Errorf("newest tv query = %v", q)
	}
}

func TestTrendingOfOneKindAndUpcomingDiscover(t *testing.T) {
	rt := newRoute(map[string]string{
		"/trending/movie/week": `{"page":2,"total_pages":5,"results":[{"id":1,"title":"Film","release_date":"2026-05-01","poster_path":"/f.jpg"}]}`,
		"/trending/tv/week":    `{"results":[{"id":2,"name":"Serie","first_air_date":"2025-01-01"}]}`,
		"/discover/movie":      `{"results":[]}`, "/discover/tv": `{"results":[]}`})
	c := newTestClient(t, rt, nil)
	ctx := context.Background()
	p, err := c.TrendingKindPage(ctx, KindMovie, 2)
	if err != nil || len(p.Results) != 1 || p.Results[0].Kind != KindMovie || p.Page != 2 || p.TotalPages != 5 || rt.queries["/trending/movie/week"].Get("page") != "2" {
		t.Fatalf("trending movies = %+v %v %v", p, err, rt.queries["/trending/movie/week"])
	}
	if p, err := c.TrendingKindPage(ctx, KindShow, 1); err != nil || len(p.Results) != 1 || p.Results[0].Kind != KindShow {
		t.Fatalf("trending shows = %+v %v", p, err)
	}
	// What comes out in the next six months, the most popular first; Since is not used for it.
	c.clock = func() time.Time { return time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC) }
	c.DiscoverPage(ctx, KindMovie, DiscoverOptions{Genre: 28, Sort: SortUpcoming, Since: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)})
	q := rt.queries["/discover/movie"]
	if q.Get("sort_by") != "popularity.desc" || q.Get("primary_release_date.gte") != "2026-10-30" || q.Get("primary_release_date.lte") != "2027-04-30" || q.Get("with_genres") != "28" {
		t.Errorf("upcoming movie query = %v", q)
	}
	c.DiscoverPage(ctx, KindShow, DiscoverOptions{Sort: SortUpcoming})
	if q := rt.queries["/discover/tv"]; q.Get("first_air_date.gte") != "2026-10-30" || q.Get("first_air_date.lte") != "2027-04-30" {
		t.Errorf("upcoming tv query = %v", q)
	}
}

func TestGenresAndProvidersAreReadNotHardcoded(t *testing.T) {
	rt := newRoute(map[string]string{
		"/genre/movie/list": `{"genres":[{"id":35,"name":"Commedia"},{"id":878,"name":"Fantascienza"}]}`,
		"/genre/tv/list":    `{"genres":[{"id":35,"name":"Commedia"},{"id":10765,"name":"Sci-Fi & Fantasy"}]}`,
		"/watch/providers/movie": `{"results":[{"provider_id":9,"provider_name":"Amazon Prime Video","logo_path":"/p.jpg","display_priority":3},
			{"provider_id":8,"provider_name":"Netflix","logo_path":"/n.jpg","display_priority":1}]}`,
	})
	c := newTestClient(t, rt, nil)
	ctx := context.Background()
	g, err := c.Genres(ctx, KindShow)
	if err != nil || len(g) != 2 || g[1].ID != 10765 || g[1].Name != "Sci-Fi & Fantasy" {
		t.Errorf("genres = %+v %v", g, err)
	}
	if g, _ := c.Genres(ctx, KindMovie); g[1].ID != 878 {
		t.Errorf("movie genres = %+v", g)
	}
	p, err := c.Providers(ctx, KindMovie)
	if err != nil || len(p) != 2 || p[0].Name != "Netflix" || p[1].ID != 9 || rt.queries["/watch/providers/movie"].Get("watch_region") != "IT" {
		t.Errorf("providers = %+v %v %v", p, err, rt.queries["/watch/providers/movie"])
	}
}

func TestWatchProvidersOfTheRegion(t *testing.T) {
	rt := newRoute(map[string]string{"/movie/192/watch/providers": `{"results":{
		"US":{"flatrate":[{"provider_id":1,"provider_name":"Solo USA"}]},
		"IT":{"link":"https://www.themoviedb.org/movie/192/watch?locale=IT","flatrate":[{"provider_id":8,"provider_name":"Netflix","logo_path":"/n.jpg"}],
		      "rent":[{"provider_id":2,"provider_name":"Apple iTunes"}],"buy":[{"provider_id":2,"provider_name":"Apple iTunes"}]}}}`,
		"/movie/5/watch/providers": `{"results":{"US":{"flatrate":[{"provider_id":1,"provider_name":"Solo USA"}]}}}`})
	c := newTestClient(t, rt, nil)
	a, err := c.WatchProviders(context.Background(), KindMovie, 192)
	if err != nil || len(a.Flatrate) != 1 || a.Flatrate[0].Name != "Netflix" || len(a.Rent) != 1 || len(a.Buy) != 1 || a.Link == "" || !a.Any() {
		t.Errorf("availability = %+v %v", a, err)
	}
	a, err = c.WatchProviders(context.Background(), KindMovie, 5)
	if err != nil || a.Any() {
		t.Errorf("a title with offers only elsewhere: %+v %v", a, err)
	}
}

func TestPersonBiographyFallsBackToEnglish(t *testing.T) {
	var langs []string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := r.URL.Query().Get("language")
		langs = append(langs, lang)
		bio := ""
		if lang == "en-US" {
			bio = "An English biography."
		}
		serveJSON(w, []byte(`{"id":738,"name":"Sean Connery","biography":"`+bio+`","birthday":"1930-08-25","deathday":"2020-10-31","place_of_birth":"Edimburgo","profile_path":"/sc.jpg","known_for_department":"Acting"}`))
	}), nil)
	p, err := c.Person(context.Background(), 738)
	if err != nil || p.Name != "Sean Connery" || p.Biography != "An English biography." || p.BioLanguage != "en-US" || p.Birthday.Year() != 1930 || p.Deathday.Year() != 2020 {
		t.Errorf("person = %+v %v", p, err)
	}
	if len(langs) != 2 || langs[0] != "it-IT" {
		t.Errorf("languages asked = %v", langs)
	}
	// With an Italian biography there is no second call.
	langs = nil
	c2 := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		langs = append(langs, r.URL.Query().Get("language"))
		serveJSON(w, []byte(`{"id":1,"name":"X","biography":"Una biografia."}`))
	}), nil)
	p, _ = c2.Person(context.Background(), 1)
	if p.BioLanguage != "it-IT" || len(langs) != 1 {
		t.Errorf("person = %+v, languages %v", p, langs)
	}
}

func TestPersonCreditsOrderedAndCleaned(t *testing.T) {
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveJSON(w, []byte(`{"cast":[
			{"id":1,"media_type":"movie","title":"Vecchio","release_date":"1986-09-24","character":"William","poster_path":"/v.jpg"},
			{"id":2,"media_type":"movie","title":"Recente","release_date":"2020-01-01","character":"Un tizio"},
			{"id":3,"media_type":"tv","name":"Serie","first_air_date":"2005-01-01","character":"Dottore","episode_count":12},
			{"id":4,"media_type":"tv","name":"Talk show","first_air_date":"2010-01-01","character":"Self","genre_ids":[10767]},
			{"id":5,"media_type":"tv","name":"Ospite","first_air_date":"2011-01-01","character":"Himself"},
			{"id":6,"media_type":"movie","title":"Senza data","character":"Boh"},
			{"id":2,"media_type":"movie","title":"Recente","release_date":"2020-01-01","character":"Doppione"}],
		 "crew":[{"id":7,"media_type":"movie","title":"Diretto","release_date":"1999-01-01","job":"Director"},
		         {"id":8,"media_type":"movie","title":"Prodotto","release_date":"2001-01-01","job":"Producer"}]}`))
	}), nil)
	f, err := c.PersonCredits(context.Background(), 738)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, cr := range f.Cast {
		names = append(names, cr.Title)
	}
	want := []string{"Recente", "Serie", "Vecchio", "Senza data"}
	if len(names) != len(want) {
		t.Fatalf("cast = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("cast = %v, want %v", names, want)
		}
	}
	if f.Cast[1].Kind != KindShow || f.Cast[1].Episodes != 12 || f.Cast[1].Character != "Dottore" || f.Cast[1].Year != 2005 {
		t.Errorf("show credit = %+v", f.Cast[1])
	}
	if len(f.Directed) != 1 || f.Directed[0].Title != "Diretto" {
		t.Errorf("directed = %+v", f.Directed)
	}
}

func TestCacheKeepsListsPersonsAndProviders(t *testing.T) {
	rt := newRoute(map[string]string{
		"/trending/all/week":         `{"results":[{"id":1,"media_type":"movie","title":"F"}]}`,
		"/genre/movie/list":          `{"genres":[]}`,
		"/watch/providers/movie":     `{"results":[]}`,
		"/person/5":                  `{"id":5,"name":"P","biography":"b"}`,
		"/person/5/combined_credits": `{"cast":[],"crew":[]}`,
		"/discover/movie":            `{"results":[]}`,
	})
	c := newTestClient(t, rt, nil)
	now := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	cache := &Cache{Client: c, TTL: 10 * time.Minute, LongTTL: 30 * time.Minute, Now: func() time.Time { return now }}
	ctx := context.Background()
	call := func() {
		cache.TrendingPage(ctx, 1)
		cache.Genres(ctx, KindMovie)
		cache.Providers(ctx, KindMovie)
		cache.Person(ctx, 5)
		cache.PersonCredits(ctx, 5)
		cache.DiscoverPage(ctx, KindMovie, DiscoverOptions{Genre: 1})
	}
	call()
	call()
	for p, n := range rt.hits {
		if n.Load() != 1 {
			t.Errorf("%s asked %d times, want 1 within the lifetime", p, n.Load())
		}
	}
	// Lists renew after 10 minutes, genres and providers only after 30.
	now = now.Add(11 * time.Minute)
	call()
	if rt.hits["/trending/all/week"].Load() != 2 || rt.hits["/person/5"].Load() != 2 {
		t.Errorf("lists were not renewed: trending %d person %d", rt.hits["/trending/all/week"].Load(), rt.hits["/person/5"].Load())
	}
	if rt.hits["/genre/movie/list"].Load() != 1 || rt.hits["/watch/providers/movie"].Load() != 1 {
		t.Errorf("genres or providers renewed too soon")
	}
	now = now.Add(20 * time.Minute)
	call()
	if rt.hits["/genre/movie/list"].Load() != 2 || rt.hits["/watch/providers/movie"].Load() != 2 {
		t.Errorf("genres or providers not renewed after 30 minutes")
	}
}

func TestRecommendationsAndCollection(t *testing.T) {
	rt := newRoute(map[string]string{
		"/movie/192/recommendations": `{"page":1,"total_pages":4,"results":[{"id":5,"title":"Simile","poster_path":"/s.jpg"}]}`,
		"/tv/87108/recommendations":  `{"page":2,"total_pages":2,"results":[{"id":9,"name":"Serie simile","poster_path":"/t.jpg"}]}`,
		"/collection/10":             `{"id":10,"name":"Saga","parts":[{"id":11,"title":"Primo","release_date":"2001-01-01","poster_path":"/1.jpg"},{"id":12,"title":"Secondo","release_date":"2003-01-01"}]}`,
		"/movie/11":                  `{"id":11,"title":"Primo","belongs_to_collection":{"id":10,"name":"Saga"}}`,
		"/movie/12":                  `{"id":12,"title":"Senza saga","belongs_to_collection":null}`,
	})
	c := newTestClient(t, rt, nil)
	ctx := context.Background()
	p, err := c.RecommendationsPage(ctx, KindMovie, 192, 1)
	if err != nil || len(p.Results) != 1 || p.Results[0].Kind != KindMovie || p.Results[0].Title != "Simile" || p.TotalPages != 4 {
		t.Errorf("movie recommendations = %+v %v", p, err)
	}
	p, err = c.RecommendationsPage(ctx, KindShow, 87108, 2)
	if err != nil || p.Results[0].Kind != KindShow || p.Results[0].Title != "Serie simile" || p.Page != 2 || rt.queries["/tv/87108/recommendations"].Get("page") != "2" {
		t.Errorf("show recommendations = %+v %v, query %v", p, err, rt.queries["/tv/87108/recommendations"])
	}
	col, err := c.Collection(ctx, 10)
	if err != nil || col.Name != "Saga" || len(col.Parts) != 2 || col.Parts[0].Kind != KindMovie || col.Parts[0].Year != 2001 {
		t.Errorf("collection = %+v %v", col, err)
	}
	if m, err := c.Movie(ctx, 11); err != nil || m.Collection.ID != 10 || m.Collection.Name != "Saga" {
		t.Errorf("movie with a saga = %+v %v", m.Collection, err)
	}
	if m, err := c.Movie(ctx, 12); err != nil || m.Collection.ID != 0 {
		t.Errorf("movie without a saga = %+v %v", m.Collection, err)
	}
}

// The language and the streaming filters of a discover: the original
// language alone, and the subscriptions of the region on any platform.
func TestDiscoverOriginalLanguageAndStreaming(t *testing.T) {
	rt := newRoute(map[string]string{"/discover/movie": `{"results":[]}`, "/discover/tv": `{"results":[]}`})
	c := newTestClient(t, rt, nil)
	ctx := context.Background()
	c.DiscoverPage(ctx, KindMovie, DiscoverOptions{OriginalLanguage: "it"})
	q := rt.queries["/discover/movie"]
	if q.Get("with_original_language") != "it" || q.Get("watch_region") != "" || q.Get("with_watch_monetization_types") != "" {
		t.Errorf("language query = %v", q)
	}
	c.DiscoverPage(ctx, KindShow, DiscoverOptions{Streaming: true, Sort: SortNewest})
	q = rt.queries["/discover/tv"]
	if q.Get("watch_region") != "IT" || q.Get("with_watch_monetization_types") != "flatrate" || q.Get("with_watch_providers") != "" || q.Get("with_original_language") != "" {
		t.Errorf("streaming query = %v", q)
	}
}

// Every field of DiscoverOptions must be in the cache key: setting any one of
// them alone has to give another key (a field added to the struct and not to
// the key fails here).
func TestDiscoverKeyHasEveryOption(t *testing.T) {
	base := discoverKey(KindMovie, DiscoverOptions{})
	typ := reflect.TypeOf(DiscoverOptions{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		var opts DiscoverOptions
		v := reflect.ValueOf(&opts).Elem().Field(i)
		switch v.Kind() {
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Int, reflect.Int64:
			v.SetInt(2)
		case reflect.String:
			v.SetString("x")
		case reflect.Struct:
			v.Set(reflect.ValueOf(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)))
		default:
			t.Fatalf("field %s has kind %s: teach this test about it", f.Name, v.Kind())
		}
		if discoverKey(KindMovie, opts) == base {
			t.Errorf("DiscoverOptions.%s is not in the cache key", f.Name)
		}
	}
}

// Through the cache, two discovers that differ only by Streaming or by
// OriginalLanguage are two calls to TMDB with two answers.
func TestCacheKeepsApartDiscoversThatDifferByStreamingOrLanguage(t *testing.T) {
	var hits atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		q := r.URL.Query()
		id := 1
		if q.Get("with_watch_monetization_types") != "" {
			id = 2
		}
		if q.Get("with_original_language") != "" {
			id = 3
		}
		serveJSON(w, []byte(fmt.Sprintf(`{"results":[{"id":%d,"title":"T%d"}]}`, id, id)))
	}), nil)
	cache := &Cache{Client: c, TTL: time.Hour, LongTTL: time.Hour}
	ctx := context.Background()
	ids := map[int]bool{}
	for _, o := range []DiscoverOptions{{}, {Streaming: true}, {OriginalLanguage: "it"}} {
		for range 2 { // the second is from the cache
			p, err := cache.DiscoverPage(ctx, KindMovie, o)
			if err != nil || len(p.Results) != 1 {
				t.Fatalf("%+v: %v %v", o, p, err)
			}
			ids[p.Results[0].ID] = true
		}
	}
	if hits.Load() != 3 || len(ids) != 3 {
		t.Errorf("TMDB asked %d times, %d different answers; want 3 and 3", hits.Load(), len(ids))
	}
}
