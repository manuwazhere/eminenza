package view

import (
	"math"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
)

// BitrateTable is what MAX_BITRATE means for each resolution and codec, next to
// its field: written here with the value in the field, and again by settings.js
// while the person types, from the numbers of the markup (never its own).
type BitrateTable struct {
	Codecs    []string // the headings: "H.264", "H.265 e AV1"
	Rows      []BitrateRow
	GiB       string // the GiB of a movie of two hours for one Mbit/s
	Default   string // the value the field shows for the limits of the profile
	Exact     string // the same, not rounded; "" when the profile has none
	Animation string // "Per l'animazione, la metà." or ""
	NoLimit   bool   // a cell has no limit: the sign is explained
}

// BitrateRow is a resolution.
type BitrateRow struct {
	Resolution string
	Cells      []BitrateCell
}

// BitrateCell is the limit of a resolution and a codec. Factor times the value
// of the field is its Mbit/s; Fixed is its Mbit/s when it does not follow the
// field (a profile with no limit for 1080p).
type BitrateCell struct {
	Mbit, GiB     string
	Factor, Fixed string
}

// noBitrate is a cell with no limit.
const noBitrate = "—"

// oneDecimal writes a number with one decimal and the comma, a half always up:
// as settings.js does, whatever the last bit of the multiplication is.
func oneDecimal(n float64) string {
	return strings.Replace(strconv.FormatFloat(math.Floor(n*10+0.5+1e-6)/10, 'f', 1, 64), ".", ",", 1)
}

func plainNumber(n float64) string { return strconv.FormatFloat(n, 'g', -1, 64) }

// bitrateDefault is the value of the field for the limits of the profile: "12" for
// the built-in one, with no decimal when it is zero, or "" when it has none for 1080p.
func bitrateDefault(p *scoring.Profile) string {
	if p == nil || p.MaxBitrate() <= 0 {
		return ""
	}
	return strings.TrimSuffix(oneDecimal(p.MaxBitrate()), ",0")
}

// bitrateTable is the table of the profile p with the value b.
func bitrateTable(p *scoring.Profile, b config.Bitrate) *BitrateTable {
	if p == nil {
		return nil
	}
	now, base := p, p.MaxBitrate()
	if b.Set {
		now = p.WithMaxBitrate(b.Mbit)
	}
	const twoHours = 120
	t := &BitrateTable{GiB: plainNumber(2 / scoring.MbitPerGiBHour), Default: bitrateDefault(p)}
	if base > 0 {
		t.Exact = plainNumber(base)
	}
	codecs := []release.Codec{release.CodecH264, release.CodecHEVC}
	t.Codecs = []string{"H.264", "H.265 e AV1"}
	if !sameFactor(p) {
		codecs, t.Codecs = append(codecs, release.CodecAV1), []string{"H.264", "H.265", "AV1"}
	}
	// One Mbit/s in the field, for the factors; where there is no base only
	// 1080p follows it.
	one := p.WithMaxBitrate(1)
	for _, res := range []int{720, 1080, 2160} {
		row := BitrateRow{Resolution: strconv.Itoa(res) + "p"}
		for _, c := range codecs {
			cell := BitrateCell{Mbit: noBitrate, GiB: noBitrate}
			if gib := now.LimitGiB(res, c, twoHours); gib > 0 {
				cell.Mbit, cell.GiB = oneDecimal(gib/2*scoring.MbitPerGiBHour), oneDecimal(gib)+" GiB"
			} else {
				t.NoLimit = true
			}
			follows := one.LimitGiB(res, c, twoHours) / 2 * scoring.MbitPerGiBHour
			if follows > 0 && base <= 0 && res != 1080 {
				cell.Fixed = plainNumber(follows)
			} else if follows > 0 {
				cell.Factor = plainNumber(follows)
			}
			row.Cells = append(row.Cells, cell)
		}
		t.Rows = append(t.Rows, row)
	}
	switch f := p.Sizes.AnimationFactor; {
	case f <= 0 || f == 1:
	case f == 0.5:
		t.Animation = "Per l'animazione, la metà."
	default:
		t.Animation = "Per l'animazione, il limite × " + strings.Replace(plainNumber(f), ".", ",", 1) + "."
	}
	return t
}

// sameFactor reports whether H.265 and AV1 have the same factor.
func sameFactor(p *scoring.Profile) bool {
	q := p.WithMaxBitrate(1)
	return q.LimitGiB(1080, release.CodecHEVC, 60) == q.LimitGiB(1080, release.CodecAV1, 60)
}
