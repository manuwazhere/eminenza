package library

import (
	"path/filepath"
	"slices"
	"testing"
)

// With the episodes TMDB has (Media.Known) a file of another episode is
// left out, and a file of several keeps the known ones in its name (message
// 389, G1-2: S03E19 and S03E20 of a season of 18, outcome 383).
func TestPlanEpisodesOnlyThoseTMDBHas(t *testing.T) {
	im, root := importer(t)
	known := make([]int, 18)
	for i := range known {
		known[i] = i + 1
	}
	m := Media{Title: "DuckTales", Year: 1987, TMDBID: 720, Season: 3, Known: known}
	files := write(t, filepath.Join(root, "a"), map[string]int{
		"p/DuckTales S03e17.mkv":     10,
		"p/DuckTales S03e18-19.mkv":  10,
		"p/DuckTales S03e20.mkv":     10,
		"p/DuckTales S03e20.ita.srt": 1,
	})
	for _, want := range [][]int{nil, {17, 18, 19, 20}} {
		items, err := im.PlanEpisodes(m, want, files)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, it := range items {
			got = append(got, filepath.Base(it.Dest))
			if slices.ContainsFunc(it.Episodes, func(e int) bool { return e > 18 }) {
				t.Errorf("want %v: %s holds %v", want, it.Dest, it.Episodes)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, []string{"DuckTales (1987) - S03E17.mkv", "DuckTales (1987) - S03E18.mkv"}) {
			t.Errorf("want %v: items %v, want S03E17 and S03E18 only", want, got)
		}
	}
	// Without Known, as before.
	m.Known = nil
	if items, err := im.PlanEpisodes(m, nil, files); err != nil || len(items) != 4 {
		t.Errorf("no episodes known: %d items, %v", len(items), err)
	}
}
