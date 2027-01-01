package tmdb

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The cast of a show is that of all its seasons: who left before the last one is
// there, by the billing order and with the part of more episodes.
func TestCreditsOfAShow(t *testing.T) {
	var paths []string
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		serveJSON(w, []byte(`{"cast":[{"id":2,"name":"Evan Rachel Wood","order":1,"roles":[{"character":"Dolores","episode_count":28},{"character":"Christina","episode_count":8}]},
			{"id":1,"name":"Anthony Hopkins","order":0,"roles":[{"character":"Arnold","episode_count":1},{"character":"Robert Ford","episode_count":14}]},{"id":3,"name":"Nessuno","order":2,"roles":[]}]}`))
	}), nil)
	got, err := c.Credits(context.Background(), KindShow, 63247)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "/3/tv/63247/aggregate_credits" {
		t.Errorf("asked %v", paths)
	}
	want := []CastMember{{ID: 1, Name: "Anthony Hopkins", Character: "Robert Ford"}, {ID: 2, Name: "Evan Rachel Wood", Character: "Dolores"}, {ID: 3, Name: "Nessuno"}}
	if !slices.Equal(got.Cast, want) {
		t.Errorf("%+v", got.Cast)
	}
}

func TestCredits(t *testing.T) {
	var gotPath string
	var gotQuery url.Values
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.Query()
		serveJSON(w, []byte(`{"cast":[{"name":"Sean Connery","character":"William of Baskerville","profile_path":"/a.jpg","order":0},{"name":"","character":"x"},{"name":"Christian Slater","character":"Adso","profile_path":null,"order":1}],"crew":[{"id":2,"name":"Umberto Eco","job":"Novel"},{"id":3,"name":"Jean-Jacques Annaud","job":"Director"},{"id":3,"name":"Jean-Jacques Annaud","job":"Director"},{"id":4,"name":" ","job":"Director"}]}`))
	}), nil)
	made, err := c.Credits(context.Background(), KindMovie, 192)
	if err != nil {
		t.Fatal(err)
	}
	cast := made.Cast
	if want := []Name{{ID: 3, Name: "Jean-Jacques Annaud"}}; !slices.Equal(made.Directors, want) {
		t.Errorf("directors = %+v", made.Directors)
	}
	if gotPath != "/3/movie/192/credits" || gotQuery.Get("language") != "it-IT" {
		t.Errorf("request = %s ?%s", gotPath, gotQuery.Encode())
	}
	if len(cast) != 2 || cast[0].Name != "Sean Connery" || cast[0].Character != "William of Baskerville" || cast[1].ProfilePath != "" {
		t.Errorf("cast = %+v", cast)
	}
}

func TestVideosAndTrailer(t *testing.T) {
	var gotQuery url.Values
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		serveJSON(w, []byte(`{"results":[
			{"key":"en1","name":"Teaser","site":"YouTube","type":"Teaser","official":true,"iso_639_1":"en"},
			{"key":"en2","name":"Trailer EN","site":"YouTube","type":"Trailer","official":true,"iso_639_1":"en"},
			{"key":"it1","name":"Trailer IT","site":"YouTube","type":"Trailer","official":true,"iso_639_1":"it"},
			{"key":"vm","name":"Vimeo","site":"Vimeo","type":"Trailer","official":true,"iso_639_1":"it"},
			{"key":"bts","name":"Dietro le quinte","site":"YouTube","type":"Behind the Scenes","official":true,"iso_639_1":"it"}]}`))
	}), nil)
	vs, err := c.Videos(context.Background(), KindShow, 87108)
	if err != nil {
		t.Fatal(err)
	}
	if got := gotQuery.Get("include_video_language"); got != "it,en,null" {
		t.Errorf("include_video_language = %q", got)
	}
	v, ok := Trailer(vs, c.Language())
	if !ok || v.Key != "it1" || v.URL() != "https://www.youtube.com/watch?v=it1" {
		t.Errorf("trailer = %+v, %v", v, ok)
	}
	if _, ok := Trailer([]Video{{Key: "x", Site: "Vimeo", Type: "Trailer"}, {Key: "y", Site: "YouTube", Type: "Clip"}}, "it-IT"); ok {
		t.Error("a Vimeo trailer or a clip was linked")
	}
	if v, ok := Trailer([]Video{{Key: "t", Site: "YouTube", Type: "Teaser"}}, "it-IT"); !ok || v.Key != "t" {
		t.Errorf("teaser as the last resort = %+v, %v", v, ok)
	}
}

