package library

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/release"
)

// File is a file of a downloaded torrent.
type File struct {
	Path string // absolute
	Size int64
}

// Item is one file to place in the library.
type Item struct {
	Source   string
	Dest     string // absolute, inside the library folder
	Season   int
	Episodes []int // the episodes the file holds; empty for a movie
	Subtitle bool
	Size     int64
	// Show: a file of a show without its episodes (PlanAsIs), placed in
	// the TV folder all the same.
	Show bool
}

// ErrExists is returned when another file is already at the destination:
// it is never overwritten.
var ErrExists = errors.New("a different file already exists at the destination")

// Importer places downloaded files in the library.
type Importer struct {
	MoviesDir string
	TVDir     string
	Naming    Naming
	// Link makes a hardlink; os.Link when nil. Tests replace it to simulate
	// EXDEV (download and library on different filesystems) and the other
	// errors that fall back to a copy.
	Link func(oldname, newname string) error
	Log  *slog.Logger // slog.Default() when nil
}

// copyFallback lists the hardlink errors that make Place copy instead:
// another filesystem (EXDEV), or a filesystem or mount that refuses
// hardlinks (EPERM, EACCES; e.g. some network shares and FUSE mounts).
var copyFallback = []struct {
	errno syscall.Errno
	name  string
}{{syscall.EXDEV, "EXDEV"}, {syscall.EPERM, "EPERM"}, {syscall.EACCES, "EACCES"}}

// fallbackReason gives the name of the errno when err should fall back to
// a copy, or "" when it should not.
func fallbackReason(err error) string {
	for _, f := range copyFallback {
		if errors.Is(err, f.errno) {
			return f.name
		}
	}
	return ""
}

var (
	videoExts    = []string{".mkv", ".mp4", ".avi", ".m4v", ".mov", ".wmv", ".ts", ".m2ts", ".mpg", ".mpeg", ".webm"}
	subtitleExts = []string{".srt", ".ass", ".ssa", ".sub", ".idx", ".vtt"}
	sampleRE     = regexp.MustCompile(`(?i)(^|[^a-z])samples?([^a-z]|$)`)
)

func ext(path string) string { return strings.ToLower(filepath.Ext(path)) }

// IsSubtitle reports whether path is a subtitle, by its extension.
func IsSubtitle(path string) bool { return slices.Contains(subtitleExts, ext(path)) }

// isSample reports whether the file or one of its folders is a sample.
func isSample(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if sampleRE.MatchString(strings.TrimSuffix(part, filepath.Ext(part))) {
			return true
		}
	}
	return false
}

// sort splits the files into videos and subtitles, leaving out samples and
// everything else (nfo, archives, images...).
func sortFiles(files []File) (videos, subs []File) {
	for _, f := range files {
		if isSample(f.Path) {
			continue
		}
		switch {
		case slices.Contains(videoExts, ext(f.Path)):
			videos = append(videos, f)
		case slices.Contains(subtitleExts, ext(f.Path)):
			subs = append(subs, f)
		}
	}
	return videos, subs
}

// Videos returns the video files, samples left out.
func Videos(files []File) []File {
	videos, _ := sortFiles(files)
	return videos
}

func largest(files []File) File {
	return slices.MaxFunc(files, func(a, b File) int { return cmp.Compare(a.Size, b.Size) })
}

// FilesError is an import that cannot be planned for what the files of the
// torrent are, whatever is in the library: no video, no name that says its
// episode, two files for the same one.
type FilesError struct{ reason string }

func (e *FilesError) Error() string { return e.reason }

// MatchError is an import that cannot be planned because the matching of the
// files of the torrent with TMDB (PlanMapped) is not of what is asked.
type MatchError struct{ reason string }

func (e *MatchError) Error() string { return e.reason }

func twoFiles(episode int, a, b string) error {
	return &FilesError{fmt.Sprintf("episodio %d in due file (%s e %s): import non fatto", episode, filepath.Base(a), filepath.Base(b))}
}

func noVideo(files []File) error {
	if slices.ContainsFunc(files, func(f File) bool { return ext(f.Path) == ".rar" || ext(f.Path) == ".zip" }) {
		return &FilesError{"nessun file video (solo archivi: non vengono estratti)"}
	}
	return &FilesError{"nessun file video"}
}

