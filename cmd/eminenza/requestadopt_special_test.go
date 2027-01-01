package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/qbt"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// «-season 0 -episodes 5» is the specials of a show, only when -season is
// given: the default of the flag is not a season 0.
func TestTargetFromFlagsOfSpecials(t *testing.T) {
	special := func(eps ...int) *requests.AdoptTarget {
		return &requests.AdoptTarget{Episodes: eps, Kind: requests.TargetSpecial}
	}
	for _, c := range []struct {
		name     string
		season   int
		given    bool
		pack     bool
		episodes string
		want     *requests.AdoptTarget
		wantErr  string
	}{
		{"specials", 0, true, false, "5", special(5), ""},
		{"a range and a list", 0, true, false, "1-3,5", special(1, 2, 3, 5), ""},
		{"no season given: nothing", 0, false, false, "", nil, ""},
		{"no season given: episodes", 0, false, false, "5", nil, "-pack e -episodes vanno con -season"},
		{"season 0 and pack: as before", 0, true, true, "", nil, "-pack e -episodes vanno con -season"},
		{"season 0 and pack with episodes: as before", 0, true, true, "5", nil, "-pack e -episodes vanno con -season"},
		{"season 0 alone: as before, the name decides", 0, true, false, "", nil, ""},
		{"season 0 bad episodes", 0, true, false, "a", nil, "episodio non valido"},
		{"season 0 episode 0", 0, true, false, "0", nil, "episodio non valido"},
		{"season 1 as before", 1, true, false, "2", &requests.AdoptTarget{Season: 1, Episodes: []int{2}}, ""},
		{"pack as before", 2, true, true, "", &requests.AdoptTarget{Season: 2}, ""},
	} {
		got, err := targetFromFlags(c.season, c.given, c.pack, c.episodes)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: err = %v, want %q", c.name, err, c.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if (got == nil) != (c.want == nil) || got != nil && (got.Season != c.want.Season || got.Kind != c.want.Kind || !slices.Equal(got.Episodes, c.want.Episodes)) {
			t.Errorf("%s: target = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// `request adopt -season 0 -episodes 5` links the torrent to the special 5 of
// the show: the plan says so, the grab is (0, 5), and nothing else of the
// request changes. Without -season, or with a special the show does not have,
// it is refused.
func TestRequestAdoptASpecial(t *testing.T) {
	hash := strings.Repeat("a", 40)
	_, _ = adoptSetup(t, qbt.Torrent{Hash: hash, Name: "Serie.Finta.S00E05.ITA.1080p.WEB-DL.x264-GRP", Category: "eminenza", Progress: 0.2, Size: 1 << 30})
	st, err := store.Open(filepath.Join(os.Getenv("DATA_DIR"), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	show, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 7, Title: "Serie Finta", Year: 2025}, []store.Item{{Season: 1}})
	if err != nil {
		t.Fatal(err)
	}
	eps := []store.Episode{{RequestID: show.ID, Season: 0, Episode: 5}, {RequestID: show.ID, Season: 0, Episode: 6}}
	if err := st.ReplaceSeason(ctx, show.ID, 0, time.Time{}, eps, time.Now()); err != nil {
		t.Fatal(err)
	}
	st.Close()
	id := "2"

	var out bytes.Buffer
	for _, args := range [][]string{
		{"adopt", "-yes", "-episodes", "5", id, hash},                 // no -season: the episodes mean nothing
		{"adopt", "-yes", "-season", "0", "-pack", id, hash},          // never the whole of season 0
		{"adopt", "-yes", "-season", "0", "-episodes", "9", id, hash}, // not saved
	} {
		if err := runRequest(args, &out, &out); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
	if gs := grabsOf(t, 2); len(gs) != 0 {
		t.Fatalf("grabs = %+v after refusals", gs)
	}

	out.Reset()
	if err := runRequest([]string{"adopt", "-yes", "-season", "0", "-episodes", "5", id, hash}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Assegnato a: speciale S00E05") {
		t.Errorf("output:\n%s", out.String())
	}
	gs := grabsOf(t, 2)
	if len(gs) != 1 || gs[0].Season != 0 || gs[0].Episode != 5 || gs[0].Method != requests.MethodAdopted {
		t.Fatalf("grabs = %+v", gs)
	}
	st, err = store.Open(filepath.Join(os.Getenv("DATA_DIR"), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	items, _ := st.Items(ctx, show.ID)
	var keys [][2]int
	for _, it := range items {
		keys = append(keys, [2]int{it.Season, it.Episode})
	}
	slices.SortFunc(keys, func(a, b [2]int) int { return a[0]*1000 + a[1] - b[0]*1000 - b[1] })
	if !slices.Equal(keys, [][2]int{{0, 5}, {1, 0}}) {
		t.Errorf("items = %v", keys)
	}
}

// An orphan torrent named S00E05 is suggested as a special, with the flags that
// say it.
func TestPrintOrphansSuggestsASpecial(t *testing.T) {
	serie := &requests.Candidate{Kind: "tv", TMDBID: 7, Title: "Serie Finta", Year: 2025}
	var out bytes.Buffer
	printOrphans(&out, []requests.Orphan{{Torrent: download.Torrent{Hash: strings.Repeat("b", 40), Name: "Serie.Finta.S00E05.ITA"},
		Suggestion: requests.Suggestion{Match: serie, Request: &store.Request{ID: 5}, Target: &requests.AdoptTarget{Episodes: []int{5}, Kind: requests.TargetSpecial}}}})
	if want := "eminenza request adopt -season 0 -episodes 5 5 " + strings.Repeat("b", 40); !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
}

// «-season 0» on a movie, as before: the target is not given, the name
// decides, and the movie is adopted; «-season 0 -pack» is refused as before.
func TestRequestAdoptAMovieWithSeasonZero(t *testing.T) {
	hash := strings.Repeat("a", 40)
	_, _ = adoptSetup(t, qbt.Torrent{Hash: hash, Name: "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", Category: "eminenza", Progress: 0.2, Size: 4 << 30})
	var out bytes.Buffer
	if err := runRequest([]string{"adopt", "-yes", "-season", "0", "-pack", "1", hash}, &out, &out); err == nil || !strings.Contains(err.Error(), "-pack e -episodes vanno con -season") {
		t.Errorf("-season 0 -pack: err = %v", err)
	}
	if err := runRequest([]string{"adopt", "-yes", "-season", "0", "-episodes", "5", "1", hash}, &out, &out); err == nil {
		t.Error("a movie with specials: want an error")
	}
	if len(grabsOf(t, 1)) != 0 {
		t.Fatal("refusals left a grab")
	}
	out.Reset()
	if err := runRequest([]string{"adopt", "-yes", "-season", "0", "1", hash}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if gs := grabsOf(t, 1); len(gs) != 1 || gs[0].Season != 0 || gs[0].Episode != 0 || !strings.Contains(out.String(), "Assegnato a: film") {
		t.Errorf("grabs = %+v\n%s", gs, out.String())
	}
}
