package library

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The files of a pack often begin with their episode, since the folder says the
// show (message 544). What is only a number, or only a title, says nothing.
func TestPlanEpisodesOfFilesWithoutTheShow(t *testing.T) {
	for _, c := range []struct {
		names  []string
		season int
		want   []string // "" when the import is refused
	}{
		{[]string{"S01E01 - Uno.mkv", "S01E02 - Due.mkv"}, 1, []string{"S01E01", "S01E02"}},
		{[]string{"S01E01.mkv", "s01e02.mkv"}, 1, []string{"S01E01", "S01E02"}},
		{[]string{"1x01 Uno.avi", "01x02 - Due.avi"}, 1, []string{"S01E01", "S01E02"}},
		{[]string{"[S01E01] Uno.mkv", "(1x02) Due.mkv"}, 1, []string{"S01E01", "S01E02"}},
		{[]string{"Ep. 01 - Uno.mkv", "Episodio 2.mkv", "E03.mkv"}, 1, []string{"S01E01", "S01E02", "S01E03"}},
		{[]string{"S01E01E02 - Uno e due.mkv", "1x03-04 Tre e quattro.avi"}, 1, []string{"S01E01-E02", "S01E03-E04"}},
		{[]string{"Serie.S01E01.mkv", "S01E02 - Due.mkv"}, 1, []string{"S01E01", "S01E02"}},
		{[]string{"S01E01-E02 - Pilota.mkv", "S01E03 - Tre.mkv"}, 1, []string{"S01E01-E02", "S01E03"}},
		{[]string{"1x01-1x02 Pilota.avi", "1x03 Tre.avi"}, 1, []string{"S01E01-E02", "S01E03"}},
		{[]string{"1x01-1x02.avi", "1x03.avi"}, 1, []string{"S01E01-E02", "S01E03"}},
		{[]string{"Serie/Ep01-02.avi", "Serie/Ep03.avi"}, 1, []string{"S01E01-E02", "S01E03"}},
		{[]string{"1x01 Uno.avi", "2x01 Altra.avi"}, 1, []string{"S01E01"}},        // the other season stays out
		{[]string{"S00E05 - Extra.mkv", "E06 - Altro.mkv"}, 0, []string{"S00E05"}}, // E06 is no special
		{[]string{"01 - Uno.avi", "02 - Due.avi"}, 1, nil},
		{[]string{"101.avi", "102.avi"}, 1, nil},
		{[]string{"Uno.avi", "Due.avi"}, 1, nil},
		{[]string{"Disco 1/E01.mkv", "Disco 2/E01.mkv"}, 1, nil}, // two files for one episode
		{[]string{"Ep. 01-02 - Due in uno.mkv", "Episodi 3-4.mkv"}, 1, []string{"S01E01-E02", "S01E03-E04"}},
		// A number that begins the title of an episode is no range of episodes.
		{[]string{"S01E01 - 24 ore.mkv", "1x02 - 10 piccoli indiani.avi", "Serie - S01E03 - 13 anni dopo.mkv"}, 1, []string{"S01E01", "S01E02", "S01E03"}},
		{[]string{"S01E01 - 02 Uno e due.mkv", "Serie 1x03 - 04 Tre e quattro.avi"}, 1, []string{"S01E01-E02", "S01E03-E04"}},
	} {
		im, root := importer(t)
		files := map[string]int{}
		for i, n := range c.names {
			files["p/"+n] = 10 + i
		}
		items, err := im.PlanEpisodes(Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: c.season}, nil, write(t, filepath.Join(root, "a"), files))
		if (err != nil) != (c.want == nil) {
			t.Errorf("%q: %v", c.names, err)
			continue
		}
		var got []string
		for _, it := range items {
			got = append(got, strings.TrimSuffix(strings.TrimPrefix(filepath.Base(it.Dest), "Serie (2024) - "), filepath.Ext(it.Dest)))
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.names, got, c.want)
		}
	}
}

