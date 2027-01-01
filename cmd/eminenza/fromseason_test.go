package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// fakeShowTMDB serves show 7 with seasons 1-3: the 1st and 2nd over, the
// 3rd airing (an episode in 2099).
func fakeShowTMDB(t *testing.T) { t.Helper(); fakeShowTMDBStatus(t, "Returning Series") }

// fakeShowTMDBStatus is fakeShowTMDB with the status of the show on TMDB.
func fakeShowTMDBStatus(t *testing.T, status string) {
	t.Helper()
	tm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/tv/7/season/3"):
			w.Write([]byte(`{"season_number":3,"air_date":"2025-01-01","episodes":[{"episode_number":1,"air_date":"2025-01-01"},{"episode_number":2,"air_date":"2099-01-01"}]}`))
		case strings.Contains(r.URL.Path, "/tv/7/season/"):
			w.Write([]byte(`{"season_number":1,"air_date":"2020-01-01","episodes":[{"episode_number":1,"air_date":"2020-01-01"}]}`))
		case strings.HasSuffix(r.URL.Path, "/tv/7"):
			w.Write([]byte(`{"id":7,"name":"Serie","original_name":"Show","original_language":"en","first_air_date":"2020-01-01","status":"` + status + `","number_of_seasons":3,
				"seasons":[{"season_number":1,"air_date":"2020-01-01","episode_count":1},{"season_number":2,"air_date":"2022-01-01","episode_count":1},{"season_number":3,"air_date":"2025-01-01","episode_count":2}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(tm.Close)
	tmdbBaseURL = tm.URL
	t.Cleanup(func() { tmdbBaseURL = "" })
	t.Setenv("TMDB_READ_TOKEN", "SECRET-TOKEN")
}

// request add follows the show when the last season out (the 3rd) is among
// those asked for, unless -no-follow; -follow follows it anyway, with no
// season at all too (the request waits for the next one). -seasons all asks
// for every listed season. request show says how it is followed.
func TestRequestAddFollow(t *testing.T) {
	const followedText = "Seguita (le stagioni che usciranno si aggiungono da sole)"
	for _, c := range []struct {
		args     []string
		followed bool
		seen     int
		seasons  []int
	}{
		{[]string{"-seasons", "all", "-follow"}, true, 3, []int{1, 2, 3}},
		{[]string{"-seasons", "all"}, true, 3, []int{1, 2, 3}},
		{[]string{"-seasons", "3"}, true, 3, []int{3}},
		{[]string{"-seasons", "1,2"}, false, 0, []int{1, 2}},
		{[]string{"-seasons", "3", "-no-follow"}, false, 0, []int{3}},
		{[]string{"-seasons", "2", "-follow"}, true, 3, []int{2}},
		{[]string{"-follow"}, true, 3, nil},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			dir := migratedDir(t)
			t.Setenv("DATA_DIR", dir)
			fakeShowTMDB(t)
			var out bytes.Buffer
			args := append(append([]string{"add", "-kind", "tv"}, c.args...), "7")
			if err := runRequest(args, &out, &out); err != nil {
				t.Fatalf("request add: %v\n%s", err, out.String())
			}
			st, err := store.Open(filepath.Join(dir, store.DBFile))
			if err != nil {
				t.Fatal(err)
			}
			r, err := st.RequestByTMDB(context.Background(), "tv", 7)
			items, _ := st.Items(context.Background(), r.ID)
			st.Close()
			if err != nil || r.Followed != c.followed || r.SeenSeason != c.seen {
				t.Fatalf("request = %+v, %v, want followed %v, seen %d", r, err, c.followed, c.seen)
			}
			var got []int
			for _, it := range items {
				got = append(got, it.Season)
			}
			if !slices.Equal(got, c.seasons) {
				t.Errorf("seasons = %v, want %v", got, c.seasons)
			}
			out.Reset()
			if err := runRequest([]string{"show", "1"}, &out, &out); err != nil {
				t.Fatalf("request show: %v\n%s", err, out.String())
			}
			if has := strings.Contains(out.String(), followedText); has != c.followed {
				t.Errorf("request show says followed = %v, want %v:\n%s", has, c.followed, out.String())
			}
		})
	}
	dir := migratedDir(t)
	t.Setenv("DATA_DIR", dir)
	fakeShowTMDB(t)
	var out bytes.Buffer
	for _, args := range [][]string{
		{"-follow", "-no-follow", "-seasons", "1"},
		{"-seasons", "9"},
		{}, // no season and not followed
	} {
		if err := runRequest(append(append([]string{"add", "-kind", "tv"}, args...), "7"), &out, &out); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

// A show that is over can be followed too, in case it comes back: with no
// season, the request waits.
func TestRequestAddFollowAShowOver(t *testing.T) {
	for _, status := range []string{"Ended", "Canceled"} {
		t.Run(status, func(t *testing.T) {
			dir := migratedDir(t)
			t.Setenv("DATA_DIR", dir)
			fakeShowTMDBStatus(t, status)
			var out bytes.Buffer
			if err := runRequest([]string{"add", "-kind", "tv", "-follow", "7"}, &out, &out); err != nil {
				t.Fatalf("request add -follow: %v\n%s", err, out.String())
			}
			st, err := store.Open(filepath.Join(dir, store.DBFile))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			r, err := st.RequestByTMDB(context.Background(), "tv", 7)
			if err != nil || !r.Followed {
				t.Errorf("request = %+v, %v, want followed", r, err)
			}
		})
	}
}
