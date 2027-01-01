package library

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The specials of a show (season 0) go to «Season 00» with the name of an
// episode, subtitles included, and only files that say S00 are specials: an
// episode with no season, and the episodes of other seasons, stay out.
func TestPlanSpecialEpisode(t *testing.T) {
	im, root := importer(t)
	m := Media{Title: "Chernobyl", Year: 2019, TMDBID: 87108, Season: 0}
	files := write(t, filepath.Join(root, "a"), map[string]int{
		"p/Chernobyl.S00E05.ITA.1080p.mkv": 100,
		"p/Chernobyl.S00E05.ITA.ita.srt":   1,
		"p/Chernobyl.E05.ITA.1080p.mkv":    50, // an episode with no season is not a special
		"p/Chernobyl.S01E05.ITA.1080p.mkv": 40,
		"p/Chernobyl.S00E06.ITA.1080p.mkv": 30,
	})
	items, err := im.PlanEpisodes(m, []int{5}, files)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(im.TVDir, "Chernobyl (2019) [tmdbid-87108]", "Season 00")
	got := dests(items)
	want := map[string]string{
		"Chernobyl.S00E05.ITA.1080p.mkv": filepath.Join(dir, "Chernobyl (2019) - S00E05.mkv"),
		"Chernobyl.S00E05.ITA.ita.srt":   filepath.Join(dir, "Chernobyl (2019) - S00E05.it.srt"),
	}
	if len(got) != len(want) {
		t.Fatalf("planned %v, want %v", got, want)
	}
	for src, dst := range want {
		if got[src] != dst {
			t.Errorf("%s → %q, want %q", src, got[src], dst)
		}
	}
	for _, it := range items {
		if it.Season != 0 || !slices.Equal(it.Episodes, []int{5}) {
			t.Errorf("item %+v", it)
		}
	}

	// Several specials in one release.
	files = write(t, filepath.Join(root, "b"), map[string]int{"p/Chernobyl.S00E01E02.mkv": 10})
	items, err = im.PlanEpisodes(m, []int{1, 2}, files)
	if err != nil || len(items) != 1 || !strings.HasSuffix(items[0].Dest, "Season 00"+string(filepath.Separator)+"Chernobyl (2019) - S00E01-E02.mkv") {
		t.Errorf("items = %+v, %v", items, err)
	}

	// A single video whose name says nothing is the special asked for, as for any episode.
	files = write(t, filepath.Join(root, "c"), map[string]int{"p/video.mkv": 10})
	items, err = im.PlanEpisodes(m, []int{5}, files)
	if err != nil || len(items) != 1 || !strings.HasSuffix(items[0].Dest, "Season 00"+string(filepath.Separator)+"Chernobyl (2019) - S00E05.mkv") {
		t.Errorf("items = %+v, %v", items, err)
	}
}

// The other seasons read the names as before: an episode with no season still
// counts for the season asked for.
func TestPlanEpisodesOfASeasonIsUnchanged(t *testing.T) {
	im, root := importer(t)
	m := Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 2}
	files := write(t, filepath.Join(root, "a"), map[string]int{"p/Serie.E03.mkv": 10, "p/Serie.S02E04.mkv": 10, "p/Serie.S01E05.mkv": 10})
	items, err := im.PlanEpisodes(m, nil, files)
	if err != nil {
		t.Fatal(err)
	}
	got := dests(items)
	if len(got) != 2 || !strings.HasSuffix(got["Serie.E03.mkv"], "Season 02"+string(filepath.Separator)+"Serie (2024) - S02E03.mkv") ||
		!strings.HasSuffix(got["Serie.S02E04.mkv"], "S02E04.mkv") {
		t.Errorf("planned %v", got)
	}
}

// A special has the checks of any episode: inside TV_DIR, which must be set.
func TestPlanSpecialNeedsTVDir(t *testing.T) {
	im, root := importer(t)
	im.TVDir = ""
	files := write(t, filepath.Join(root, "a"), map[string]int{"p/Chernobyl.S00E05.mkv": 10})
	if _, err := im.PlanEpisodes(Media{Title: "Chernobyl", Season: 0}, []int{5}, files); err == nil || !strings.Contains(err.Error(), "TV_DIR non impostata") {
		t.Errorf("err = %v", err)
	}
}