// PlanMovie chooses the movie file (the largest video, samples left out)
// and the subtitles, and names them.
func (im *Importer) PlanMovie(m Media, files []File) ([]Item, error) {
	if err := checkRoot(im.MoviesDir, "MOVIES_DIR"); err != nil {
		return nil, err
	}
	videos, subs := sortFiles(files)
	if len(videos) == 0 {
		return nil, noVideo(files)
	}
	m.Season, m.Episodes = 0, nil
	rel, err := im.Naming.Path(m)
	if err != nil {
		return nil, err
	}
	v := largest(videos)
	base := filepath.Join(im.MoviesDir, filepath.FromSlash(rel))
	items := []Item{{Source: v.Path, Dest: base + ext(v.Path), Size: v.Size}}
	return im.addSubtitles(items, base, subs, 0, nil), nil
}

// PlanEpisodes maps the videos of a season pack or of an episode release to
// their episodes, read from the file names, and names them. want lists the
// episodes the release was grabbed for; empty means the whole season. With
// m.Known only the episodes TMDB has count: a file of another one is left
// out, and a file of several keeps the known ones in its name. The videos in a
// folder of extras are left out, and those in the folder of another season, and
// so are the specials beside the episodes of a season (WithoutSpecials). A
// single video whose name gives no episode is taken as the release's
// episodes, two at most (a double in one file); of several videos the largest
// is taken for one episode only, and none that says another (ofTitle). Two videos for the same episode
// make the import fail: nothing is guessed.
func (im *Importer) PlanEpisodes(m Media, want []int, files []File) ([]Item, error) {
	items, _, err := im.ReadEpisodes(m, want, files)
	return items, err
}

