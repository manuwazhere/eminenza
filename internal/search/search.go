// Package search turns what the indexers found into ranked candidates for a
// movie, a show or a season: it builds the query, drops releases that are not
// the title asked for, and ranks the rest with the scoring profile.
package search

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/titles"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Query builds the indexer query for a movie or show and returns it
// with the names a release title must match.
func Query(d tmdb.Details, tv bool, tmdbID, tvdbID, season, episode int) (indexer.Query, []string) {
	names := titles.Names(d)
	q := indexer.Query{
		TV: tv, Titles: titles.Queries(names),
		IMDbID: d.IMDbID, TMDBID: tmdbID, TVDBID: tvdbID, Season: season, Episode: episode,
	}
	if !tv {
		q.Year = d.Year // a show's first air year says nothing about an episode's release
	}
	return q, names
}

// Report is the outcome of a search, ready to print.
type Report struct {
	Names    []string
	Year     int
	Original string // original language from TMDB
	// Thresholds describes MIN_SCORE, MIN_SEEDERS and ALLOW_SD and where
	// their values come from.
	Thresholds string
	Found      int
	Decisions  []scoring.Decision
	Releases   map[string]indexer.Release // by release ID
	Notes      map[string]string          // by release ID: what the filters noticed about a kept release
	Unmatched  []Unmatched                // dropped by the filters (category, size, title, year, episode)

	Indexers       []indexer.Status
	RequestTimeout time.Duration
	SearchTimeout  time.Duration
}

type Unmatched struct {
	indexer.Release
	Reason string
	Code   Code
}

// BlockedTwinReason is why a copy of a blocked download is left out.
const BlockedTwinReason = "stessa release del download bloccato"

// Code tells, in a stable English word, why the filters left a release
// out: saved with the search next to the Italian reason
// (found_releases.reason_code), so that a page can tell the cases apart
// without reading the sentence.
type Code string

const (
	CodeCategory          Code = "category"            // categories all outside movies or TV
	CodeSizeUnknown       Code = "size_unknown"        // no size
	CodeSizeSmall         Code = "size_small"          // under minSize: a sample, subtitles
	CodeOtherTitle        Code = "other_title"         // none of the names searched
	CodePackUnsupported   Code = "pack_unsupported"    // a pack of several seasons, searched without the seasons of the show
	CodePackUnknownSeason Code = "pack_unknown_season" // a complete series with a season TMDB does not have
	CodePackEpisode       Code = "pack_episode"        // a complete series, searched for an episode
	CodePackOtherSeason   Code = "pack_other_season"   // a complete series without the season searched
	CodePackTaken         Code = "pack_taken"          // a complete series with a season not asked for or already taken
	CodeYearOutside       Code = "year_outside"        // a year far from the years of the show
	CodeNoEpisode         Code = "no_episode"          // no season nor episode in the name
	CodeUnknownEpisode    Code = "unknown_episode"     // an episode TMDB does not have
	CodePartialPack       Code = "partial_pack"        // some episodes of the season only
	CodeSeason0Pack       Code = "season0_pack"        // the whole season 0, searched for a special
	CodeSeason0Untagged   Code = "season0_untagged"    // a special whose name does not say S00
	CodeWrongEpisode      Code = "wrong_episode"       // another season or episode
	CodeNamesake          Code = "namesake"            // no year, and possible for a namesake (K3)
	CodeMovieIsShow       Code = "movie_is_show"       // a show, searched for a movie
	CodeYearOff           Code = "year_off"            // a movie of another year
	CodeNoYearLoose       Code = "no_year_loose"       // no year, and a title read that is not exact
	CodeNoYearSmall       Code = "no_year_small"       // no year, and under minSizeNoYear
	CodeNoYearOff         Code = "no_year_off"         // no year, and ALLOW_NO_YEAR=false
	CodeOtherEpisodeTitle Code = "other_episode_title" // the number of the episode, and the title of another one
	CodeBlockedTwin       Code = "blocked_twin"        // with no info hash, the name and size of a blocked download
)