// The cases found by the seasons at random (message 548, 3; the names of
// internal/requests/random_names_test.go), each at its smallest: the file of an
// episode is the file of that episode, or the import is refused.
func TestPlanEpisodesByWhatIsAroundTheName(t *testing.T) {
	for _, c := range []struct {
		name  string
		files []string // one that begins with "~" is tiny, with "++" (not of the name) a double
		want  []int    // of the title; none for a pack
		got   []string // the files with their episodes; none when the import is refused
	}{
		{"a tiny preview beside the episodes", []string{"S01E01.mkv", "~ S01E02 - Anteprima.mkv"}, nil, []string{"S01E01.mkv E01"}},
		{"an episode called so", []string{"S01E01.mkv", "S01E02 - Anteprima.mkv"}, nil, []string{"S01E01.mkv E01", "S01E02 - Anteprima.mkv E02"}},
		{"a tiny file of an episode that is there", []string{"S01E01.mkv", "~S01E01 - Gli attori.mkv", "S01E02.mkv"}, nil, []string{"S01E01.mkv E01", "S01E02.mkv E02"}},
		{"a tiny one alone", []string{"S01E01.mkv", "~S01E02.mkv"}, nil, []string{"S01E01.mkv E01", "~S01E02.mkv E02"}},
		{"a preview in the folder of the extras is no episode", []string{"01.mkv", "02.mkv", "Extra/S01E03 - Anteprima.mkv"}, nil, nil},
		{"nor when the others are read", []string{"S01E01.mkv", "S01E02.mkv", "Extra/S01E03 - Anteprima.mkv"}, nil, []string{"S01E01.mkv E01", "S01E02.mkv E02"}},
		{"a show called so", []string{"Extras/S01E01.mkv", "Extras/S01E02.mkv"}, nil, []string{"S01E01.mkv E01", "S01E02.mkv E02"}},
		{"the folder says another season", []string{"Stagione 1/Ep. 02.mkv", "Stagione 2/Ep. 01.mkv"}, nil, []string{"Ep. 02.mkv E02"}},
		{"the name says its season whatever the folder", []string{"Stagione 1/Ep. 02.mkv", "Stagione 2/S01E01.mkv"}, nil, []string{"Ep. 02.mkv E02", "S01E01.mkv E01"}},
		{"no folder says this season", []string{"Stagione 2/Ep. 01.mkv", "Stagione 2/Ep. 02.mkv"}, nil, []string{"Ep. 01.mkv E01", "Ep. 02.mkv E02"}},
		{"the next number is of the title when its episode is there", []string{"S01E02 - 3 e 4.mkv", "S01E03-S01E04.mkv"}, nil, []string{"S01E02 - 3 e 4.mkv E02", "S01E03-S01E04.mkv E03-E04"}},
		{"and of a range when it is not", []string{"S01E01.mkv", "S01E02 - 03 Doppia.mkv"}, nil, []string{"S01E01.mkv E01", "S01E02 - 03 Doppia.mkv E02-E03"}},
		{"a title that is a number", []string{"S01E03 - 7.mkv", "S01E04 - 24.mkv", "S01E05.mkv"}, nil, []string{"S01E03 - 7.mkv E03", "S01E04 - 24.mkv E04", "S01E05.mkv E05"}},
		{"a range of more than two beside another file", []string{"S01E01.mkv", "S01E04 - 13.mkv"}, nil, []string{"S01E01.mkv E01", "S01E04 - 13.mkv E04"}},
		{"a pack that lacks the episode it was chosen for", []string{"Ep. 01.mkv", "Ep. 03 - 13.mkv", "Ep. 04.mkv"}, []int{6}, nil},
		{"the same, that has it", []string{"Ep. 01.mkv", "Ep. 03 - 13.mkv", "Ep. 06.mkv"}, []int{6}, []string{"Ep. 06.mkv E06"}},
		{"a range beside a tiny extra", []string{"++Ep. 01 - 06.mkv", "~Ep. 01 - Gli attori.mkv"}, []int{6}, []string{"Ep. 01 - 06.mkv E06"}},
		{"even when TMDB has only two of them", []string{"S01E01.mkv", "S01E19 - 24.mkv"}, nil, []string{"S01E01.mkv E01", "S01E19 - 24.mkv E19"}},
		{"and alone", []string{"S01E01 - 04.mkv"}, nil, []string{"S01E01 - 04.mkv E01-E04"}},
		{"the same with the show", []string{"Serie S01E03 - 7.mkv", "Serie S01E04.mkv"}, nil, []string{"Serie S01E03 - 7.mkv E03", "Serie S01E04.mkv E04"}},
		{"two files for one episode, as always", []string{"S01E02-E03.mkv", "S01E03.mkv"}, nil, nil},
		{"the number of the episode before the size", []string{"Serie 004 - Uno.mkv", "Serie 001 - Due e di piu.mkv"}, []int{4}, []string{"Serie 004 - Uno.mkv E04"}},
		{"103 is the third", []string{"103.avi", "104.avi"}, []int{3}, []string{"103.avi E03"}},
		{"the number before the size, though another is a double", []string{"Serie 001 [1080p].mkv", "++Serie 004 [1080p].mkv"}, []int{1}, []string{"Serie 001 [1080p].mkv E01"}},
		{"none has the episode of the title", []string{"S01E01.mkv", "S01E02.mkv"}, []int{3}, nil},
		{"nor without the season", []string{"Ep01.mkv", "Ep02.mkv"}, []int{3}, nil},
		{"a year and a resolution are no number of its", []string{"Serie 2024 1080p.mkv", "~Serie 2024 720p.mkv"}, []int{3}, []string{"Serie 2024 1080p.mkv E03"}},
		{"a number that may be of the title", []string{"++24 ore.mkv", "Intervista.mkv"}, []int{3}, []string{"24 ore.mkv E03"}},
		{"two as large, and nothing tells them apart", []string{"Il ritorno.mkv", "La prima volta.mkv"}, []int{3}, nil},
		{"one twice as large as the other", []string{"++Il ritorno.mkv", "La prima volta.mkv"}, []int{3}, []string{"Il ritorno.mkv E03"}},
		{"none has its number", []string{"101.mkv", "102.mkv"}, []int{3}, nil},
		{"one that says nothing beside one that says another", []string{"++S01E04.mkv", "Il ritorno.mkv"}, []int{3}, []string{"Il ritorno.mkv E03"}},
		{"alone it is what the title says", []string{"S02E11.mkv"}, []int{3}, []string{"S02E11.mkv E03"}},
		{"the file of the second episode is no double", []string{"Serie 004 - Uno.mkv"}, []int{3, 4}, []string{"Serie 004 - Uno.mkv E04"}},
		{"the one of the first may be", []string{"Serie 003 - Uno.mkv"}, []int{3, 4}, []string{"Serie 003 - Uno.mkv E03-E04"}},
	} {
		im, root := importer(t)
		files := map[string]int{}
		for i, n := range c.files {
			n = strings.TrimPrefix(n, "++")
			files["Torrent/"+n] = 100 + i
			switch {
			case n[0] == '~':
				files["Torrent/"+n] = 10
			case n != c.files[i]:
				files["Torrent/"+n] = 250
			}
		}
		var known []int
		for e := range 20 {
			known = append(known, e+1)
		}
		items, err := im.PlanEpisodes(Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 1, Known: known}, c.want, write(t, filepath.Join(root, "a"), files))
		var got []string
		for _, it := range items {
			dest := strings.TrimPrefix(filepath.Base(it.Dest), "Serie (2024) - S01")
			got = append(got, filepath.Base(it.Source)+" "+strings.TrimSuffix(dest, filepath.Ext(dest)))
		}
		slices.Sort(got)
		if (err != nil) != (c.got == nil) || !slices.Equal(got, c.got) {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.got)
		}
	}
}