// ReadEpisodes is PlanEpisodes with the videos of which it is not known what
// they are (unread): those that are neither imported nor known to be something
// else (an extra, an episode of another season or not wanted, the smaller file
// of an episode). With any of them, the episodes of the items may not be all
// those the files have: "Serie - Il finale.mkv" beside five numbered ones. A
// file of an episode TMDB does not have is one too: the numbers of the files
// may not be those of TMDB.
func (im *Importer) ReadEpisodes(m Media, want []int, files []File) (items []Item, unread []File, err error) {
	if err := checkRoot(im.TVDir, "TV_DIR"); err != nil {
		return nil, nil, err
	}
	regular := WithoutSpecials(files, m.Season)
	videos, subs := sortFiles(regular)
	if len(videos) == 0 {
		return nil, nil, noVideo(files)
	}

	videos = ofSeason(videos, m.Season)
	keep := func(eps []int) []int {
		return slices.DeleteFunc(eps, func(e int) bool {
			return len(want) > 0 && !slices.Contains(want, e) || len(m.Known) > 0 && !slices.Contains(m.Known, e)
		})
	}
	type mapped struct {
		file     File
		episodes []int
		led      bool
	}
	var all []mapped
	type reading struct {
		episodes []int
		wide     bool // with the number, the name says more than two episodes
	}
	alone := map[string]reading{} // by path, the names with a number that may be of the title
	var says []File               // the files that say an episode of the season, wanted or not
	for _, v := range videos {
		eps, first := episodesOf(v.Path, m.Season)
		if len(eps) > 0 {
			says = append(says, v)
		}
		if less := episodesAlone(v.Path, m.Season); len(less) > 0 && len(less) < len(eps) {
			alone[v.Path] = reading{keep(less), len(eps) > 2}
		}
		if eps = keep(eps); len(eps) > 0 {
			all = append(all, mapped{v, eps, first})
		}
	}
	// Beside the file of an episode, one five times smaller is an extra of it.
	all = slices.DeleteFunc(slices.Clone(all), func(f mapped) bool {
		return slices.ContainsFunc(all, func(o mapped) bool {
			return tiny(f.file, o.file.Size) && slices.ContainsFunc(f.episodes, func(e int) bool { return slices.Contains(o.episodes, e) })
		})
	})
	// "S01E03 - 04 Title" is a double unless another file has the episode 4:
	// then the number is of the title. So it is when it would make a range of
	// more than two beside other files ("S01E03 - 24"), of episodes not wanted
	// too: of a pack chosen for the episode 6 it is not that one.
	for i, f := range all {
		less, doubt := alone[f.file.Path]
		beside := func(v File) bool { return v.Path != f.file.Path && !tiny(v, f.file.Size) }
		if doubt && (less.wide && slices.ContainsFunc(says, beside) || slices.ContainsFunc(all, func(o mapped) bool {
			theirs := o.episodes
			if l, ok := alone[o.file.Path]; ok {
				theirs = l.episodes
			}
			return o.file.Path != f.file.Path && (less.wide ||
				slices.ContainsFunc(theirs, func(e int) bool { return slices.Contains(f.episodes, e) && !slices.Contains(less.episodes, e) }))
		})) {
			all[i].episodes = less.episodes
		}
	}
	var found, led []mapped
	owner, dirs := map[int]string{}, map[string]bool{}
	for _, f := range all {
		if len(f.episodes) == 0 {
			continue
		}
		if f.led {
			led = append(led, f)
			continue
		}
		for _, e := range f.episodes {
			if other, dup := owner[e]; dup {
				return nil, nil, twoFiles(e, other, f.file.Path)
			}
			owner[e] = f.file.Path
		}
		found = append(found, f)
		dirs[filepath.Dir(f.file.Path)] = true
	}
	// The names that begin with their episode. Beside names with the show they
	// may be extras: only the ones in the same folder, of an episode no other
	// file has, are taken, and a pack is imported as it always was.
	named := len(found) > 0
	if named {
		led = slices.DeleteFunc(led, func(f mapped) bool {
			return !dirs[filepath.Dir(f.file.Path)] || slices.ContainsFunc(f.episodes, func(e int) bool { return owner[e] != "" })
		})
	}
	for i, f := range led {
		shared := 0
		other := slices.IndexFunc(led, func(o mapped) bool {
			j := slices.IndexFunc(o.episodes, func(e int) bool { return slices.Contains(f.episodes, e) })
			if j >= 0 {
				shared = o.episodes[j]
			}
			return j >= 0 && o.file.Path != f.file.Path
		})
		switch {
		case other < 0:
			found = append(found, led[i])
		case !named:
			return nil, nil, twoFiles(shared, f.file.Path, led[other].file.Path)
		}
	}
	if len(found) == 0 {
		switch {
		case len(want) == 0:
			return nil, nil, &FilesError{"nessun file video con un numero di episodio riconoscibile"}
		case len(want) > 2 || len(want) == 2 && len(videos) > 1:
			// The title says several episodes and no name says which is
			// which: one file does not stand for all of them, or it would
			// take their place in the library.
			return nil, nil, &FilesError{fmt.Sprintf("la release è di %d puntate, ma i nomi dei suoi file non dicono quali: import non fatto", len(want))}
		}
		alone := len(videos) == 1 && len(regular) == len(files)
		v, eps, ok := ofTitle(videos, m.Season, want, m.Pack, alone)
		if !ok {
			return nil, nil, &FilesError{fmt.Sprintf("i nomi dei file dicono altre puntate, o non dicono qual è quella della release (%s e altri): import non fatto", filepath.Base(largest(videos).Path))}
		}
		found = []mapped{{file: v, episodes: eps}}
	}

	taken := map[string][]int{} // by path
	covered := map[int]bool{}
	for _, f := range found {
		taken[f.file.Path] = f.episodes
		for _, e := range f.episodes {
			covered[e] = true
		}
	}
	for _, v := range videos {
		if !im.explained(v, m, want, taken, covered) {
			unread = append(unread, v)
		}
	}
	for _, f := range found {
		mm := m
		mm.Episodes = f.episodes
		rel, err := im.Naming.Path(mm)
		if err != nil {
			return nil, nil, err
		}
		base := filepath.Join(im.TVDir, filepath.FromSlash(rel))
		items = append(items, Item{Source: f.file.Path, Dest: base + ext(f.file.Path), Season: m.Season, Episodes: f.episodes, Size: f.file.Size})
		var mine []File
		for _, s := range subs {
			if eps, _ := episodesOf(s.Path, m.Season); len(found) == 1 || slices.Equal(eps, f.episodes) {
				mine = append(mine, s)
			}
		}
		items = im.addSubtitles(items, base, mine, m.Season, f.episodes)
	}
	return items, unread, nil
}

// explained reports whether it is known what a video of a torrent is, extras
// and folders of other seasons left out already: taken are the videos imported
// with their episodes, covered all of those.
func (im *Importer) explained(v File, m Media, want []int, taken map[string][]int, covered map[int]bool) bool {
	name, _ := release.FileName(strings.TrimSuffix(filepath.Base(v.Path), filepath.Ext(v.Path)))
	info := release.Parse(name)
	eps, in := taken[v.Path]
	says, _ := episodesOf(v.Path, m.Season)
	if len(says) == 0 {
		// Taken on the title of the release, or of another season by its name.
		return in || len(info.Episodes) > 0 && info.Season != m.Season
	}
	if in && slices.Equal(eps, episodesAlone(v.Path, m.Season)) {
		return true // the rest of the number is of the title
	}
	return !slices.ContainsFunc(says, func(e int) bool {
		return !covered[e] && (len(m.Known) > 0 && !slices.Contains(m.Known, e) || len(want) == 0 || slices.Contains(want, e))
	})
}

