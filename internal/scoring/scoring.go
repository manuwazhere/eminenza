// Package scoring scores releases with Radarr/Sonarr-style custom formats and
// ranks them against a quality profile.
//
// Custom formats use the Radarr/Sonarr export format, with a "score" added to
// each one. A format applies when, for every specification type it uses, no
// required specification fails and at least one specification matches: so
// specifications of the same type are OR-ed and different types are AND-ed.
// Score is a pure function; MinScore is applied afterwards by Rank.
//
// Release language: the audio language tags in the name (read after the
// title) win. A release without any language tag (audio or subtitles; MULTi
// and DUAL do not count) gets the original language of the movie or show
// from TMDB, as Radarr and Sonarr do.
//
// One rule departs from Radarr, and only when the profile enables it with
// "untaggedOriginalLanguage": a release without any language tag of a title
// whose original language is the configured one (Italian) gets the
// configured format (ITA) as if it had matched, but only when the name is of
// the Italian title (the title read from it is one of the Italian titles,
// compared as the search does) or has MULTi or DUAL, and has no letter of
// another script (Cyrillic, Greek, CJK...). Radarr would score it 0, since
// the title regex cannot match a release with no tag; so does this rule
// otherwise ("The Silence of the Hams ... RALBG" of an Italian film).
//
// ReleaseTitleSpecification regexes also depart from Radarr: they match the
// part of the name after the title (from the year or SxxEyy on), or the whole
// name when the end of the title cannot be found, and a two-letter IT read as
// Italian audio counts there as the tag ITA.
package scoring

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/titles"
)

//go:embed default_profile.json
var defaultProfile []byte

// Profile holds the custom formats, the allowed qualities and the minimum score.
type Profile struct {
	MinScore    int
	MinSeeders  int                     // releases with fewer seeders are rejected; 0 disables the check
	AllowSD     bool                    // accept SD and unknown resolutions, after every profile quality
	AllowRemux  bool                    // accept Remux releases up to MaxRemuxGB, just above Bluray of the same resolution
	MaxRemuxGB  int                     // size limit for Remux releases, in GiB; 0 = no limit
	Sizes       SizeLimits              // size preferences by resolution and codec
	qualities   map[release.Quality]int // allowed quality -> rank, 0 is the best
	resolutions map[int]int             // resolution of an allowed quality -> rank, in order of first appearance
	bands       map[release.Source]int  // source -> band rank, 0 is the best
	bandNames   [][]string              // the bands as written in the profile
	formats     []format
	untagged    *untaggedRule
}

// untaggedRule is the "untaggedOriginalLanguage" rule described in the
// package documentation.
type untaggedRule struct {
	language string // ISO 639-1
	format   int    // index in Profile.formats
}

type format struct {
	name  string
	score int
	specs []spec
}

type spec struct {
	kind     string // the implementation, e.g. LanguageSpecification
	negate   bool
	required bool
	match    func(subject) bool
}

// subject is what specifications are matched against.
type subject struct {
	tags      string   // the release name after the title, or the whole name
	languages []string // audio languages, from the tags or the original language
}

type profileFile struct {
	Qualities        []string        `json:"qualities"`
	SourceBands      [][]string      `json:"sourceBands"`
	CustomFormats    []formatFile    `json:"customFormats"`
	SizeLimits       json.RawMessage `json:"sizeLimits"`
	UntaggedOriginal *struct {
		Language string `json:"language"` // ISO 639-1, e.g. "it"
		Format   string `json:"format"`   // name of the custom format to apply
	} `json:"untaggedOriginalLanguage"`
}

type formatFile struct {
	Name           string     `json:"name"`
	Score          *int       `json:"score"`
	Specifications []specFile `json:"specifications"`
}

type specFile struct {
	Name           string          `json:"name"`
	Implementation string          `json:"implementation"`
	Negate         bool            `json:"negate"`
	Required       bool            `json:"required"`
	Fields         json.RawMessage `json:"fields"`
}

// radarrLanguages maps the Radarr/Sonarr language ids that can be used in a
// LanguageSpecification to ISO 639-1 codes.
var radarrLanguages = map[int]string{
	1: "en", 2: "fr", 3: "es", 4: "de", 5: "it", 8: "ja", 10: "zh", 11: "ru", 21: "ko",
}

// Load reads a profile from path, or the built-in default when path is empty.
func Load(path string, minScore int) (*Profile, error) {
	data := defaultProfile
	if path != "" {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return nil, fmt.Errorf("read scoring profile: %w", err)
		}
	}
	p, err := Parse(data, minScore)
	if err != nil {
		if path == "" {
			path = "built-in default"
		}
		return nil, fmt.Errorf("scoring profile %s: %w", path, err)
	}
	return p, nil
}