// Release dates and rankings are asked for the region of the user.
func TestSearchMoviesAsksForTheRegion(t *testing.T) {
	var q url.Values
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q = r.URL.Query()
		serveJSON(w, []byte(`{"results":[]}`))
	}), nil)
	if _, err := c.SearchMovies(context.Background(), "x", SearchOptions{}); err != nil {
		t.Fatal(err)
	}
	if q.Get("region") != "IT" || q.Get("language") != "it-IT" {
		t.Errorf("query = %s", q.Encode())
	}
}

// At most maxConcurrent requests are in flight at the same time.
func TestRequestsInFlightAreLimited(t *testing.T) {
	var now, peak atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := now.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		now.Add(-1)
		serveJSON(w, []byte(`{"cast":[]}`))
	}), nil)
	var wg sync.WaitGroup
	for i := 0; i < 3*maxConcurrent; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Credits(context.Background(), KindMovie, 1)
		}()
	}
	wg.Wait()
	if got := peak.Load(); got > maxConcurrent {
		t.Errorf("peak = %d requests at once, limit %d", got, maxConcurrent)
	}
}

func TestCacheAsksTMDBOnceWithinTheLifetime(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		serveJSON(w, []byte(`{"results":[{"id":1,"title":"Film","release_date":"1986-09-24"}]}`))
	}), nil)
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	cache := &Cache{Client: c, TTL: 10 * time.Minute, Now: func() time.Time { return now }}

	for i := 0; i < 3; i++ {
		if _, err := cache.Search(context.Background(), "  Rosa ", SearchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	// Movies and shows are two calls the first time, none after.
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2 (one search of each kind, once)", got)
	}
	if _, err := cache.Search(context.Background(), "rosa", SearchOptions{}); err != nil || calls.Load() != 2 {
		t.Errorf("the same words in another case were asked again (%d calls, %v)", calls.Load(), err)
	}
	now = now.Add(9 * time.Minute)
	cache.Search(context.Background(), "rosa", SearchOptions{})
	if calls.Load() != 2 {
		t.Errorf("asked again before the lifetime ended")
	}
	now = now.Add(2 * time.Minute)
	cache.Search(context.Background(), "rosa", SearchOptions{})
	if calls.Load() != 4 {
		t.Errorf("calls = %d, want a new answer after the lifetime", calls.Load())
	}
}

// Many pages asking together make one call; an error is not kept.
func TestCacheSharesConcurrentCallsAndDoesNotKeepErrors(t *testing.T) {
	var calls atomic.Int32
	fail := atomic.Bool{}
	fail.Store(true)
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		if fail.Load() {
			http.Error(w, `{"status_message":"no"}`, http.StatusBadRequest)
			return
		}
		serveJSON(w, []byte(`{"cast":[{"name":"A","character":"B"}]}`))
	}), nil)
	cache := &Cache{Client: c}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cache.Credits(context.Background(), KindMovie, 9); err == nil {
				t.Error("no error from a failing server")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("calls = %d for 5 concurrent askers, want 1", calls.Load())
	}
	fail.Store(false)
	made, err := cache.Credits(context.Background(), KindMovie, 9)
	cast := made.Cast
	if err != nil || len(cast) != 1 {
		t.Fatalf("after the failure: %+v, %v (the error was kept?)", cast, err)
	}
	if strings.TrimSpace(cast[0].Name) != "A" {
		t.Errorf("cast = %+v", cast)
	}
}

func TestBackdropsWithoutWritingAndTheBestOne(t *testing.T) {
	rt := newRoute(map[string]string{"/movie/192/images": `{"backdrops":[
		{"file_path":"/a.jpg","iso_639_1":null,"vote_average":5.1,"vote_count":3,"width":1920,"height":1080},
		{"file_path":"/b.jpg","iso_639_1":null,"vote_average":5.8,"vote_count":2,"width":1920,"height":1080},
		{"file_path":"/c.jpg","iso_639_1":"en","vote_average":9.9,"vote_count":50,"width":1920,"height":1080},
		{"file_path":"/d.jpg","iso_639_1":null,"vote_average":5.8,"vote_count":2,"width":3840,"height":2160},
		{"file_path":"","iso_639_1":null,"vote_average":9,"vote_count":9,"width":1,"height":1}]}`})
	c := newTestClient(t, rt, nil)
	imgs, err := c.Backdrops(context.Background(), KindMovie, 192)
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.queries["/movie/192/images"].Get("include_image_language"); got != "null" {
		t.Errorf("include_image_language = %q: only pictures with no writing are asked for", got)
	}
	if len(imgs) != 3 {
		t.Fatalf("images = %+v: the one with a language and the one without a path are not backdrops to use", imgs)
	}
	best, ok := BestBackdrop(imgs)
	if !ok || best.FilePath != "/d.jpg" { // /b.jpg ties on votes, and /d.jpg is the wider
		t.Errorf("best = %+v", best)
	}
	if _, ok := BestBackdrop(nil); ok {
		t.Error("a best backdrop of none")
	}
}