// Mapped is a video of a pack in absolute numbering with the season and the
// episodes a confirmed matching gives it (absolute_map, deviation 12).
type Mapped struct {
	Path     string // absolute, as in File
	Season   int
	Episodes []int
}

// PlanMapped names the videos of a pack whose episodes come from a matching
// instead of their names: only the rows of m.Season count, the files of
// other seasons are left out, and so is a video the matching does not name.
// With m.Known only the episodes TMDB has count, as in PlanEpisodes. A
// subtitle follows the video whose name its own starts with, in the same
// folder. A row whose file is not among files (not in the torrent, or not
// downloaded) or is not a video, and an episode in two rows, make the import
// fail: the matching is not what the torrent holds, and nothing is guessed.
func (im *Importer) PlanMapped(m Media, rows []Mapped, files []File) ([]Item, error) {
	if err := checkRoot(im.TVDir, "TV_DIR"); err != nil {
		return nil, err
	}
	videos, subs := sortFiles(files)
	byPath := map[string]File{}
	for _, v := range videos {
		byPath[v.Path] = v
	}
	var items []Item
	owner := map[int]string{}
	seen := false
	for _, r := range rows {
		if r.Season != m.Season {
			continue
		}
		seen = true
		v, ok := byPath[r.Path]
		if !ok {
			if slices.ContainsFunc(files, func(f File) bool { return f.Path == r.Path }) {
				return nil, &MatchError{fmt.Sprintf("abbinamento: %s non è un file video", filepath.Base(r.Path))}
			}
			return nil, &MatchError{fmt.Sprintf("abbinamento: %s non è nel torrent o non è scaricato", filepath.Base(r.Path))}
		}
		eps := slices.Clone(r.Episodes)
		if len(m.Known) > 0 {
			eps = slices.DeleteFunc(eps, func(e int) bool { return !slices.Contains(m.Known, e) })
		}
		if len(eps) == 0 {
			continue
		}
		for _, e := range eps {
			if other, dup := owner[e]; dup {
				return nil, &MatchError{fmt.Sprintf("abbinamento: episodio %d in due file (%s e %s): import non fatto", e, filepath.Base(other), filepath.Base(v.Path))}
			}
			owner[e] = v.Path
		}
		mm := m
		mm.Episodes = eps
		rel, err := im.Naming.Path(mm)
		if err != nil {
			return nil, err
		}
		base := filepath.Join(im.TVDir, filepath.FromSlash(rel))
		items = append(items, Item{Source: v.Path, Dest: base + ext(v.Path), Season: m.Season, Episodes: eps, Size: v.Size})
		var mine []File
		for _, s := range subs {
			if subtitleOf(s.Path, v.Path) {
				mine = append(mine, s)
			}
		}
		items = im.addSubtitles(items, base, mine, m.Season, eps)
	}
	if !seen {
		return nil, &MatchError{fmt.Sprintf("abbinamento: nessun file della stagione %d", m.Season)}
	}
	if len(items) == 0 {
		return nil, &MatchError{fmt.Sprintf("abbinamento: nessuna puntata della stagione %d è su TMDB", m.Season)}
	}
	return items, nil
}