// The specials are in the folder of the extras, and are what is looked for when
// the season is 0.
func TestPlanSpecialsInTheirFolder(t *testing.T) {
	im, root := importer(t)
	files := write(t, filepath.Join(root, "a"), map[string]int{"p/S01E01.mkv": 100, "p/Specials/S00E05 - Trailer.mkv": 10})
	items, err := im.PlanEpisodes(Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 0}, []int{5}, files)
	if err != nil || len(items) != 1 || !strings.HasSuffix(items[0].Source, "S00E05 - Trailer.mkv") || !slices.Equal(items[0].Episodes, []int{5}) {
		t.Errorf("planned %+v, %v; want the special", items, err)
	}
}

// What is imported from a pack with the show in its names does not change: a
// file that begins with an episode it has already is an extra, and stays out.
func TestAnExtraThatBeginsWithAnEpisodeStaysOut(t *testing.T) {
	im, root := importer(t)
	files := write(t, filepath.Join(root, "a"), map[string]int{
		"p/Serie.S01E01.mkv": 10, "p/Serie.S01E02.mkv": 10, "p/Extra/S01E01 - Dietro le quinte.mkv": 30, "p/S01E02E03 - Interviste.mkv": 30,
		"p/Extra/S01E05 - Anteprima.mkv": 30, "p/S01E04 - Dietro le quinte.mkv": 30, "p/S01E04 - Interviste.mkv": 30})
	items, err := im.PlanEpisodes(Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 1}, nil, files)
	if err != nil {
		t.Fatal(err)
	}
	got := dests(items)
	if len(got) != 2 || !strings.HasSuffix(got["Serie.S01E01.mkv"], "S01E01.mkv") || !strings.HasSuffix(got["Serie.S01E02.mkv"], "S01E02.mkv") {
		t.Errorf("planned %v", got)
	}
}

