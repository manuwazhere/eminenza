package view

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// WatchFile is a video of the library that the player can open: a film (all
// zero), or the episodes from First to Last of a season.
type WatchFile struct {
	Season, First, Last int
	Ref                 string // how a page names it to the player
}

func (f WatchFile) holds(season, episode int) bool {
	return f.Season == season && f.First <= episode && episode <= f.Last
}

// FileOf is the file that holds an episode (0 and 0: the film).
func FileOf(files []WatchFile, season, episode int) (WatchFile, bool) {
	i := slices.IndexFunc(files, func(f WatchFile) bool { return f.holds(season, episode) })
	if i < 0 {
		return WatchFile{}, false
	}
	return files[i], true
}

// FirstFile is where a title never watched begins: its first episode, the
// specials only when there is nothing else.
func FirstFile(files []WatchFile) (WatchFile, bool) {
	if len(files) == 0 {
		return WatchFile{}, false
	}
	return slices.MinFunc(files, func(a, b WatchFile) int {
		return cmp.Or(cmp.Compare(seasonOrder(a.Season), seasonOrder(b.Season)), cmp.Compare(a.First, b.First))
	}), true
}

func seasonOrder(season int) int {
	if season == SpecialsNumber {
		return 1 << 30
	}
	return season
}

// ToWatch is what there is to go on with of a title.
type ToWatch struct {
	File     WatchFile
	Position time.Duration // 0: from the beginning
	Duration time.Duration
	Next     bool // the episode after the one watched to the end
	Hidden   bool // taken away from «Continua a guardare» by hand
}

// Percent is how much of it was watched, for the bar: at least 1 once begun, 0
// when it begins or its length is not known.
func (w ToWatch) Percent() int {
	if w.Position <= 0 || w.Duration <= 0 {
		return 0
	}
	return min(max(int(w.Position*100/w.Duration), 1), 100)
}

// Words are the line under a title of «Continua a guardare».
func (w ToWatch) Words(kind string) string {
	left := (w.Duration - w.Position + time.Minute - 1) / time.Minute // rounded up
	if kind == string(tmdb.KindMovie) {
		switch {
		case w.Duration <= 0:
			return "cominciato"
		case left <= 1 || left == 60:
			return "manca " + minutes(max(left, 1))
		}
		return "mancano " + minutes(left)
	}
	code := ItemName(w.File.Season, w.File.First, kind) + " · "
	switch {
	case w.Next:
		return code + "prossima"
	case w.Duration <= 0:
		return code + "cominciata"
	}
	return code + "−" + minutes(max(left, 1))
}

// minutes is "23 min", "2 h", "2 h 05 min".
func minutes(n time.Duration) string {
	switch h, m := n/60, n%60; {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	default:
		return fmt.Sprintf("%d h %02d min", h, m)
	}
}