// seasonZeroTagged matches a release name that writes season 0 as such:
// S00E05, S00.E05, S00 E05 or 0x05.
var seasonZeroTagged = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:s0{1,3}[ ._-]?e\d|0x\d)`)

// minSize is the smallest release worth considering: anything smaller is a
// sample, subtitles, a book or a broken item.
const minSize = 50 << 20

// minSizeNoYear is the smallest movie release accepted without a year in its
// name under ALLOW_NO_YEAR=exact.
const minSizeNoYear = 600 << 20

// Options are the filters that can be relaxed.
type Options struct {
	// MaxResolution is the most resolution taken by itself (message 593): a
	// release above it is refused (scoring.HoldToMax). 0: no maximum.
	MaxResolution int
	// Quality is the quality chosen for the title (store.Request.Quality), 0
	// when it follows the settings: MaxResolution is it, and with 2160 those
	// releases come first also over the size limit (scoring.Target.Prefer).
	Quality int
	NoYear  string // ALLOW_NO_YEAR: config.NoYearFalse, NoYearExact (the default when empty) or NoYearTrue

	// Runtime is the length in minutes of the movie or of an episode, already
	// resolved with Profile.Runtime; 0 turns the size limits off.
	Runtime int
	// Animation tells a title of animation (TMDB genre 16): the size limits
	// are reduced by the profile's animationFactor (scoring.Target).
	Animation bool
	// SeasonEpisodes is the number of episodes of the season searched: it
	// sizes season packs and tells a partial pack from a whole season.
	SeasonEpisodes int
	// KnownEpisodes are the numbers of the episodes of the season searched
	// on TMDB: a release with an episode not among them is left out (an
	// automatic search; by hand it can be accepted anyway). Empty: no check.
	KnownEpisodes []int
	// FirstYear and LastYear are the years the seasons of the show came out
	// (TMDB): a release of the show with a year in its name more than one
	// year outside them is left out. Zero: no check.
	FirstYear, LastYear int
	// Excluded are the IDs of releases discarded before; they are rejected.
	Excluded map[string]bool
	// Blocked are the downloads of the request that were blocked: a copy of
	// one with no info hash (BlockedTwin) is left out, as the same torrent.
	Blocked []Copy
	// Italian are the Italian titles (TMDB it-IT and original title), for the
	// rule on releases with no language tag (scoring.Target.Italian).
	Italian []string
	// Series are the regular seasons of the show on TMDB with their episodes,
	// and the seasons a pack of several seasons may take (deviation 13): a
	// pack is kept only when every season of it is free, sized on the sum of
	// its episodes. nil: every pack of several seasons is left out.
	Series *Series
	// Namesakes are the other shows on TMDB with the same title and another
	// year (message 420, K3): a release of the show with no year in its name
	// whose numbers one of them has too is left out (an automatic search; by
	// hand it can be accepted anyway). Empty: no check.
	Namesakes []Namesake
	// Titles are the episodes of the show with their titles on TMDB: a release
	// of an episode that has the title of another one is left out (an automatic
	// search; by hand it can be accepted anyway). One whose titles are not
	// known has none; empty: no check.
	Titles []absolute.Entry
}

// Namesake is another show with the title of the one searched and another
// first year: «DuckTales» (2017) for the show of 1987.
type Namesake struct {
	Title    string
	Year     int
	Episodes map[int]int // its seasons (TMDB) → their episodes
}

// Series is what a search knows of the seasons of a show for a pack of
// several seasons.
type Series struct {
	Episodes map[int]int  // every regular season of the show (TMDB) → its episodes
	Free     map[int]bool // the seasons of the request with nothing sent, chosen or downloading
	// Asked are the seasons of the request; nil: those of Free. A season
	// of the request that is not free leaves the pack out (decision 5 of
	// message 388); one outside it does not (K4c).
	Asked map[int]bool
}

// asked reports whether season n is in the request.
func (sc *Series) asked(n int) bool {
	if sc.Asked == nil {
		return sc.Free[n]
	}
	return sc.Asked[n]
}

// PackSeasons are the seasons a pack of several seasons holds: those of its
// name, every season of the show (episodes) for a "COMPLETE SERIES".
func PackSeasons(info release.Info, episodes map[int]int) []int {
	if len(info.Seasons) > 0 {
		return slices.Clone(info.Seasons)
	}
	out := slices.Collect(maps.Keys(episodes))
	slices.Sort(out)
	return out
}

// PackUse are the seasons of a pack of several seasons that the search of
// season holds free (season among them): the ones it is used for when some
// other season of it is not free (message 416, K4c); nil when every season
// is free, and the pack is used for all.
func PackUse(info release.Info, sc *Series, season int) []int {
	if sc == nil {
		return nil
	}
	seasons := PackSeasons(info, sc.Episodes)
	var use []int
	for _, n := range seasons {
		if sc.Free[n] || n == season {
			use = append(use, n)
		}
	}
	if len(use) == len(seasons) {
		return nil
	}
	return use
}

// UseLabel is «la stagione 1», «le stagioni 1 e 2».
func UseLabel(ns []int) string {
	if len(ns) == 1 {
		return fmt.Sprintf("la stagione %d", ns[0])
	}
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.Itoa(n)
	}
	return "le stagioni " + strings.Join(parts[:len(parts)-1], ", ") + " e " + parts[len(parts)-1]
}

// PartNote is the note of a pack of several seasons used for some of them, the
// only ones asked for: «pacchetto con le stagioni da 1 a 4: si usa solo per la
// 1, l'unica richiesta».
func PartNote(seasons, use []int) string {
	why := "l'unica richiesta"
	if len(use) > 1 {
		why = "le sole richieste"
	}
	return fmt.Sprintf("pacchetto con %s: si usa solo per la %s, %s", packSeasonsText(seasons), eachSeason(use), why)
}

// UsedNote is the note of a pack of several seasons that is a download now: who
// uses it, read from the downloads and not from what a search said of it
// (message 595): «pacchetto con le stagioni da 1 a 4: in uso per la 1 e la 2»,
// «…: in uso per tutte e 4». seasons is empty when its name does not say them.
func UsedNote(seasons, use []int) string {
	if len(seasons) == 0 {
		return "pacchetto di più stagioni: in uso per la " + eachSeason(use)
	}
	of := "la " + eachSeason(use)
	if !slices.ContainsFunc(seasons, func(n int) bool { return !slices.Contains(use, n) }) {
		of = fmt.Sprintf("tutte e %d", len(seasons))
	}
	return fmt.Sprintf("pacchetto con %s: in uso per %s", packSeasonsText(seasons), of)
}

// seasonList is «1, 2 e 4».
func seasonList(ns []int) string {
	return strings.TrimPrefix(strings.TrimPrefix(UseLabel(ns), "la stagione "), "le stagioni ")
}

// eachSeason is «1, la 2 e la 4», after a «la ».
func eachSeason(ns []int) string {
	return strings.NewReplacer(", ", ", la ", " e ", " e la ").Replace(seasonList(ns))
}

// packSeasonsText is «le stagioni da 1 a 4», «le stagioni 1 e 3».
func packSeasonsText(ns []int) string {
	if n := len(ns); n > 2 && ns[n-1]-ns[0] == n-1 {
		return fmt.Sprintf("le stagioni da %d a %d", ns[0], ns[n-1])
	}
	return "le stagioni " + seasonList(ns)
}

// seriesPack tells why a pack of several seasons is left out of the search
// of season q.Season (deviation 13), with its code, "" when it is kept; note
// is what a pack kept for some of its seasons only says.
func seriesPack(info release.Info, q indexer.Query, opts Options) (code Code, reason, note string) {
	if opts.Series == nil {
		return CodePackUnsupported, fmt.Sprintf("pacchetto di più stagioni (%s): non supportato", info.SeasonsLabel()), ""
	}
	seasons := PackSeasons(info, opts.Series.Episodes)
	label := info.SeasonsLabel()
	if info.CompleteSeries && len(info.Seasons) == 0 && len(seasons) > 0 {
		label = fmt.Sprintf("S%02d-S%02d", seasons[0], seasons[len(seasons)-1])
	}
	var unknown []string
	for _, n := range seasons {
		if _, ok := opts.Series.Episodes[n]; !ok {
			unknown = append(unknown, fmt.Sprintf("S%02d", n))
		}
	}
	if len(seasons) == 0 || len(unknown) > 0 {
		return CodePackUnknownSeason, fmt.Sprintf("serie completa (%s): TMDB non ha %s", label, strings.Join(unknown, ", ")), ""
	}
	head := fmt.Sprintf("serie completa · %s · %d puntate", label, scoring.PackEpisodes(info, opts.Series.Episodes))
	switch {
	case q.Episode > 0:
		return CodePackEpisode, fmt.Sprintf("%s: si cerca S%02dE%02d", head, q.Season, q.Episode), ""
	case !slices.Contains(seasons, q.Season):
		return CodePackOtherSeason, fmt.Sprintf("%s: si cerca la stagione %d", head, q.Season), ""
	case !opts.Series.Free[q.Season]:
		return CodePackTaken, fmt.Sprintf("%s: la stagione %d non è nella richiesta o ha già qualcosa", head, q.Season), ""
	}
	for _, n := range seasons {
		if opts.Series.asked(n) && !opts.Series.Free[n] {
			return CodePackTaken, fmt.Sprintf("%s: la stagione %d non è nella richiesta o ha già qualcosa", head, n), ""
		}
	}
	// Some other season not free: the pack is used for the free ones
	// only, after a pack of the season and before the episodes (K4c).
	if use := PackUse(info, opts.Series, q.Season); use != nil {
		return "", "", PartNote(seasons, use)
	}
	return "", "", ""
}

// Evaluate keeps the releases that pass the filters (category, size, title
// and, for movies, year; for shows, the episode) and ranks them; original is
// the title's original language. A release a merge kept out of several with
// the same torrent and different titles (indexer.Release.Others) is taken
// under the title that is accepted.
func Evaluate(rels []indexer.Release, names []string, original string, q indexer.Query, p *scoring.Profile, opts Options) Report {
	r := Report{Names: names, Year: q.Year, Original: original, Found: len(rels),
		Releases: map[string]indexer.Release{}, Notes: map[string]string{}}
	target := scoring.Target{Prefer: scoring.PreferOf(opts.Quality), Original: original, Italian: opts.Italian, Excluded: opts.Excluded, Minutes: opts.Runtime, Animation: opts.Animation, Episodes: opts.SeasonEpisodes, SeasonEpisodes: seriesEpisodes(opts)}
	check := func(rel indexer.Release) (code Code, reason, note string) {
		info := release.Parse(rel.Title)
		code, reason, note = filter(rel, info, names, q, opts)
		if reason == "" && q.TV {
			if reason = ambiguous(info, names, opts.Namesakes); reason != "" {
				code = CodeNamesake
			}
		}
		return code, reason, note
	}
	var cands []scoring.Candidate
	for _, rel := range rels {
		// One torrent with several titles (message 500): the first one that
		// is accepted, from the one with the most seeders; that one when none
		// is. A title refused must not hide the one accepted.
		if len(rel.Others) > 0 {
			titled := rel.Names()
			rel = titled[0]
			for _, o := range titled {
				if _, reason, _ := check(o); reason == "" && p.RankTarget([]scoring.Candidate{candidate(o)}, target)[0].Accepted() {
					rel = o
					break
				}
			}
		}
		code, reason, note := check(rel)
		if reason != "" {
			r.Unmatched = append(r.Unmatched, Unmatched{rel, reason, code})
			continue
		}
		r.Releases[rel.ID()] = rel
		if note != "" {
			r.Notes[rel.ID()] = note
		}
		cands = append(cands, candidate(rel))
	}
	r.Decisions = scoring.HoldToMax(p.RankTarget(cands, target), opts.MaxResolution, q.TV, opts.Quality > 0)
	return r
}

// candidate is a release as the profile ranks it.
func candidate(rel indexer.Release) scoring.Candidate {
	return scoring.Candidate{ID: rel.ID(), Name: rel.Title, Seeders: rel.Seeders, Size: rel.Size}
}

// seriesEpisodes are the episodes of the seasons of the show, nil without
// them.
func seriesEpisodes(opts Options) map[int]int {
	if opts.Series == nil {
		return nil
	}
	return opts.Series.Episodes
}

// filter tells, in Italian and with its code, why a release is left out
// before ranking, or, for a release kept, what is worth noting about it;
// all are empty for an ordinary candidate.
//
// The title matches when the title read from the name is one of names
// (exact), or when one of names appears as whole words anywhere in the name
// (loose: "Der Name Der Rose 1986 ... Il Nome Della Rosa"). A movie release
// needs a year within one of the searched one; without a year it is handled
// by ALLOW_NO_YEAR, and a loose match is never enough.
func filter(rel indexer.Release, info release.Info, names []string, q indexer.Query, opts Options) (code Code, reason, note string) {
	if reason := CategoryMismatch(rel.Categories, q.TV); reason != "" {
		return CodeCategory, reason, ""
	}
	if rel.NoCategory {
		// The site has it and it could not be read: a game or a book would
		// pass for a movie.
		return CodeCategory, "categoria sconosciuta: non letta dall'indexer", ""
	}
	switch {
	case rel.Size <= 0:
		return CodeSizeUnknown, "dimensione sconosciuta (0 MiB)", ""
	case rel.Size < minSize:
		return CodeSizeSmall, fmt.Sprintf("dimensione %s, sotto i 50 MiB", HumanSize(rel.Size)), ""
	}
	if BlockedTwin(rel.Title, rel.InfoHash, rel.Size, opts.Blocked) {
		return CodeBlockedTwin, BlockedTwinReason, ""
	}

	read := strings.Join(append([]string{info.Title}, info.AltTitles...), " / ")
	exact := titles.Matches(info, names, 0)
	if !exact && !titles.ContainsName(info.Name, names) {
		return CodeOtherTitle, fmt.Sprintf("nessun nome cercato nel nome (titolo letto %q)", read), ""
	}
	if !exact {
		note = "nome cercato trovato dentro il nome, titolo letto non esatto"
	}

	if q.TV {
		switch {
		case info.MultiSeason():
			code, reason, use := seriesPack(info, q, opts)
			if reason != "" {
				return code, reason, ""
			}
			if yearOutside(info, names, opts) {
				return CodeYearOutside, fmt.Sprintf("anno %d nel nome, la serie è del %d-%d", info.Year, opts.FirstYear, max(opts.FirstYear, opts.LastYear)), ""
			}
			return "", "", cmp.Or(note, use, "pacchetto di più stagioni: un download per tutte")
		case !info.TV:
			return CodeNoEpisode, "non indica stagione ed episodio", ""
		case yearOutside(info, names, opts):
			span := strconv.Itoa(opts.FirstYear)
			if opts.LastYear > opts.FirstYear {
				span += "-" + strconv.Itoa(opts.LastYear)
			}
			return CodeYearOutside, fmt.Sprintf("anno %d nel nome, la serie è del %s", info.Year, span), ""
		case q.Season > 0 && info.Season == q.Season && len(unknownEpisodes(info.Episodes, opts.KnownEpisodes)) > 0:
			return CodeUnknownEpisode, fmt.Sprintf("contiene %s, TMDB ne ha %d", episodeTags(unknownEpisodes(info.Episodes, opts.KnownEpisodes)), len(opts.KnownEpisodes)), ""
		case q.Episode == 0 && info.Season == q.Season && opts.SeasonEpisodes > 0 && len(info.Episodes) >= opts.SeasonEpisodes:
			return "", "", note // every episode of the season written out: as good as a pack
		case q.Episode == 0 && info.Season == q.Season && len(info.Episodes) > 1:
			total := "?"
			if opts.SeasonEpisodes > 0 {
				total = strconv.Itoa(opts.SeasonEpisodes)
			}
			return CodePartialPack, fmt.Sprintf("pacchetto parziale (%d di %s episodi)", len(info.Episodes), total), ""
		case q.Season == 0 && q.Episode > 0 && info.TV && info.Season == 0 && len(info.Episodes) == 0:
			return CodeSeason0Pack, fmt.Sprintf("pacchetto della stagione 0: si cerca la puntata S00E%02d", q.Episode), ""
		case q.Season == 0 && q.Episode > 0 && info.Covers(0, q.Episode) && !seasonZeroTagged.MatchString(rel.Title):
			// A bare "E05" or " - 05 - " reads as season 0 too: for a
			// special only a name that says S00 is its episode.
			return CodeSeason0Untagged, fmt.Sprintf("non indica la stagione 0 (cercato S00E%02d)", q.Episode), ""
		case !info.Covers(q.Season, q.Episode):
			got := fmt.Sprintf("S%02d", info.Season)
			for _, e := range info.Episodes {
				got += fmt.Sprintf("E%02d", e)
			}
			want := fmt.Sprintf("S%02d", q.Season)
			if q.Episode > 0 {
				want += fmt.Sprintf("E%02d", q.Episode)
			}
			return CodeWrongEpisode, fmt.Sprintf("contiene %s, cercato %s", got, want), ""
		}
		if whose := titleOf(rel.Title, info, names, opts.Titles); whose != "" {
			return CodeOtherEpisodeTitle, "il titolo è quello della " + whose, ""
		}
		return "", "", note
	}

	switch {
	case info.MultiSeason():
		return CodeMovieIsShow, fmt.Sprintf("è una serie con più stagioni (%s), si cerca un film", info.SeasonsLabel()), ""
	case info.TV && info.Season == 0:
		return CodeMovieIsShow, fmt.Sprintf("è una puntata di una serie (episodi %s), si cerca un film", episodeList(info.Episodes)), ""
	case info.TV:
		return CodeMovieIsShow, fmt.Sprintf("è una serie (stagione %d), si cerca un film", info.Season), ""
	case q.Year == 0 || info.Year > 0 && info.Year >= q.Year-1 && info.Year <= q.Year+1:
		return "", "", note
	case info.Year > 0:
		return CodeYearOff, fmt.Sprintf("anno %d, cercato %d (±1)", info.Year, q.Year), ""
	}

	// No year in the name.
	switch cmp.Or(opts.NoYear, config.NoYearExact) {
	case config.NoYearTrue:
		if !exact {
			return CodeNoYearLoose, fmt.Sprintf("anno mancante e titolo letto %q non esatto", read), ""
		}
		return "", "", "anno mancante (ALLOW_NO_YEAR=true)"
	case config.NoYearExact:
		switch {
		case !exact:
			return CodeNoYearLoose, fmt.Sprintf("anno mancante e titolo letto %q non esatto", read), ""
		case rel.Size < minSizeNoYear:
			return CodeNoYearSmall, fmt.Sprintf("anno mancante e dimensione %s sotto i 600 MiB", HumanSize(rel.Size)), ""
		}
		return "", "", "anno mancante, accettata per titolo esatto"
	}
	return CodeNoYearOff, "anno mancante nel nome (ALLOW_NO_YEAR=false)", ""
}

// CategoryMismatch rejects a release only when its Torznab categories are
// known and all outside movies (2000-2999) or TV (5000-5999). "Other"
// (8000-8999), where some indexers (MagnetoDue) file everything, and
// unknown or tracker-specific categories (100000 and up) keep the release.
func CategoryMismatch(cats []int, tv bool) string {
	lo, hi, want := 2000, 2999, "un film"
	if tv {
		lo, hi, want = 5000, 5999, "una serie"
	}
	var known []int
	for _, c := range cats {
		switch {
		case c >= lo && c <= hi, c >= 8000 && c <= 8999:
			return ""
		case c >= 1000 && c <= 7999:
			known = append(known, c)
		}
	}
	if len(known) == 0 {
		return ""
	}
	return fmt.Sprintf("categoria %d (%s), si cerca %s", known[0], categoryName(known[0]), want)
}

var categoryNames = map[int]string{1: "console", 2: "film", 3: "audio", 4: "PC", 5: "TV", 6: "XXX", 7: "libri", 8: "altro"}

func categoryName(c int) string {
	if n, ok := categoryNames[c/1000]; ok {
		return n
	}
	return "sconosciuta"
}

// titleOf is the episode, "S01E06", whose title the name of a release has, when
// it is not one of those its number says; "" otherwise.
func titleOf(name string, info release.Info, show []string, known []absolute.Entry) string {
	if len(known) == 0 || len(info.Episodes) == 0 {
		return ""
	}
	file := absolute.Titled{Path: name, Season: info.Season, Episodes: info.Episodes, Title: release.EpisodeTitle(name)}
	if other, stop := absolute.Against([]absolute.Titled{file}, known, show...); stop {
		return other[0].Label()
	}
	return ""
}

// yearOutside reports whether the name of a release of a show has a year
// more than one year outside the years of its seasons (message 389, G1-3):
// "DuckTales (2017)" for the show of 1987-1990. A year that is one of the
// names searched ("1923", "1883") is the title, not a year.
func yearOutside(info release.Info, names []string, opts Options) bool {
	if opts.FirstYear <= 0 || info.Year <= 0 {
		return false
	}
	last := max(opts.LastYear, opts.FirstYear)
	if info.Year >= opts.FirstYear-1 && info.Year <= last+1 {
		return false
	}
	return !yearIsTitle(info.Year, names)
}

// yearIsTitle reports whether year is one of the names searched, or a part
// of one of them: the title, not a year.
func yearIsTitle(year int, names []string) bool {
	y := strconv.Itoa(year)
	for _, n := range names {
		if slices.Contains(strings.FieldsFunc(n, func(r rune) bool { return r < '0' || r > '9' }), y) {
			return true
		}
	}
	return false
}

// ambiguous tells why a release of a show with no year in its name is left
// out (message 420, K3): its numbers are possible for a namesake too, so it
// may be the other show. "" when the name has a year (one far from the show
// is left out by yearOutside) or the numbers are impossible for every
// namesake: a season it does not have, an episode past its season.
func ambiguous(info release.Info, names []string, namesakes []Namesake) string {
	if info.Year > 0 && !yearIsTitle(info.Year, names) {
		return ""
	}
	var could []string
	for _, ns := range namesakes {
		if possibleFor(info, ns) {
			could = append(could, fmt.Sprintf("%s (%d)", ns.Title, ns.Year))
		}
	}
	if len(could) == 0 {
		return ""
	}
	return "nome senza anno, può essere " + strings.Join(could, " o ")
}

// possibleFor reports whether the numbers of a release are all in the
// seasons of a namesake. A pack of several seasons is impossible for it as
// soon as one of its seasons is not there; a "COMPLETE SERIES" that names no
// season is anyone's.
func possibleFor(info release.Info, ns Namesake) bool {
	if info.MultiSeason() {
		for _, n := range info.Seasons {
			if _, ok := ns.Episodes[n]; !ok {
				return false
			}
		}
		return len(ns.Episodes) > 0
	}
	n, ok := ns.Episodes[info.Season]
	if !ok {
		return false
	}
	for _, e := range info.Episodes {
		if e > n {
			return false
		}
	}
	return true
}

// unknownEpisodes lists the episodes of eps that are not in known; none
// when known is empty (nothing to check against).
func unknownEpisodes(eps, known []int) []int {
	if len(known) == 0 {
		return nil
	}
	var out []int
	for _, e := range eps {
		if !slices.Contains(known, e) {
			out = append(out, e)
		}
	}
	return out
}

// episodeTags writes episodes as in a release name: "E19", "E19-E20" for a
// run, "E19, E21" otherwise.
func episodeTags(eps []int) string {
	run := len(eps) > 1
	for i := 1; i < len(eps); i++ {
		run = run && eps[i] == eps[i-1]+1
	}
	if run {
		return fmt.Sprintf("E%02d-E%02d", eps[0], eps[len(eps)-1])
	}
	parts := make([]string, len(eps))
	for i, e := range eps {
		parts[i] = fmt.Sprintf("E%02d", e)
	}
	return strings.Join(parts, ", ")
}

func episodeList(eps []int) string {
	parts := make([]string, len(eps))
	for i, e := range eps {
		parts[i] = strconv.Itoa(e)
	}
	return strings.Join(parts, ", ")
}

func HumanSize(n int64) string {
	switch {
	case n <= 0:
		return "-"
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	default:
		return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
	}
}