// subtitleOf reports whether the subtitle sub belongs to the video: same
// folder, and its name is the name of the video, or starts with it followed
// by something that is not a letter or a digit ("… 051 - Titolo.it.srt").
func subtitleOf(sub, video string) bool {
	if filepath.Dir(sub) != filepath.Dir(video) {
		return false
	}
	s := strings.ToLower(strings.TrimSuffix(filepath.Base(sub), filepath.Ext(sub)))
	v := strings.ToLower(strings.TrimSuffix(filepath.Base(video), filepath.Ext(video)))
	rest, ok := strings.CutPrefix(s, v)
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	r := []rune(rest)[0]
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// PlanAsIs places the videos and subtitles of a torrent of a show as they
// are (message 389, G1-4: «Importa così com'è»): under the folder of the show
// (the first folder of the episode format), each with its path under
// savePath, without the folder of the torrent itself when every file is in
// it, each part cleaned as a name. Which episodes they are is not said:
// Jellyfin reads their names.
func (im *Importer) PlanAsIs(m Media, savePath string, files []File) ([]Item, error) {
	if err := checkRoot(im.TVDir, "TV_DIR"); err != nil {
		return nil, err
	}
	videos, subs := sortFiles(files)
	if len(videos) == 0 {
		return nil, noVideo(files)
	}
	mm := m
	mm.Season, mm.Episodes = max(m.Season, 1), []int{1}
	rel, err := im.Naming.Path(mm)
	if err != nil {
		return nil, err
	}
	show, _, _ := strings.Cut(rel, "/")
	all := append(slices.Clone(videos), subs...)
	parts := make([][]string, len(all))
	common := ""
	for i, f := range all {
		r, err := filepath.Rel(savePath, f.Path)
		if err != nil || r == "." || strings.HasPrefix(filepath.ToSlash(r), "../") {
			return nil, fmt.Errorf("file %q fuori dalla cartella del torrent", f.Path)
		}
		parts[i] = strings.Split(filepath.ToSlash(r), "/")
		switch {
		case len(parts[i]) < 2:
			common = "/" // a file at the top: no folder to leave out
		case i == 0:
			common = parts[i][0]
		case common != parts[i][0]:
			common = "/"
		}
	}
	var items []Item
	for i, f := range all {
		p := parts[i]
		if common != "/" {
			p = p[1:]
		}
		clean := make([]string, len(p))
		for k, part := range p {
			if clean[k] = Clean(part); clean[k] == "" {
				return nil, fmt.Errorf("nome non valido nel torrent: %q", f.Path)
			}
		}
		dest := filepath.Join(append([]string{im.TVDir, show}, clean...)...)
		if !Inside(im.TVDir, dest) {
			return nil, fmt.Errorf("destination %q outside the library folder %q", dest, im.TVDir)
		}
		items = append(items, Item{Source: f.Path, Dest: dest, Season: m.Season, Subtitle: i >= len(videos), Size: f.Size, Show: true})
	}
	return items, nil
}

// numberRE is the first number of the name of a file that may be of its
// episode: "03 - Title", "103.avi", "Show 003 - Title", "Show 103 [1080p]".
var numberRE = regexp.MustCompile(`(?:^|[ ._-])(\d{2,4})(?:[ ._\[(-]|$)`)

// numberOf is the episode of the season that the number of a file says, 0 when
// it has none. It is a hint, among the files of an episode already known.
func numberOf(path string, season int) int {
	sm := numberRE.FindStringSubmatch(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	if sm == nil {
		return 0
	}
	n, _ := strconv.Atoi(sm[1])
	if n/100 == season {
		n %= 100
	}
	if n > 99 {
		return 0 // a year, or a count across the seasons
	}
	return n
}

// ofTitle is the video of the episodes of a release, one or two, when no name
// says them, with the episodes it is taken for. A video alone is taken on the
// title, or on the word of who linked it (alone: with no special beside it, or
// its own name counts). Of several, the one with the number of
// the episode, or the largest of those that say no other, when it is twice as
// large as the next; ok is false otherwise, and when every one says another, or
// has the number of another: nothing is guessed. A file with the number of the
// second of two is not a double.
func ofTitle(videos []File, season int, want []int, pack, alone bool) (v File, eps []int, ok bool) {
	v = largest(videos)
	if !alone {
		if pack && !allNumbered(videos, season) {
			return File{}, nil, false // "Stanza 101" beside "Il finale"
		}
		var one, rest []File
		numbered := 0
		for _, f := range videos {
			if saysAnother(f.Path, season) {
				continue
			}
			rest = append(rest, f)
			switch n := numberOf(f.Path, season); {
			case n == want[0] && !tiny(f, v.Size):
				one = append(one, f)
			case n > 0:
				numbered++
			}
		}
		switch {
		case len(one) > 0:
			rest = one
		case numbered == len(rest): // or there is none
			return File{}, nil, false
		}
		v = largest(rest)
		if len(one) == 0 && slices.ContainsFunc(rest, func(f File) bool { return f.Path != v.Path && f.Size > v.Size/2 }) {
			return File{}, nil, false // about as large as it, and nothing tells them apart
		}
	}
	if len(want) == 2 && numberOf(v.Path, season) == want[1] {
		want = want[1:]
	}
	return v, want, true
}

// allNumbered reports whether every video has a number of its own, all at the
// beginning of the name or all after it: the numbers are of the episodes.
func allNumbered(videos []File, season int) bool {
	seen, first := map[int]bool{}, 0
	for _, v := range videos {
		n := numberOf(v.Path, season)
		if n == 0 || seen[n] {
			return false
		}
		seen[n] = true
		if c := filepath.Base(v.Path)[0]; c >= '0' && c <= '9' {
			first++
		}
	}
	return first == 0 || first == len(videos)
}

// saysAnother reports whether the name of a file says an episode itself: it is
// none of those wanted, or the file would have been taken for it. Of the
// specials only a name with S00 says one.
func saysAnother(path string, season int) bool {
	name, _ := release.FileName(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	info := release.Parse(name)
	return len(info.Episodes) > 0 && (season > 0 || info.Season > 0 || release.SpecialEpisodes(name) != nil)
}

// extrasRE is the name of a folder of extras, in full; the one of season 0 is
// one too.
var extrasRE = regexp.MustCompile(`(?i)^(extras?|bonus|featurettes?|trailers?|interviews?|interviste|special[is]?|contenuti (extra|speciali)|dietro le quinte|behind the scenes|deleted scenes|scene (eliminate|tagliate)|((season|stagione)[ ._]?|s)00?)$`)

// extraWordRE is a word of the name of an extra; an episode may be called so
// too, and is as large as the others.
var extraWordRE = regexp.MustCompile(`(?i)(^|[^\pL])(anteprim[ae]|preview|promo|teaser|trailer|dietro le quinte|making of|backstage|interviste?|riassunto|recap)([^\pL]|$)`)

// tiny reports whether a video is less than a fifth of size: no episode beside
// another of that size.
func tiny(v File, size int64) bool { return v.Size < size/5 }

// ofSeason are the videos that may be of a season: those in a folder of extras
// (but for the specials, which are among them) or of another season left out.
func ofSeason(videos []File, season int) []File {
	if season > 0 {
		videos = WithoutExtras(videos)
	}
	return slices.DeleteFunc(slices.Clone(videos), func(v File) bool { return otherSeason(v.Path, season, videos) })
}

// SeasonVideo is a video of a torrent that may be of a season, with the
// episodes of the season its name says, none when it says none.
type SeasonVideo struct {
	Path     string
	Episodes []int
}

// SeasonVideos are the videos of a torrent among which ReadEpisodes looks for
// the episodes of a season.
func SeasonVideos(season int, files []File) []SeasonVideo {
	videos, _ := sortFiles(WithoutSpecials(files, season))
	var out []SeasonVideo
	for _, v := range ofSeason(videos, season) {
		eps, _ := episodesOf(v.Path, season)
		out = append(out, SeasonVideo{v.Path, eps})
	}
	return out
}

// WithoutSpecials leaves out of the files of a torrent, for a season, those whose
// name says season 0 itself ("S00E01", "0x01"): beside its episodes they count
// for nothing, whatever their number and their size. A torrent that has nothing
// else, but for the extras, stays as it is.
func WithoutSpecials(files []File, season int) []File {
	if season == 0 {
		return files
	}
	out := slices.DeleteFunc(slices.Clone(files), func(f File) bool {
		name, _ := release.FileName(strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path)))
		return release.SpecialEpisodes(name) != nil
	})
	regular := func(v File) bool { return !InExtras(v.Path) }
	if left := Videos(out); len(left) == 0 || slices.ContainsFunc(Videos(files), regular) && !slices.ContainsFunc(left, regular) {
		return files
	}
	return out
}

// WithoutExtras leaves out the videos in a folder of extras, whatever their
// names say ("Extra/S01E04 - Anteprima"), when there are others: a show may be
// called so. Of the others, a tiny one whose name has a word of the extras.
func WithoutExtras(videos []File) []File {
	out := slices.DeleteFunc(slices.Clone(videos), func(v File) bool {
		return InExtras(v.Path) || extraWordRE.MatchString(filepath.Base(v.Path)) && tiny(v, largest(videos).Size)
	})
	if len(out) == 0 {
		return videos
	}
	return out
}

// InExtras reports whether a file is in a folder of extras.
func InExtras(path string) bool {
	return slices.ContainsFunc(strings.Split(filepath.ToSlash(filepath.Dir(path)), "/"), func(d string) bool { return extrasRE.MatchString(strings.TrimSpace(d)) })
}

// FolderSeason is the season the nearest folder of a file that says one says,
// 0 when none does or it says several ("Serie S01-S03").
func FolderSeason(path string) int {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if info := release.Parse("x " + filepath.Base(dir)); info.TV && (info.Season > 0 || info.MultiSeason()) {
			if info.MultiSeason() {
				return 0
			}
			return info.Season
		}
		if up := filepath.Dir(dir); up == dir || up == "." {
			return 0
		}
	}
}