// Continue is what comes now of a title (message 636), from what was watched
// of it, its files and the episodes TMDB lists: its newest row decides. Half
// way, it is that one; watched to the end, a film is over, and of a show it is
// the episode after the last of that file, in the next season too, the specials
// only after a special. If that one is not in the library there is nothing, and
// there will be when it comes: a later one is never proposed in its place.
func Continue(rows []store.Watched, files []WatchFile, known []store.Episode) (ToWatch, bool) {
	if len(rows) == 0 {
		return ToWatch{}, false
	}
	w := slices.MaxFunc(rows, func(a, b store.Watched) int {
		return cmp.Or(a.WatchedAt.Compare(b.WatchedAt), cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
	out := ToWatch{Position: w.Position, Duration: w.Duration, Hidden: !w.HiddenAt.IsZero()}
	file, there := FileOf(files, w.Season, w.Episode)
	if w.Position > 0 || w.SeenAt.IsZero() {
		out.File = file
		return out, there
	}
	if w.Season == 0 && w.Episode == 0 { // a film
		return ToWatch{}, false
	}
	last := w.Episode
	if there {
		last = file.Last
	}
	season, episode, ok := episodeAfter(w.Season, last, files, known)
	if !ok {
		return ToWatch{}, false
	}
	if out.File, ok = FileOf(files, season, episode); !ok {
		return ToWatch{}, false
	}
	out.Next, out.Position, out.Duration = true, 0, 0
	for _, r := range rows { // begun some other time
		if r.Season == out.File.Season && r.Episode == out.File.First && r.Position > 0 {
			out.Next, out.Position, out.Duration = false, r.Position, r.Duration
		}
	}
	return out, true
}

// episodeAfter is the episode that follows, in the library or not. Of a season
// TMDB has not been read for only the next number is sure.
func episodeAfter(season, episode int, files []WatchFile, known []store.Episode) (int, int, bool) {
	if _, ok := FileOf(files, season, episode+1); ok {
		return season, episode + 1, true
	}
	first := func(season, after int) (n int, read bool) {
		for _, e := range known {
			if e.Season == season {
				read = true
				if e.Episode > after && (n == 0 || e.Episode < n) {
					n = e.Episode
				}
			}
		}
		return n, read
	}
	n, read := first(season, episode)
	if n > 0 {
		return season, n, true
	}
	if !read || season == SpecialsNumber {
		return 0, 0, false
	}
	if n, _ = first(season+1, 0); n == 0 {
		n = 1
	}
	return season + 1, n, true
}

// Step is the episode before or after another one, for ⏮ and ⏭.
type Step struct {
	Ref  string // empty: it cannot be opened
	Code string // empty: there is none, or it is not known
	Text string // what it is, or why it cannot be opened
	Name string // the title of the episode; empty: not known
}

// Beside are the episodes around the file that holds an episode (message 640),
// by the rule of Continue: always the one next to it, in the library or not,
// never one further on.
func Beside(season, episode int, files []WatchFile, known []store.Episode) (before, after Step) {
	first, last := episode, episode
	if f, ok := FileOf(files, season, episode); ok {
		first, last = f.First, f.Last
	}
	step := func(which string, s, e int) Step {
		if f, ok := FileOf(files, s, e); ok {
			code := f.code()
			name := ""
			if i := slices.IndexFunc(known, func(k store.Episode) bool { return k.Season == s && k.Episode == e }); i >= 0 {
				name = known[i].Title
			}
			return Step{Ref: f.Ref, Code: code, Text: which + ": " + code, Name: name}
		}
		code := ItemName(s, e, string(tmdb.KindShow))
		return Step{Code: code, Text: "La " + strings.ToLower(which) + ", " + code + ", non è in libreria"}
	}
	listed := func(s, e int) bool {
		_, there := FileOf(files, s, e)
		return there || slices.ContainsFunc(known, func(k store.Episode) bool { return k.Season == s && k.Episode == e })
	}
	switch s, e, ok := episodeAfter(season, last, files, known); {
	case ok && listed(s, e):
		after = step("Prossima", s, e)
	case ok || season == SpecialsNumber:
		after.Text = "Dopo questa non ci sono altre puntate in libreria"
	default:
		after.Text = "Non si sa quale puntata viene dopo"
	}
	switch s, e, ok := episodeBefore(season, first, files, known); {
	case ok && e > 0:
		before = step("Precedente", s, e)
	case ok:
		before.Text = "Prima di questa non ci sono altre puntate"
	default:
		before.Text = "Non si sa quale puntata viene prima"
	}
	return before, after
}

// code is "S01E02", or "S01E01-E02" for a file with more of them.
func (f WatchFile) code() string {
	name := ItemName(f.Season, f.First, string(tmdb.KindShow))
	if f.Last > f.First {
		name += fmt.Sprintf("-E%02d", f.Last)
	}
	return name
}

// WatchLine is what the player says of the episodes of a file under the name
// of the show: "S01E03 · Il titolo", "S01E01-E02 · Primo / Secondo" (message
// 682). Only the titles that say something, each once; without any, the code.
func WatchLine(season int, episodes []int, known []store.Episode) string {
	line := WatchFile{Season: season, First: slices.Min(episodes), Last: slices.Max(episodes)}.code()
	var titles []string
	for _, k := range known { // by number
		title := strings.Join(strings.Fields(k.Title), " ")
		if k.Season != season || !slices.Contains(episodes, k.Episode) || slices.Contains(titles, title) {
			continue
		}
		// What TMDB writes for an episode without a title.
		if n := strconv.Itoa(k.Episode); title == "" || title == "Episodio "+n || title == "Episode "+n {
			continue
		}
		titles = append(titles, title)
	}
	if len(titles) == 0 {
		return line
	}
	return line + " · " + strings.Join(titles, " / ")
}

// episodeBefore is the episode that comes before, in the library or not:
// episode 0 when this is the first one, false when it is not sure which one it
// is. The last of a season is sure only when TMDB has been read for it.
func episodeBefore(season, episode int, files []WatchFile, known []store.Episode) (int, int, bool) {
	if episode > 1 {
		if _, ok := FileOf(files, season, episode-1); ok {
			return season, episode - 1, true
		}
	}
	last := func(season, before int) (n int, read bool) {
		for _, e := range known {
			if e.Season == season {
				read = true
				if e.Episode < before {
					n = max(n, e.Episode)
				}
			}
		}
		return n, read
	}
	n, read := last(season, episode)
	switch {
	case n > 0:
		return season, n, true
	case episode > 1 && !read:
		return 0, 0, false
	case season <= 1: // the first one, or a special
		return 0, 0, true
	}
	if n, read = last(season-1, 1<<30); !read {
		return 0, 0, false
	}
	for _, f := range files { // one TMDB does not list
		if f.Season == season-1 {
			n = max(n, f.Last)
		}
	}
	return season - 1, n, n > 0
}