// Parse builds a profile from its JSON form.
func Parse(data []byte, minScore int) (*Profile, error) {
	var pf profileFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if len(pf.Qualities) == 0 {
		return nil, errors.New("no qualities allowed")
	}
	sizes, err := buildSizeLimits(pf.SizeLimits)
	if err != nil {
		return nil, err
	}
	p := &Profile{MinScore: minScore, Sizes: sizes, qualities: make(map[release.Quality]int, len(pf.Qualities)), resolutions: map[int]int{}}
	known := knownQualities()
	for i, name := range pf.Qualities {
		q, ok := known[name]
		if !ok {
			return nil, fmt.Errorf("unknown quality %q", name)
		}
		if _, dup := p.qualities[q]; dup {
			return nil, fmt.Errorf("quality %q listed twice", name)
		}
		p.qualities[q] = i
		if _, seen := p.resolutions[q.Resolution]; !seen {
			p.resolutions[q.Resolution] = len(p.resolutions)
		}
	}
	if err := p.setBands(pf.SourceBands); err != nil {
		return nil, err
	}

	names := map[string]bool{}
	for _, ff := range pf.CustomFormats {
		f, err := buildFormat(ff)
		if err != nil {
			return nil, fmt.Errorf("custom format %q: %w", ff.Name, err)
		}
		if names[f.name] {
			return nil, fmt.Errorf("custom format %q defined twice", f.name)
		}
		names[f.name] = true
		p.formats = append(p.formats, f)
	}

	if u := pf.UntaggedOriginal; u != nil {
		if !slices.Contains(slices.Collect(maps.Values(radarrLanguages)), u.Language) {
			return nil, fmt.Errorf("untaggedOriginalLanguage: unsupported language %q", u.Language)
		}
		i := slices.IndexFunc(p.formats, func(f format) bool { return f.name == u.Format })
		if i < 0 {
			return nil, fmt.Errorf("untaggedOriginalLanguage: unknown custom format %q", u.Format)
		}
		p.untagged = &untaggedRule{language: u.Language, format: i}
	}
	return p, nil
}

// knownQualities maps every quality name ("WEBDL-1080p", "DVD"...) to its value.
func knownQualities() map[string]release.Quality {
	known := map[string]release.Quality{}
	for src := release.SourceUnknown; src <= release.SourceRemux; src++ {
		for _, res := range []int{0, 480, 576, 720, 1080, 2160} {
			q := release.Quality{Resolution: res, Source: src}
			known[q.String()] = q
		}
	}
	return known
}

func buildFormat(ff formatFile) (format, error) {
	if ff.Name == "" {
		return format{}, errors.New("missing name")
	}
	if ff.Score == nil {
		return format{}, errors.New("missing score")
	}
	if len(ff.Specifications) == 0 {
		return format{}, errors.New("no specifications")
	}
	f := format{name: ff.Name, score: *ff.Score}
	for _, sf := range ff.Specifications {
		match, err := buildMatcher(sf)
		if err != nil {
			return format{}, fmt.Errorf("specification %q: %w", sf.Name, err)
		}
		f.specs = append(f.specs, spec{kind: sf.Implementation, negate: sf.Negate, required: sf.Required, match: match})
	}
	return f, nil
}

func buildMatcher(sf specFile) (func(subject) bool, error) {
	switch sf.Implementation {
	case "LanguageSpecification":
		var fields struct {
			Value          *int `json:"value"`
			ExceptLanguage bool `json:"exceptLanguage"`
		}
		if err := json.Unmarshal(sf.Fields, &fields); err != nil || fields.Value == nil {
			return nil, errors.New(`fields must be {"value": <language id>, "exceptLanguage": <bool>}`)
		}
		lang, ok := radarrLanguages[*fields.Value]
		if !ok {
			return nil, fmt.Errorf("unsupported language id %d", *fields.Value)
		}
		if fields.ExceptLanguage {
			return func(s subject) bool {
				return slices.ContainsFunc(s.languages, func(l string) bool { return l != lang })
			}, nil
		}
		return func(s subject) bool { return slices.Contains(s.languages, lang) }, nil

	case "ReleaseTitleSpecification":
		var fields struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(sf.Fields, &fields); err != nil || fields.Value == "" {
			return nil, errors.New(`fields must be {"value": "<regex>"}`)
		}
		// Radarr and Sonarr match release titles case-insensitively. Unlike
		// them, the regex only sees the tags after the title (see Score).
		re, err := regexp.Compile("(?i)" + fields.Value)
		if err != nil {
			return nil, fmt.Errorf("invalid regex (Go RE2 syntax, no lookarounds): %w", err)
		}
		return func(s subject) bool { return re.MatchString(s.tags) }, nil
	}
	return nil, fmt.Errorf("unsupported implementation %q", sf.Implementation)
}