// One file does not stand for several episodes because the title of its release
// says so (message 544): it would take the place of all of them. Only a double
// in one file, and the largest file for one episode, are taken on the title.
func TestOneFileIsNotSeveralEpisodes(t *testing.T) {
	for _, c := range []struct {
		videos, episodes int
		ok               bool
	}{
		{1, 1, true}, {3, 1, true}, {1, 2, true},
		{2, 2, false}, {1, 3, false}, {6, 6, false}, {10, 10, false},
	} {
		im, root := importer(t)
		files := map[string]int{}
		for i := range c.videos {
			files[fmt.Sprintf("p/%02d - Titolo.avi", i+1)] = 10 + i
		}
		var want []int
		for e := range c.episodes {
			want = append(want, e+1)
		}
		items, err := im.PlanEpisodes(Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 1}, want, write(t, filepath.Join(root, "a"), files))
		if (err == nil) != c.ok {
			t.Errorf("%d videos for %d episodes: %d items, %v", c.videos, c.episodes, len(items), err)
		}
		if c.ok && (len(items) != 1 || !slices.Equal(items[0].Episodes, want)) {
			t.Errorf("%d videos for %d episodes: %+v", c.videos, c.episodes, items)
		}
	}
}

// Which videos are left without saying what they are: with any, the episodes
// read may not be all there is (message 550, 4).
func TestReadEpisodesSaysWhatItDoesNotKnow(t *testing.T) {
	five := []string{"S01E01.mkv", "S01E02.mkv", "S01E03.mkv", "S01E04.mkv", "S01E05.mkv"}
	for _, c := range []struct {
		name   string
		files  []string // one that begins with "~" is tiny
		want   []int
		eps    []int
		unread []string
	}{
		{"every file says its episode", five, nil, []int{1, 2, 3, 4, 5}, nil},
		{"the last one has a title only", append(slices.Clone(five), "Serie - Il finale.mkv"), nil, []int{1, 2, 3, 4, 5}, []string{"Serie - Il finale.mkv"}},
		{"the same in the title of the release", append(slices.Clone(five), "Serie - Il finale.mkv"), []int{1, 2, 3, 4, 5, 6}, []int{1, 2, 3, 4, 5}, []string{"Serie - Il finale.mkv"}},
		{"a number only", []string{"S01E01.mkv", "02 - Due.mkv"}, nil, []int{1}, []string{"02 - Due.mkv"}},
		{"extras, in their folder or tiny", []string{"S01E01.mkv", "S01E02.mkv", "Extra/Il finale.mkv", "~Trailer.mkv", "~S01E02 - Gli attori.mkv"}, nil, []int{1, 2}, nil},
		{"a tiny one that says nothing", []string{"S01E01.mkv", "~Il finale.mkv"}, nil, []int{1}, []string{"~Il finale.mkv"}},
		{"another season", []string{"S01E01.mkv", "S02E01.mkv", "Stagione 1/E02.mkv", "Stagione 2/E03.mkv"}, nil, []int{1, 2}, nil},
		{"one left out beside names with the show", []string{"Serie S01E01.mkv", "Altro/E02.mkv"}, nil, []int{1}, []string{"Altro/E02.mkv"}},
		{"an episode TMDB does not have", []string{"S01E01.mkv", "S01E07.mkv"}, nil, []int{1}, []string{"S01E07.mkv"}},
		{"a double with one TMDB does not have", []string{"S01E05.mkv", "S01E06E07.mkv"}, nil, []int{5, 6}, []string{"S01E06E07.mkv"}},
		{"a number of the title", []string{"S01E01 - 24.mkv", "S01E02 - 3 e 4.mkv", "S01E03.mkv"}, nil, []int{1, 2, 3}, nil},
		{"an episode not wanted", []string{"S01E01.mkv", "S01E02.mkv", "S01E03.mkv"}, []int{1, 2}, []int{1, 2}, nil},
		{"one file that says nothing", []string{"Il finale.mkv"}, []int{6}, []int{6}, nil},
	} {
		im, root := importer(t)
		files := map[string]int{}
		for i, n := range c.files {
			files["p/"+n] = 100 + i
			if strings.HasPrefix(filepath.Base(n), "~") {
				files["p/"+n] = 1
			}
		}
		items, unread, err := im.ReadEpisodes(Media{Title: "Serie", Year: 2024, TMDBID: 7, Season: 1, Known: []int{1, 2, 3, 4, 5, 6}}, c.want, write(t, filepath.Join(root, "a"), files))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var eps []int
		for _, it := range items {
			eps = append(eps, it.Episodes...)
		}
		slices.Sort(eps)
		var left []string
		for _, v := range unread {
			rel, _ := filepath.Rel(filepath.Join(root, "a", "p"), v.Path)
			left = append(left, rel)
		}
		if !slices.Equal(eps, c.eps) || !slices.Equal(left, c.unread) {
			t.Errorf("%s: episodes %v, unread %q; want %v, %q", c.name, eps, left, c.eps, c.unread)
		}
	}
}