// otherSeason reports whether a video whose name says no season is in the
// folder of another one ("Stagione 2/Ep. 01.mkv"), in a torrent that has one
// of this season too: names of folders that never say it do not count.
func otherSeason(path string, season int, videos []File) bool {
	if season <= 0 || slices.Contains([]int{0, season}, FolderSeason(path)) {
		return false
	}
	name, _ := release.FileName(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	return release.Parse(name).Season == 0 && slices.ContainsFunc(videos, func(v File) bool { return FolderSeason(v.Path) == season })
}

// episodesAlone is episodesOf when the number after the episode is taken for
// the title, nil for a name that has none (release.WithoutTitleNumber).
func episodesAlone(path string, season int) []int {
	name, ok := release.WithoutTitleNumber(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	if !ok {
		return nil
	}
	eps, _ := episodesOf(filepath.Join(filepath.Dir(path), name)+filepath.Ext(path), season)
	return eps
}

// episodesOf reads the episodes of season from a file name. A name with
// episodes but no season ("Episodio 3") counts for any season, except season
// 0: PlanEpisodes of a show asks for season 0 only for its specials, and a
// file is one of them only when its name says S00 itself. Such a name is of no
// other season: "S00E01" is not the episode 1 of the first. led: the name begins
// with its episode, with no show before it (release.FileName).
func episodesOf(path string, season int) (eps []int, led bool) {
	name, led := release.FileName(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	info := release.Parse(name)
	switch {
	case !info.TV, len(info.Episodes) == 0,
		(season == 0) != (release.SpecialEpisodes(name) != nil),
		info.Season != season && info.Season != 0:
		return nil, led
	}
	return slices.Clone(info.Episodes), led
}

// addSubtitles names the subtitles after their video: base.it.srt,
// base.en.forced.srt, base.srt when the language is not in the name; a
// number keeps two names apart.
func (im *Importer) addSubtitles(items []Item, base string, subs []File, season int, episodes []int) []Item {
	for _, s := range subs {
		suffix := subtitleSuffix(s.Path)
		dest := base + suffix + ext(s.Path)
		for n := 2; slices.ContainsFunc(items, func(it Item) bool { return it.Dest == dest }); n++ {
			dest = fmt.Sprintf("%s%s.%d%s", base, suffix, n, ext(s.Path))
		}
		items = append(items, Item{Source: s.Path, Dest: dest, Season: season, Episodes: episodes, Subtitle: true, Size: s.Size})
	}
	return items
}

var subtitleLangs = map[string]string{
	"it": "it", "ita": "it", "italian": "it", "italiano": "it",
	"en": "en", "eng": "en", "english": "en", "inglese": "en",
}

func subtitleSuffix(path string) string {
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	words := strings.FieldsFunc(name, func(r rune) bool { return r < 'a' || r > 'z' })
	lang, forced := "", false
	for _, w := range words {
		if l, ok := subtitleLangs[w]; ok && lang == "" {
			lang = l
		}
		forced = forced || w == "forced"
	}
	suffix := ""
	if lang != "" {
		suffix = "." + lang
	}
	if forced {
		suffix += ".forced"
	}
	return suffix
}

func checkRoot(dir, key string) error {
	if dir == "" {
		return fmt.Errorf("%s non impostata: import non fatto", key)
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%s deve essere un percorso assoluto: %q", key, dir)
	}
	return nil
}

// Conflict reports, before anything is placed, why Place would refuse the
// file: another file at the destination (ErrExists), or the downloaded file
// not readable. Nil when it would place it, or when the same file is there. One
// of the same size may be a copy of it: Place says it, that reads them.
func (im *Importer) Conflict(it Item) error {
	src, err := os.Stat(it.Source)
	if err != nil {
		return fmt.Errorf("read downloaded file: %w", err)
	}
	dst, err := os.Stat(it.Dest)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("check destination: %w", err)
	case os.SameFile(src, dst), sameSize(src, dst):
		return nil
	}
	return fmt.Errorf("%s: %w", it.Dest, ErrExists)
}

// Place puts one planned file in the library: a hardlink, or a copy when the
// hardlink fails with EXDEV, EPERM or EACCES (logged with the cause). method is "hardlink", "copy" or
// "existing" (the same file is already there, or a copy of it byte for byte, as
// an import by copies that was interrupted leaves). A different file at the
// destination gives ErrExists. Only the comparison stops with ctx.
func (im *Importer) Place(ctx context.Context, it Item) (method string, err error) {
	log := im.Log
	if log == nil {
		log = slog.Default()
	}
	root := im.MoviesDir
	if len(it.Episodes) > 0 || it.Show {
		root = im.TVDir
	}
	if !Inside(root, it.Dest) {
		return "", fmt.Errorf("destination %q outside the library folder %q", it.Dest, root)
	}
	src, err := os.Stat(it.Source)
	if err != nil {
		return "", fmt.Errorf("read downloaded file: %w", err)
	}
	if dst, err := os.Stat(it.Dest); err == nil {
		if os.SameFile(src, dst) {
			return "existing", nil
		}
		if !sameSize(src, dst) {
			return "", fmt.Errorf("%s: %w", it.Dest, ErrExists)
		}
		start := time.Now()
		log.Info("a file of the same size is at the destination: comparing them", "source", it.Source, "dest", it.Dest, "bytes", src.Size())
		same, err := sameContent(ctx, it.Source, it.Dest)
		log.Info("comparison with the file at the destination ended", "dest", it.Dest, "same", same, "took", time.Since(start).Round(time.Millisecond), "err", err)
		switch {
		case err != nil:
			return "", fmt.Errorf("compare with the file at the destination: %w", err)
		case !same:
			return "", fmt.Errorf("%s: %w", it.Dest, ErrExists)
		}
		dropPublished(it.Dest, dst, log)
		return "existing", nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("check destination: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(it.Dest), 0o755); err != nil {
		return "", fmt.Errorf("create library folder: %w", err)
	}
	link := im.Link
	if link == nil {
		link = os.Link
	}
	err = link(it.Source, it.Dest)
	if err == nil {
		return "hardlink", nil
	}
	reason := fallbackReason(err)
	if reason == "" {
		return "", fmt.Errorf("hardlink: %w", err)
	}
	log.Warn("hardlink failed, copying instead", "reason", reason, "err", err, "source", it.Source, "dest", it.Dest)
	if err := copyFile(it.Source, it.Dest, link, log); err != nil {
		return "", err
	}
	return "copy", nil
}

// sameSize reports whether two files that are not the same one may have the same
// bytes: for two different videos the size hardly ever is.
func sameSize(a, b os.FileInfo) bool {
	return a.Mode().IsRegular() && b.Mode().IsRegular() && a.Size() == b.Size()
}

// sameContent reports whether two files have the same bytes. They may be tens of
// GiB on a slow disk: it stops with ctx.
func sameContent(ctx context.Context, a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	ended := func(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }
	ba, bb := make([]byte, 1<<20), make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n, aerr := io.ReadFull(fa, ba)
		if aerr != nil && !ended(aerr) {
			return false, aerr
		}
		m, berr := io.ReadFull(fb, bb)
		if berr != nil && !ended(berr) {
			return false, berr
		}
		if !bytes.Equal(ba[:n], bb[:m]) {
			return false, nil
		}
		if aerr != nil { // the end of both
			return true, nil
		}
	}
}

// dropPublished removes the ".partial" name of a copy that was published at dst
// and interrupted before it went: only when it is the very file at dst.
func dropPublished(dst string, there os.FileInfo, log *slog.Logger) {
	tmp := dst + ".partial"
	if st, err := os.Lstat(tmp); err != nil || !os.SameFile(st, there) {
		return
	}
	if err := os.Remove(tmp); err != nil {
		log.Warn("partial file of a copy not removed", "path", tmp, "err", err)
	}
}

// copyFile copies src to a ".partial" file next to dst and publishes it once
// complete, so a half copy never looks like a library file. It is published
// with a hardlink of the partial file, which fails if dst exists: a file
// that appeared there during the copy is never overwritten (ErrExists). On a
// filesystem that refuses hardlinks it renames instead, after checking that
// dst is still free.
func copyFile(src, dst string, link func(oldname, newname string) error, log *slog.Logger) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	defer in.Close()
	tmp := dst + ".partial"
	os.Remove(tmp) // left by an interrupted copy
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(tmp)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err = out.Sync(); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	if err = out.Close(); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	lerr := link(tmp, dst)
	switch {
	case lerr == nil:
		if rerr := os.Remove(tmp); rerr != nil {
			log.Warn("partial file of a copy not removed", "path", tmp, "err", rerr)
		}
		return nil
	case errors.Is(lerr, os.ErrExist):
		err = fmt.Errorf("%s: %w", dst, ErrExists) // the deferred function removes tmp
		return err
	}
	// No hardlinks here: rename, if the name is still free.
	if _, serr := os.Lstat(dst); !errors.Is(serr, os.ErrNotExist) {
		err = fmt.Errorf("%s: %w", dst, ErrExists)
		return err
	}
	log.Debug("hardlink of the copy refused, renaming it", "dest", dst, "err", lerr)
	if err = os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	return nil
}

// Inside reports whether path is strictly inside dir. Both must be absolute;
// the folder itself does not count.
func Inside(dir, path string) bool {
	if !filepath.IsAbs(dir) || !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