// applies reports whether f applies to info, with the Radarr/Sonarr rules:
// within each specification type no required specification may fail and at
// least one must match.
func (f format) applies(s subject) bool {
	type group struct{ matched, requiredFailed bool }
	groups := map[string]*group{}
	for _, sp := range f.specs {
		g := groups[sp.kind]
		if g == nil {
			g = &group{}
			groups[sp.kind] = g
		}
		if sp.match(s) != sp.negate {
			g.matched = true
		} else if sp.required {
			g.requiredFailed = true
		}
	}
	for _, g := range groups {
		if g.requiredFailed || !g.matched {
			return false
		}
	}
	return true
}

// Result is the custom format score of a release.
type Result struct {
	Score        int
	Formats      []string // the custom formats that applied, in profile order
	Languages    []string // the audio languages the release was scored with
	FromOriginal bool     // no language tag: Languages is the original language
	UntaggedRule bool     // the untaggedOriginalLanguage rule applied a format
}

// Score returns the custom format score of a parsed release of a title whose
// original language (ISO 639-1, from TMDB) is original; original may be empty
// when unknown. italian are the Italian titles of the title (TMDB it-IT and
// the original title), which the untaggedOriginalLanguage rule looks for in
// the name; none means the rule needs MULTi or DUAL. It does not apply
// MinScore.
func (p *Profile) Score(info release.Info, original string, italian []string) Result {
	r := Result{Languages: info.Audio}
	untagged := len(info.Audio) == 0 && len(info.Subtitles) == 0
	if untagged && original != "" {
		r.Languages, r.FromOriginal = []string{original}, true
	}
	// The title regex runs on the tags only, so that "The.Italian.Job" is not
	// Italian; the whole name is used when the title end is unknown.
	tags := info.Tags
	if tags == "" {
		tags = info.Name
	}
	// A two-letter IT read as Italian audio ("MULTi.IT.EN") counts as the tag
	// ITA for the title regexes (deviation 14): the regex itself is not
	// widened, since \bIT\b would match titles such as "It". SUB IT is a
	// subtitle and does not count.
	if slices.Contains(info.ShortAudio, "it") {
		tags += " ITA"
	}
	s := subject{tags: tags, languages: r.Languages}
	forced := -1
	if p.untagged != nil && untagged && original == p.untagged.language && untaggedName(info, italian) {
		forced = p.untagged.format
	}
	for i, f := range p.formats {
		if f.applies(s) {
			r.Score += f.score
			r.Formats = append(r.Formats, f.name)
		} else if i == forced {
			r.Score += f.score
			r.Formats = append(r.Formats, f.name)
			r.UntaggedRule = true
		}
	}
	return r
}

// untaggedName reports whether the name of a release with no language tag
// can have the untaggedOriginalLanguage rule: it is of one of the Italian
// titles, or has MULTi or DUAL (it may well have an Italian track), and has no
// letter of another script. A name with a foreign title and no tag is most
// likely a foreign release (deviation 1).
func untaggedName(info release.Info, italian []string) bool {
	for _, r := range info.Name {
		if unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) {
			return false
		}
	}
	return info.Multi || titles.Matches(info, italian, 0)
}

// sourceBandNames maps the names usable in "sourceBands" to sources.
var sourceBandNames = map[string]release.Source{
	"remux":   release.SourceRemux,
	"bluray":  release.SourceBluray,
	"webdl":   release.SourceWEBDL,
	"webrip":  release.SourceWEBRip,
	"hdtv":    release.SourceHDTV,
	"dvd":     release.SourceDVD,
	"unknown": release.SourceUnknown,
}

// defaultSourceBands is used by profiles without "sourceBands"; it is the
// same as in default_profile.json.
var defaultSourceBands = [][]string{{"remux"}, {"bluray"}, {"webdl", "webrip", "unknown"}, {"hdtv"}, {"dvd"}}

// setBands validates the source bands (every name of sourceBandNames exactly
// once) and records the rank of each source. Releases of one resolution rank
// by band: sources in the same band tie, and the codec and seeders decide.
func (p *Profile) setBands(bands [][]string) error {
	if bands == nil {
		bands = defaultSourceBands
	}
	p.bands = map[release.Source]int{}
	for i, group := range bands {
		if len(group) == 0 {
			return fmt.Errorf("sourceBands: empty group %d", i+1)
		}
		for _, name := range group {
			src, ok := sourceBandNames[name]
			if !ok {
				return fmt.Errorf("sourceBands: unknown source %q", name)
			}
			if _, dup := p.bands[src]; dup {
				return fmt.Errorf("sourceBands: source %q listed twice", name)
			}
			p.bands[src] = i
		}
	}
	for _, name := range slices.Sorted(maps.Keys(sourceBandNames)) {
		if _, ok := p.bands[sourceBandNames[name]]; !ok {
			return fmt.Errorf("sourceBands: source %q missing", name)
		}
	}
	p.bandNames = bands
	return nil
}
