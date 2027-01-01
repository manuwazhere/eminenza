package absolute

import (
	"regexp"
	"slices"
	"strings"
)

// Said is what is known of a release besides the names of its files, for
// ByNumber.
type Said struct {
	Aired    int   // how many episodes of the season came out, 0: not known
	Episodes []int // the episodes its title says ("E01-06")
	First    bool  // its title says it is the first part of the season, or that it is on its way
}

// ByNumber matches files with no title to say their episodes by their numbers
// alone, in the season o. That is so only when they are exactly those of the
// season on TMDB, or of its episodes that came out, or those that the title of
// the release says: a number alone may be one behind (byTitle). They may begin
// with the season (101 is S01E01). A title of the files that is of another
// episode, or of none while TMDB has the one of its number, stops it all.
func ByNumber(files []File, o Order, said Said) (Plan, bool) {
	if len(files) == 0 || len(o.Entries) == 0 {
		return Plan{}, false
	}
	fs := slices.Clone(files)
	slices.SortFunc(fs, func(a, b File) int { return a.Number - b.Number })
	season, less := o.Entries[0].Season, 0
	if h := 100 * season; fs[0].Number > h && fs[len(fs)-1].Number < h+100 {
		less = h
	}
	at := map[int]int{} // episode -> its entry
	for i, e := range o.Entries {
		if e.Season != season {
			return Plan{}, false
		}
		at[e.Episode] = i
	}
	eps := make([]int, len(fs))
	run := true // 1, 2, 3 and so on
	for i, f := range fs {
		eps[i] = f.Number - less
		run = run && eps[i] == i+1
	}
	n := len(o.Entries)
	if !(run && (len(fs) == n || len(fs) == said.Aired || said.First && len(fs) <= n) || len(said.Episodes) > 0 && slices.Equal(eps, said.Episodes)) {
		return Plan{}, false
	}
	r := Result{Order: o.Name, Fits: len(fs) == n, Leftover: n - len(fs)}
	for i, f := range fs {
		j, ok := at[eps[i]]
		if !ok {
			return Plan{}, false
		}
		e, st := o.Entries[j], NoTitle
		if strings.TrimSpace(f.Title) != "" {
			switch places := placesOf(f.Title, o); {
			case slices.Contains(places, place{j, 1}):
				st = OK
			case len(places) > 0 || !untitled(e):
				return Plan{}, false
			}
		}
		r.Rows = append(r.Rows, Row{File: f, Season: season, First: e.Episode, Last: e.Episode, Titles: []string{first(e)}, Status: st})
	}
	return Plan{Best: r, Auto: true, Part: r.Leftover > 0}, true
}

// genericRE is the title TMDB gives to an episode that has none.
var genericRE = regexp.MustCompile(`(?i)^(episodio|episode|puntata|ep\.?|folge|capitolo|chapter)?\s*\d+$`)

// untitled reports whether TMDB has no title of its own for e.
func untitled(e Entry) bool {
	return !slices.ContainsFunc(e.Titles, func(t string) bool {
		t = strings.TrimSpace(t)
		return t != "" && !genericRE.MatchString(t)
	})
}