// A special beside the episodes of a season is none of them (message 566): it
// was imported as the episode of its number, or stopped the import when that
// was there too.
func TestSpecialsBesideTheEpisodesCountForNothing(t *testing.T) {
	for _, c := range []struct {
		name  string
		files []string // one that begins with "++" (not of the name) is as long as a film
		want  []int    // of the title; none for a pack
		got   []string // the files with what they are imported as; none when the import is refused
	}{
		{"the episode of its number is there", []string{"Serie S00E01 - Speciale.mkv", "Serie S01E01.mkv", "Serie S01E02.mkv"}, nil, []string{"Serie S01E01.mkv E01", "Serie S01E02.mkv E02"}},
		{"it is not", []string{"Serie S00E01 - Speciale.mkv", "Serie S01E02.mkv", "Serie S01E03.mkv"}, nil, []string{"Serie S01E02.mkv E02", "Serie S01E03.mkv E03"}},
		{"names that begin with their episode", []string{"S00E01 - Speciale.mkv", "S01E01 - Uno.mkv", "S01E02 - Due.mkv"}, nil, []string{"S01E01 - Uno.mkv E01", "S01E02 - Due.mkv E02"}},
		{"another way to write it", []string{"Serie 0x01.avi", "Serie 1x01.avi", "Serie 1x02.avi"}, nil, []string{"Serie 1x01.avi E01", "Serie 1x02.avi E02"}},
		{"as long as a film, the episode is no extra of it", []string{"++S00E01.mkv", "S01E01.mkv"}, nil, []string{"S01E01.mkv E01"}},
		{"nor is one called as an extra", []string{"++S00E05.mkv", "S01E01.mkv", "S01E02 - Anteprima.mkv"}, nil, []string{"S01E01.mkv E01", "S01E02 - Anteprima.mkv E02"}},
		{"beside episodes with no season", []string{"S00E01 - Speciale.mkv", "Ep. 01.mkv", "Ep. 02.mkv"}, nil, []string{"Ep. 01.mkv E01", "Ep. 02.mkv E02"}},
		{"in its folder", []string{"Season 00/Serie S00E01.mkv", "Season 01/Serie S01E02.mkv"}, nil, []string{"Serie S01E02.mkv E02"}},
		{"its folder says it, not its name", []string{"Season 00/Ep. 01.mkv", "Stagione 0/Speciale.mkv", "S00/Ep. 03.mkv", "Stagione 1/S01E02.mkv"}, nil, []string{"S01E02.mkv E02"}},
		{"its subtitle is of no episode", []string{"S00E01.mkv", "S00E01.ita.srt", "S01E02.mkv", "S01E02.ita.srt"}, nil, []string{"S01E02.ita.srt E02.it", "S01E02.mkv E02"}},
		{"one that says nothing is of the title", []string{"S00E01.mkv", "Il ritorno.mkv"}, []int{3}, []string{"Il ritorno.mkv E03"}},
		{"one that says another episode is not, though it is the only one", []string{"S00E01.mkv", "S01E02.mkv"}, []int{1}, nil},
		{"a show called as its extras", []string{"Extras/Extras S00E01.mkv", "Extras/Extras S00E01.srt", "Extras/Extras S01E02.mkv"}, nil, []string{"Extras S01E02.mkv E02"}},
		{"specials only, for a season", []string{"Serie S00E01.mkv", "Serie S00E02.mkv"}, nil, nil},
		{"alone it is what the title says, as any file", []string{"Serie S00E01.mkv"}, []int{1}, []string{"Serie S00E01.mkv E01"}},
		{"with an extra too", []string{"Serie S00E01.mkv", "Extra/Interviste.mkv"}, []int{1}, []string{"Serie S00E01.mkv E01"}},
		{"alone in a folder called so", []string{"Extras/Extras S00E01.mkv"}, []int{1}, []string{"Extras S00E01.mkv E01"}},
	} {
		im, root := importer(t)
		files := map[string]int{}
		for i, n := range c.files {
			size := 100 + i
			if n, long := strings.CutPrefix(n, "++"); long {
				files["Torrent/"+n] = 1000
				continue
			}
			files["Torrent/"+n] = size
		}
		items, unread, err := im.ReadEpisodes(Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 1, Known: []int{1, 2, 3, 4, 5, 6}}, c.want, write(t, filepath.Join(root, "a"), files))
		var got []string
		for _, it := range items {
			dest := strings.TrimPrefix(filepath.Base(it.Dest), "Serie (2024) - S01")
			got = append(got, filepath.Base(it.Source)+" "+strings.TrimSuffix(dest, filepath.Ext(dest)))
		}
		slices.Sort(got)
		if (err != nil) != (c.got == nil) || !slices.Equal(got, c.got) || len(unread) > 0 {
			t.Errorf("%s: %q, unread %v, %v; want %q", c.name, got, unread, err, c.got)
		}
	}
	// Nor do the titles of the specials count (SeasonVideos).
	for _, v := range SeasonVideos(1, []File{{Path: "p/S00E01 - Speciale.mkv"}, {Path: "p/S01E01 - Uno.mkv"}, {Path: "p/Season 00/Natale.mkv"}}) {
		if v.Path != "p/S01E01 - Uno.mkv" {
			t.Errorf("%s is among the videos of the season", v.Path)
		}
	}
}

