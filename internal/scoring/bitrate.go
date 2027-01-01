package scoring

import (
	"maps"

	"github.com/manuwazhere/eminenza/internal/release"
)

// The size limits as a bitrate (MAX_BITRATE, message 644): the same limits,
// said as the Mbit/s of a 1080p in H.264. It is not a second limit.

// MbitPerGiBHour is the bitrate, in Mbit/s, of one GiB per hour.
const MbitPerGiBHour = 8 * float64(1<<30) / 3600 / 1e6

// codecFactor is the factor of a codec: 1 when the profile does not list it.
func (s SizeLimits) codecFactor(c release.Codec) float64 {
	if f, ok := s.CodecFactor[c]; ok {
		return f
	}
	return 1
}

// MaxBitrate is the limit of a 1080p in H.264 in Mbit/s; 0 when the profile has
// none.
func (p *Profile) MaxBitrate() float64 {
	return p.Sizes.GBPerHour[1080] * p.Sizes.codecFactor(release.CodecH264) * MbitPerGiBHour
}

// WithMaxBitrate is the profile with the limit of a 1080p in H.264 at mbit
// Mbit/s and the other resolutions scaled as much; the factors of the codecs
// and of the animation stay. 0 takes every limit away. A profile with no limit
// for 1080p has nothing to scale from: only 1080p gets the value (message 646).
// The profile itself does not change.
func (p *Profile) WithMaxBitrate(mbit float64) *Profile {
	out := *p
	if mbit <= 0 {
		out.Sizes.GBPerHour = map[int]float64{}
		return &out
	}
	out.Sizes.GBPerHour = maps.Clone(p.Sizes.GBPerHour)
	if out.Sizes.GBPerHour == nil {
		out.Sizes.GBPerHour = map[int]float64{}
	}
	if base := p.MaxBitrate(); base > 0 {
		for res, v := range p.Sizes.GBPerHour {
			out.Sizes.GBPerHour[res] = v * mbit / base
		}
	}
	out.Sizes.GBPerHour[1080] = mbit / MbitPerGiBHour / p.Sizes.codecFactor(release.CodecH264)
	return &out
}
