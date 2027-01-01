// Package library imports downloaded files into the movie and TV folders,
// renamed the way Jellyfin expects, and removes them again.
//
// Files are hardlinked from the download folder; when the two folders are on
// different filesystems (EXDEV) they are copied. An existing file is never
// overwritten, and nothing is ever written outside the library folders.
package library

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Default name formats: Jellyfin's, with the TMDB id in the folder so the
// match does not depend on the title. The extension is added to the last
// part.
const (
	DefaultMovieFormat   = "{title} ({year}) [tmdbid-{tmdb}]/{title} ({year})"
	DefaultEpisodeFormat = "{title} ({year}) [tmdbid-{tmdb}]/Season {season:00}/{title} ({year}) - S{season:00}E{episode:00}"
)

// Naming holds the parsed name formats.
//
// Tokens: {title} (Italian title from TMDB), {year}, {tmdb} (TMDB id),
// {quality} (e.g. Bluray-1080p), and for episodes {season} and {episode}.
// ":00" pads a number to two digits ({season:00} = 01). A file holding
// several episodes gets {episode} as "01-E02". "/" separates folders.
type Naming struct {
	movie, episode string
}

var tokenRE = regexp.MustCompile(`\{([a-z]+)(:0+)?\}`)

var tokens = map[string]bool{"title": true, "year": true, "tmdb": true, "quality": true, "season": true, "episode": true}

// ParseNaming checks the formats; an empty one means the default.
func ParseNaming(movie, episode string) (Naming, error) {
	if movie == "" {
		movie = DefaultMovieFormat
	}
	if episode == "" {
		episode = DefaultEpisodeFormat
	}
	var errs []error
	if err := checkFormat(movie, false); err != nil {
		errs = append(errs, fmt.Errorf("MOVIE_FORMAT: %w", err))
	}
	if err := checkFormat(episode, true); err != nil {
		errs = append(errs, fmt.Errorf("EPISODE_FORMAT: %w", err))
	}
	if err := errors.Join(errs...); err != nil {
		return Naming{}, err
	}
	return Naming{movie: movie, episode: episode}, nil
}

func checkFormat(format string, episode bool) error {
	if strings.HasPrefix(format, "/") || strings.HasSuffix(format, "/") || strings.Contains(format, "//") {
		return fmt.Errorf("%q: folders must not be empty", format)
	}
	used := map[string]bool{}
	for _, m := range tokenRE.FindAllStringSubmatch(format, -1) {
		if !tokens[m[1]] {
			return fmt.Errorf("%q: unknown token {%s}", format, m[1])
		}
		if !episode && (m[1] == "season" || m[1] == "episode") {
			return fmt.Errorf("%q: {%s} is for episodes only", format, m[1])
		}
		used[m[1]] = true
	}
	rest := tokenRE.ReplaceAllString(format, "")
	if strings.ContainsAny(rest, "{}") {
		return fmt.Errorf("%q: malformed token", format)
	}
	if episode && !used["episode"] {
		return fmt.Errorf("%q: {episode} is required", format)
	}
	return nil
}

// Media is what a name is made of.
type Media struct {
	Title    string
	Year     int
	TMDBID   int
	Quality  string
	Season   int
	Episodes []int // empty for a movie
	// Known, for PlanEpisodes, are the episodes of the season on TMDB: a
	// file is imported only for those (all when empty).
	Known []int
	// Pack, for PlanEpisodes: the release is the pack of a season, chosen for one
	// episode: a file is not that one for its size, nor for a number that the
	// others do not have too.
	Pack bool
}

// Path returns the relative path, without extension, of a movie or episode
// file. Every part is cleaned of the characters file systems and Samba do
// not accept, and of trailing dots and spaces.
func (n Naming) Path(m Media) (string, error) {
	format := n.movie
	if len(m.Episodes) > 0 {
		format = n.episode
	}
	parts := strings.Split(format, "/")
	for i, part := range parts {
		out := tokenRE.ReplaceAllStringFunc(part, func(tok string) string {
			sm := tokenRE.FindStringSubmatch(tok)
			return m.value(sm[1], len(sm[2]) > 0)
		})
		out = tidy(out)
		if out == "" {
			return "", fmt.Errorf("name format %q gives an empty name for %q", format, m.Title)
		}
		parts[i] = out
	}
	return strings.Join(parts, "/"), nil
}

func (m Media) value(token string, pad bool) string {
	num := func(n int) string {
		if pad {
			return fmt.Sprintf("%02d", n)
		}
		return strconv.Itoa(n)
	}
	switch token {
	case "title":
		return Clean(m.Title)
	case "year":
		if m.Year <= 0 {
			return ""
		}
		return strconv.Itoa(m.Year)
	case "tmdb":
		return strconv.Itoa(m.TMDBID)
	case "quality":
		return Clean(m.Quality)
	case "season":
		return num(m.Season)
	case "episode":
		if len(m.Episodes) == 0 {
			return ""
		}
		out := num(m.Episodes[0])
		if len(m.Episodes) > 1 {
			out += "-E" + num(m.Episodes[len(m.Episodes)-1])
		}
		return out
	}
	return ""
}

// Clean makes a title safe as part of a file name: ": " becomes " - ",
// other characters not allowed on Windows and Samba shares (: / \ ? * " < >
// |) and control characters are replaced or dropped.
func Clean(s string) string {
	s = strings.ReplaceAll(s, ": ", " - ")
	return strings.Map(func(r rune) rune {
		switch {
		case r == ':' || r == '/' || r == '\\':
			return '-'
		case strings.ContainsRune(`?*"<>|`, r), unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

var emptyBrackets = regexp.MustCompile(`\s*(\(\s*\)|\[\s*\]|\[tmdbid-0?\])`)

// tidy finishes a path part: no empty brackets left by a missing year, no
// doubled spaces, no leading or trailing dots and spaces (a name ending with
// a dot is not allowed on Windows and Samba, one starting with a dot is
// hidden).
func tidy(s string) string {
	s = emptyBrackets.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	return strings.Trim(s, " .")
}