// Whatever a torrent has, the specials put beside it change nothing of what is
// read, but for a video alone: with them, what its own name says counts.
func TestSpecialsAtRandomChangeNothing(t *testing.T) {
	im, _ := importer(t)
	rnd := rand.New(rand.NewPCG(566, 1))
	titles := []string{"", " - Uno", " - Il finale", " - 24 ore", " - Anteprima", " - 3 e 4"}
	refused := 0
	for range 400 {
		season, style := 1+rnd.IntN(3), rnd.IntN(6)
		name := func(season, e int) string {
			return []string{fmt.Sprintf("Serie S%02dE%02d", season, e), fmt.Sprintf("S%02dE%02d", season, e), fmt.Sprintf("Serie %dx%02d", season, e),
				fmt.Sprintf("S%02dE%02dE%02d", season, e, e+1), fmt.Sprintf("Ep. %02d", e), fmt.Sprintf("%02d", e)}[style] + titles[rnd.IntN(len(titles))]
		}
		folder := []string{"/d/", "/d/", fmt.Sprintf("/d/Stagione %d/", season)}[rnd.IntN(3)]
		var files []File
		for e := range 1 + rnd.IntN(6) {
			files = append(files, File{Path: folder + name(season, e+1) + ".mkv", Size: int64(300 + rnd.IntN(100))})
		}
		m := Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: season, Known: []int{1, 2, 3, 4, 5}}
		var want []int
		if rnd.IntN(3) == 0 {
			want = []int{1 + rnd.IntN(5)}
			m.Pack = rnd.IntN(2) == 0
		}
		items, unread, err := im.ReadEpisodes(m, want, files)
		alone := len(files) == 1
		style = rnd.IntN(4)
		for e := range 1 + rnd.IntN(4) {
			special := []string{"/d/", folder, "/d/Season 00/"}[rnd.IntN(3)] + name(0, e+1)
			files = append(files, File{Path: special + ".mkv", Size: int64(10 + rnd.IntN(4000))}, File{Path: special + ".srt", Size: 1})
		}
		rnd.Shuffle(len(files), func(i, j int) { files[i], files[j] = files[j], files[i] })
		items2, unread2, err2 := im.ReadEpisodes(m, want, files)
		byPath := func(a, b File) int { return strings.Compare(a.Path, b.Path) }
		slices.SortFunc(unread, byPath)
		slices.SortFunc(unread2, byPath)
		bySource := func(a, b Item) int { return strings.Compare(a.Source, b.Source) }
		slices.SortFunc(items, bySource)
		slices.SortFunc(items2, bySource)
		if alone && err2 != nil {
			refused++
			continue
		}
		if (err == nil) != (err2 == nil) || !reflect.DeepEqual(items, items2) || !slices.Equal(unread, unread2) {
			t.Fatalf("season %d, want %v, files %v:\n%+v, unread %v, %v\nwithout the specials:\n%+v, unread %v, %v", season, want, files, items2, unread2, err2, items, unread, err)
		}
	}
	if refused == 0 {
		t.Error("no video alone was refused: the test does not try it")
	}
}
