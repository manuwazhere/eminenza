package scoring

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/release"
)

// SizeLimits are the size limits of the profile. A limit is a preference,
// not a rejection: releases within it rank before the ones over it.
//
// The limit of a release is GBPerHour of its resolution, times the length of
// the movie or episode, times CodecFactor of its codec (1 when not listed; a
// codec the parser does not recognise counts as H.264, as HEVC for a 2160p,
// which is never anything else: message 652), times
// AnimationFactor for a title of animation (TMDB genre 16; message 466). A
// resolution without a GBPerHour entry has no limit. Sizes are in GiB, like
// MAX_REMUX_GB.
type SizeLimits struct {
	GBPerHour   map[int]float64
	CodecFactor map[release.Codec]float64
	// AnimationFactor multiplies the limit of a title of animation, after the
	// codec factor; 1 (the value without the key) changes nothing.
	AnimationFactor float64

	// Lengths used when TMDB does not know the runtime.
	FallbackMovieMinutes   int
	FallbackEpisodeMinutes int
}

func defaultSizeLimits() SizeLimits {
	return SizeLimits{
		GBPerHour:              map[int]float64{720: 4, 1080: 8, 2160: 25},
		CodecFactor:            map[release.Codec]float64{release.CodecH264: 1, release.CodecHEVC: 0.65, release.CodecAV1: 0.65, release.CodecLegacy: 1},
		AnimationFactor:        1,
		FallbackMovieMinutes:   120,
		FallbackEpisodeMinutes: 50,
	}
}

// sizeLimitsFile is the "sizeLimits" key of the profile. Keys that are
// present replace or add to the defaults; a 0 GB per hour removes the limit
// of a resolution.
type sizeLimitsFile struct {
	GBPerHour       map[string]float64 `json:"gbPerHour"`   // "720", "1080", "2160"
	CodecFactor     map[string]float64 `json:"codecFactor"` // "h264", "hevc", "av1", "legacy"
	AnimationFactor *float64           `json:"animationFactor"`
	FallbackMinutes struct {
		Movie   int `json:"movie"`
		Episode int `json:"episode"`
	} `json:"fallbackMinutes"`
}

var codecKeys = map[string]release.Codec{
	"h264": release.CodecH264, "hevc": release.CodecHEVC, "av1": release.CodecAV1, "legacy": release.CodecLegacy,
}

func buildSizeLimits(raw json.RawMessage) (SizeLimits, error) {
	sl := defaultSizeLimits()
	if len(raw) == 0 {
		return sl, nil
	}
	var f sizeLimitsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return SizeLimits{}, fmt.Errorf("decode sizeLimits: %w", err)
	}
	for k, v := range f.GBPerHour {
		res, err := strconv.Atoi(k)
		if err != nil || (res != 480 && res != 576 && res != 720 && res != 1080 && res != 2160) {
			return SizeLimits{}, fmt.Errorf("sizeLimits.gbPerHour: unknown resolution %q", k)
		}
		if v < 0 {
			return SizeLimits{}, fmt.Errorf("sizeLimits.gbPerHour[%s]: negative", k)
		}
		sl.GBPerHour[res] = v
	}
	for k, v := range f.CodecFactor {
		codec, ok := codecKeys[strings.ToLower(k)]
		if !ok {
			return SizeLimits{}, fmt.Errorf("sizeLimits.codecFactor: unknown codec %q (use h264, hevc, av1 or legacy)", k)
		}
		if v <= 0 {
			return SizeLimits{}, fmt.Errorf("sizeLimits.codecFactor[%s]: must be positive", k)
		}
		sl.CodecFactor[codec] = v
	}
	if a := f.AnimationFactor; a != nil {
		if *a <= 0 {
			return SizeLimits{}, fmt.Errorf("sizeLimits.animationFactor: must be positive")
		}
		sl.AnimationFactor = *a
	}
	if m := f.FallbackMinutes.Movie; m < 0 {
		return SizeLimits{}, fmt.Errorf("sizeLimits.fallbackMinutes.movie: negative")
	} else if m > 0 {
		sl.FallbackMovieMinutes = m
	}
	if m := f.FallbackMinutes.Episode; m < 0 {
		return SizeLimits{}, fmt.Errorf("sizeLimits.fallbackMinutes.episode: negative")
	} else if m > 0 {
		sl.FallbackEpisodeMinutes = m
	}
	return sl, nil
}

// Runtime returns the length to use for the size limits: minutes, or the
// profile fallback when TMDB gave none (minutes <= 0); fallback tells which.
func (p *Profile) Runtime(minutes int, episode bool) (used int, fallback bool) {
	if minutes > 0 {
		return minutes, false
	}
	if episode {
		return p.Sizes.FallbackEpisodeMinutes, true
	}
	return p.Sizes.FallbackMovieMinutes, true
}

// LimitGiB returns the size limit in GiB of one movie or episode of
// resolution res and the given codec, or 0 when there is no limit (unknown
// length, or a resolution without a limit).
func (p *Profile) LimitGiB(res int, codec release.Codec, minutes int) float64 {
	perHour := p.Sizes.GBPerHour[res]
	if res == 2160 && codec == release.CodecUnknown {
		codec = release.CodecHEVC // a 4K that does not say its codec (message 652)
	}
	if perHour <= 0 || minutes <= 0 {
		return 0
	}
	return perHour * float64(minutes) / 60 * p.Sizes.codecFactor(codec)
}

// limitOf is LimitGiB for a target: for a title of animation the limit is
// also multiplied by AnimationFactor; reduced tells whether that changed it.
func (p *Profile) limitOf(res int, codec release.Codec, minutes int, animation bool) (limit float64, reduced bool) {
	limit = p.LimitGiB(res, codec, minutes)
	if animation && limit > 0 && p.Sizes.AnimationFactor > 0 && p.Sizes.AnimationFactor != 1 {
		return limit * p.Sizes.AnimationFactor, true
	}
	return limit, false
}

// codecRank orders codecs for ranking: HEVC and AV1, then H.264, then old
// or unknown ones.
func codecRank(c release.Codec) int {
	switch c {
	case release.CodecHEVC, release.CodecAV1:
		return 0
	case release.CodecH264:
		return 1
	}
	return 2
}

// PackEpisodes is how many episodes a pack of several seasons holds: the sum
// of the episodes of its seasons, every season of the show for a "COMPLETE
// SERIES"; 0 when a season of it is not in episodes.
func PackEpisodes(info release.Info, episodes map[int]int) int {
	seasons := info.Seasons
	if len(seasons) == 0 {
		for n := range episodes {
			seasons = append(seasons, n)
		}
	}
	total := 0
	for _, n := range seasons {
		e, ok := episodes[n]
		if !ok || e <= 0 {
			return 0
		}
		total += e
	}
	return total
}

// units returns how many movies or episodes the release holds, or 0 when
// that is unknown (a season pack of a season with no known episode count).
func (t Target) units(info release.Info) int {
	switch {
	case !info.TV:
		return 1
	case info.MultiSeason():
		return PackEpisodes(info, t.SeasonEpisodes)
	case info.SeasonPack():
		return t.Episodes
	}
	return len(info.Episodes)
}
