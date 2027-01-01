package scoring

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/manuwazhere/eminenza/internal/release"
)

// Candidate is a release found by an indexer.
type Candidate struct {
	ID      string // stable identity (info hash or GUID), used for exclusions
	Name    string
	Seeders int
	Size    int64 // bytes; 0 when unknown
}

// Rejection tells why a candidate was rejected.
type Rejection int

const (
	NotRejected        Rejection = iota
	RejectedExcluded             // discarded before, e.g. after stalling
	RejectedScore                // custom format score below MinScore
	RejectedQuality              // resolution and source both allowed, but not together
	RejectedDubbing              // MD or LD audio
	RejectedSeeders              // fewer seeders than MinSeeders
	RejectedResolution           // SD or unknown resolution, and AllowSD is off
	RejectedSource               // a source the profile never allows (Remux, HDTV, DVD, CAM...)
	RejectedRemuxSize            // a Remux over MaxRemuxGB, or of unknown size
	RejectedOverMax              // accepted, but above the most taken by itself (HoldToMax)
)

// Decision is the verdict on a candidate.
type Decision struct {
	Candidate
	Info    release.Info
	Quality string
	Result
	Reject        Rejection
	MinScore      int  // the minimum score the decision was taken with
	MinSeeders    int  // the minimum seeders the decision was taken with
	MaxResolution int  // the most resolution the decision was taken with (HoldToMax)
	Show          bool // HoldToMax: of a show, not of a movie
	OfTitle       bool // HoldToMax: the most is the quality chosen for the title
	MaxRemuxGB    int  // the Remux size limit the decision was taken with

	// OverLimit is set when the release is bigger than the size limit of its
	// resolution and codec (see SizeLimits). It stays accepted, but ranks
	// after the releases within the limit of the same Tier. Limit and PerUnitGiB are in GiB
	// for one movie or episode; Limit is 0 when the release has no limit.
	OverLimit  bool
	Limit      float64
	PerUnitGiB float64
	// AnimationLimit is set when Limit was reduced because the title is of
	// animation (SizeLimits.AnimationFactor): the notes say so.
	AnimationLimit bool

	// Prefer is the resolution the title is marked for (Target.Prefer).
	Prefer int

	// AfterWhole: a whole release within the limit is among those ranked with it.
	AfterWhole bool

	// UnknownSource is set when the name gives no source: the release ranks
	// as the least preferred allowed source of its resolution.
	UnknownSource bool
	// SD is set for an SD or unknown resolution (below 720p): accepted only
	// with AllowSD, as a last resort after every profile quality.
	SD bool

	// resRank orders resolutions (lower is better) and bandRank the source
	// bands within a resolution; see classify.
	resRank, bandRank int
}

// MinResolution is the resolution a release is never left below because of its
// weight (message 652).
const MinResolution = 1080

// Tier is the first step of the order, lower is better: 1080p or more within
// the size limit, 1080p or more over it, below 1080p within it, below 1080p
// over it (message 652). A resolution the name does not say is below, and so is
// a part of a season that does not say its episodes when a whole release within
// the limit is there (AfterWhole): it comes after it whatever its resolution is.
// For a title marked for a resolution (Prefer, message 654) two tiers come
// before the four: that resolution or more, within the limit and over it.
func (d Decision) Tier() int { return Tier(d.Info, d.OverLimit, d.AfterWhole, d.Prefer) }

// Low reports whether the release is not of the best class (Class).
func (d Decision) Low() bool { return Class(d.Tier()) > 0 }

// Class is a tier without the weight: the resolutions it is of, lower is better.
func Class(tier int) int { return tier / 2 }

// Tier is Decision.Tier of a release over or within its size limit; whole tells
// whether a whole one within it is among those it is ranked with, prefer the
// resolution the title is marked for, 0 for none.
func Tier(info release.Info, over, whole bool, prefer int) int {
	if whole && info.Part != "" {
		return weightTier(0, over, prefer)
	}
	return weightTier(info.Quality.Resolution, over, prefer)
}

// weightTier is the tier of a resolution alone.
func weightTier(res int, over bool, prefer int) int {
	t := 0
	if res < MinResolution {
		t = 2
	}
	if prefer > 0 && res < prefer {
		t += 2
	}
	if over {
		t++
	}
	return t
}

// Accepted reports whether the candidate can be downloaded.
func (d Decision) Accepted() bool { return d.Reject == NotRejected }

// RejectReason describes the rejection in English, for logs; it is empty
// when the candidate was accepted.
func (d Decision) RejectReason() string {
	switch d.Reject {
	case RejectedExcluded:
		return "previously discarded"
	case RejectedScore:
		return fmt.Sprintf("score %d below minimum %d", d.Score, d.MinScore)
	case RejectedQuality:
		return fmt.Sprintf("quality %s not allowed", d.Quality)
	case RejectedDubbing:
		return fmt.Sprintf("dubbed audio (%s)", d.Info.Dubbing)
	case RejectedSeeders:
		return fmt.Sprintf("%d seeders below minimum %d", d.Seeders, d.MinSeeders)
	case RejectedOverMax:
		return fmt.Sprintf("%dp above the most taken by itself, %dp", d.Info.Quality.Resolution, d.MaxResolution)
	case RejectedResolution:
		return "resolution SD/unknown not allowed"
	case RejectedSource:
		return fmt.Sprintf("source %s not allowed", d.Info.Quality.Source)
	case RejectedRemuxSize:
		if d.Size <= 0 {
			return "remux of unknown size"
		}
		return fmt.Sprintf("remux of %.1f GiB over the %d GiB limit", float64(d.Size)/(1<<30), d.MaxRemuxGB)
	}
	return ""
}

// RejectNote describes the rejection in Italian, for people: what the
// interface shows and what is saved with a search. It is empty when the
// candidate was accepted. RejectReason is the same in English, for logs.
func (d Decision) RejectNote() string {
	switch d.Reject {
	case RejectedExcluded:
		return "già scartata in precedenza"
	case RejectedScore:
		return fmt.Sprintf("punteggio %d sotto il minimo %d", d.Score, d.MinScore)
	case RejectedQuality:
		return fmt.Sprintf("qualità %s non ammessa", d.Quality)
	case RejectedDubbing:
		return fmt.Sprintf("audio %s (doppiaggio in sala)", d.Info.Dubbing)
	case RejectedSeeders:
		return fmt.Sprintf("%d seeder, minimo %d", d.Seeders, d.MinSeeders)
	case RejectedOverMax:
		return OverMaxNote(d.Info.Quality.Resolution, d.MaxResolution, d.Show, d.OfTitle)
	case RejectedResolution:
		return "risoluzione non ammessa (SD/sconosciuta)"
	case RejectedSource:
		return fmt.Sprintf("sorgente %s non ammessa", d.Info.Quality.Source)
	case RejectedRemuxSize:
		if d.Size <= 0 {
			return "Remux di dimensione sconosciuta: impossibile verificare il tetto"
		}
		return fmt.Sprintf("Remux di %.1f GiB oltre il tetto di %d GiB", float64(d.Size)/(1<<30), d.MaxRemuxGB)
	}
	return ""
}

// RejectCode tells the rejection in a stable English word, saved with a
// search next to RejectNote (found_releases.reason_code) so that a page can
// tell the cases apart without reading the sentence. It is empty when the
// candidate was accepted. Two rejections are split in two: a score below
// the minimum with the custom format non-ITA ("score_non_ita") or without
// it ("score"), and a source that is a theatrical capture or a screener
// ("source_pirated") or another one ("source": HDTV, DVD, Remux...).
func (d Decision) RejectCode() string {
	switch d.Reject {
	case RejectedExcluded:
		return "excluded"
	case RejectedScore:
		if slices.Contains(d.Formats, "non-ITA") {
			return "score_non_ita"
		}
		return "score"
	case RejectedQuality:
		return "quality"
	case RejectedDubbing:
		return "dubbing"
	case RejectedSeeders:
		return "seeders"
	case RejectedOverMax:
		return CodeOverMax
	case RejectedResolution:
		return "resolution"
	case RejectedSource:
		if s := d.Info.Quality.Source; s >= release.SourceCAM && s <= release.SourceScreener {
			return "source_pirated"
		}
		return "source"
	case RejectedRemuxSize:
		return "remux_size"
	}
	return ""
}

// LimitWhy is what the Italian note of a limit adds after it: " (animazione)"
// when the limit was reduced for a title of animation, else "".
func (d Decision) LimitWhy() string {
	if d.AnimationLimit {
		return " (animazione)"
	}
	return ""
}

// Ambiguous reports whether the release has a MULTi or DUAL tag without
// naming Italian audio: it may have an Italian track the name does not tell.
func (d Decision) Ambiguous() bool { return d.Info.Multi && !d.Info.HasAudio("it") }

// Target is what the candidates are ranked for.
type Target struct {
	Original string // original language (ISO 639-1) from TMDB; empty when unknown
	// Italian are the Italian titles (TMDB it-IT and original title), for
	// the untaggedOriginalLanguage rule; see Profile.Score.
	Italian  []string
	Excluded map[string]bool // IDs discarded before
	// Minutes is the length of the movie or of an episode, already resolved
	// with Profile.Runtime; 0 turns the size limits off.
	Minutes int
	// Episodes is the number of episodes of the season, to size season packs.
	Episodes int
	// SeasonEpisodes are the episodes of every season of the show (TMDB), to
	// size a pack of several seasons on their sum; nil: such a pack has no
	// size limit.
	SeasonEpisodes map[int]int
	// Animation tells a title of animation (TMDB genre 16): its size limit is
	// multiplied by SizeLimits.AnimationFactor. False when no genre was read.
	Animation bool
	// Prefer is the resolution the title is marked for (message 654): a release
	// of it comes first also over the size limit, the lightest first. 0: none.
	Prefer int
}

// Rank ranks the candidates for a title whose original language (from TMDB)
// is original, without size limits. See RankTarget.
func (p *Profile) Rank(cands []Candidate, original string, excluded map[string]bool) []Decision {
	return p.RankTarget(cands, Target{Original: original, Excluded: excluded})
}

// RankTarget evaluates the candidates and returns them best first. Accepted
// releases come first, in this order: the tier (1080p or more within the size
// limit, 1080p or more over it, below 1080p within it, below it over), a
// part of a season that does not say its episodes (release.Info.Part) after
// the others, then custom format score, resolution (in profile order), ITA from the tag
// in the name before ITA from the original language only (UntaggedRule),
// codec (HEVC and AV1, H.264, old or unknown; a Remux keeps its band before
// it), source band (the "sourceBands" profile key, see setBands) and seeders;
// rejected ones follow in input order. Candidates whose ID is in Excluded, or with
// fewer seeders than MinSeeders, are rejected.
func (p *Profile) RankTarget(cands []Candidate, t Target) []Decision {
	decisions := make([]Decision, 0, len(cands))
	for _, c := range cands {
		info := release.Parse(c.Name)
		d := Decision{Candidate: c, Info: info, Quality: info.Quality.String(), Result: p.Score(info, t.Original, t.Italian), MinScore: p.MinScore, MinSeeders: p.MinSeeders, MaxRemuxGB: p.MaxRemuxGB, Prefer: t.Prefer}
		resRank, bandRank, qualityReject, sd := p.classify(info.Quality, c.Size)
		d.resRank, d.bandRank, d.SD = resRank, bandRank, sd
		d.UnknownSource = qualityReject == NotRejected && info.Quality.Source == release.SourceUnknown
		if n := t.units(info); n > 0 && c.Size > 0 {
			d.Limit, d.AnimationLimit = p.limitOf(info.Quality.Resolution, info.Codec, t.Minutes, t.Animation)
			d.PerUnitGiB = float64(c.Size) / (1 << 30) / float64(n)
			d.OverLimit = d.Limit > 0 && d.PerUnitGiB > d.Limit
		}
		switch {
		case c.ID != "" && t.Excluded[c.ID]:
			d.Reject = RejectedExcluded
		case d.Score < p.MinScore:
			d.Reject = RejectedScore
		case qualityReject != NotRejected:
			d.Reject = qualityReject
		case info.Dubbing != "":
			d.Reject = RejectedDubbing
		case c.Seeders < p.MinSeeders:
			d.Reject = RejectedSeeders
		}
		decisions = append(decisions, d)
	}

	whole := slices.ContainsFunc(decisions, func(d Decision) bool { return d.Accepted() && !d.OverLimit && d.Info.Part == "" })
	for i := range decisions {
		decisions[i].AfterWhole = whole
	}
	slices.SortStableFunc(decisions, func(a, b Decision) int {
		if a.Accepted() != b.Accepted() {
			if a.Accepted() {
				return -1
			}
			return 1
		}
		if !a.Accepted() {
			return 0
		}
		return cmp.Or(cmp.Compare(a.Tier(), b.Tier()), compareBool(a.Info.Part != "", b.Info.Part != ""), lighter(a, b), Compare(a, b))
	})
	return decisions
}

// lighter puts first the lighter of two releases of the resolution the title is
// marked for that are over the size limit, zero for any other two: what the
// limit no longer says of them is not left to the source (message 654).
func lighter(a, b Decision) int {
	if a.Prefer == 0 || a.Tier() != 1 || b.Tier() != 1 {
		return 0
	}
	return cmp.Compare(a.PerUnitGiB, b.PerUnitGiB)
}

// Compare orders two accepted decisions the way RankTarget does: negative
// when a ranks before b (better), zero on a tie, positive when a ranks after
// b. The steps, in order: the tier of its resolution (weightTier), higher custom
// format score, better resolution (profile order), ITA from the tag in the
// name before ITA only through the untaggedOriginalLanguage rule (D52),
// better codec (HEVC and AV1, H.264, old or unknown), better source band and,
// last, more seeders. The codec comes before the source (message 466), but a
// Remux against a release that is not one keeps the order of their bands
// before the codec: with the default bands a Remux stays above the Bluray of
// its resolution whatever its codec. It does not look at Reject: callers compare accepted
// decisions only (RankTarget puts the rejected ones after them). A caller
// that cannot know the seeders of one side passes equal values for both, so a
// tie means "not worse".
func Compare(a, b Decision) int {
	return cmp.Or(
		cmp.Compare(weightTier(a.Info.Quality.Resolution, a.OverLimit, a.Prefer), weightTier(b.Info.Quality.Resolution, b.OverLimit, b.Prefer)),
		cmp.Compare(b.Score, a.Score),
		cmp.Compare(a.resRank, b.resRank),
		compareBool(a.UntaggedRule, b.UntaggedRule),
		remuxStep(a, b),
		cmp.Compare(codecRank(a.Info.Codec), codecRank(b.Info.Codec)),
		cmp.Compare(a.bandRank, b.bandRank),
		cmp.Compare(b.Seeders, a.Seeders),
	)
}

// remuxStep compares the bands of a Remux and of a release that is not one,
// before the codec; zero when both or neither are a Remux.
func remuxStep(a, b Decision) int {
	if (a.Info.Quality.Source == release.SourceRemux) == (b.Info.Quality.Source == release.SourceRemux) {
		return 0
	}
	return cmp.Compare(a.bandRank, b.bandRank)
}

// compareBool orders false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

// classify returns the rank of the resolution of quality q and the rank of
// its source band (both lower is better), or why it is rejected, and whether
// it is SD; size is the release size in bytes.
// Profile resolutions rank in the order they first appear in the profile;
// sources rank by band (the "sourceBands" profile key, stored in bands; see setBands): a Remux allowed by
// AllowRemux and MaxRemuxGB is in its own band, a release without a source in
// the band of "unknown". Sources the profile never lists are rejected, and a
// Remux needs the Bluray of its resolution to be allowed. SD and unknown
// resolutions (below 720p) rank after every profile resolution when AllowSD
// is set: by resolution, then Bluray, WEB-DL, WEBRip, unknown source.
func (p *Profile) classify(q release.Quality, size int64) (resRank, bandRank int, reject Rejection, sd bool) {
	if _, ok := p.qualities[q]; ok {
		return p.resolutionRank(q.Resolution), p.bandOf(q.Source), NotRejected, false
	}
	if q.Source == release.SourceRemux {
		if !p.AllowRemux {
			return 0, 0, RejectedSource, false
		}
		if p.MaxRemuxGB > 0 && (size <= 0 || size > int64(p.MaxRemuxGB)<<30) {
			return 0, 0, RejectedRemuxSize, q.Resolution < 720
		}
		if q.Resolution >= 720 {
			if _, ok := p.qualities[release.Quality{Resolution: q.Resolution, Source: release.SourceBluray}]; !ok {
				return 0, 0, RejectedQuality, false
			}
			return p.resolutionRank(q.Resolution), p.bandOf(q.Source), NotRejected, false
		}
	} else if q.Source != release.SourceUnknown && !p.sourceAllowed(q.Source) {
		return 0, 0, RejectedSource, false
	}
	if q.Resolution < 720 {
		if !p.AllowSD {
			return 0, 0, RejectedResolution, true
		}
		res, src := sdRank(q)
		return p.resolutionCount() + res, src, NotRejected, true
	}
	if q.Source == release.SourceUnknown {
		for allowed := range p.qualities {
			if allowed.Resolution == q.Resolution {
				return p.resolutionRank(q.Resolution), p.bandOf(q.Source), NotRejected, false
			}
		}
	}
	return 0, 0, RejectedQuality, false
}

// resolutionRank is the position of resolution res among the resolutions of
// the profile qualities, in order of first appearance.
func (p *Profile) resolutionRank(res int) int { return p.resolutions[res] }

func (p *Profile) resolutionCount() int { return len(p.resolutions) }

// bandOf is the rank of the band of src; sources in no band (CAM, telesync,
// telecine, screener) rank after every band.
func (p *Profile) bandOf(src release.Source) int {
	if b, ok := p.bands[src]; ok {
		return b
	}
	return len(p.bandNames)
}

func (p *Profile) sourceAllowed(src release.Source) bool {
	for q := range p.qualities {
		if q.Source == src {
			return true
		}
	}
	return false
}

// sdRank orders SD qualities: the resolution rank (576p, 480p, unknown
// resolution) and the source rank (Bluray, WEB-DL, WEBRip, unknown source).
func sdRank(q release.Quality) (res, src int) {
	res = 2
	switch q.Resolution {
	case 576:
		res = 0
	case 480:
		res = 1
	}
	src = 3
	switch q.Source {
	case release.SourceBluray:
		src = 0
	case release.SourceWEBDL:
		src = 1
	case release.SourceWEBRip:
		src = 2
	}
	return res, src
}

// CodeOverMax is the RejectCode of a release above the most taken by itself.
const CodeOverMax = "over_max"

// OverMaxNote says it, in Italian; ofTitle: the most is the quality chosen for
// that title, not the one of the settings.
func OverMaxNote(resolution, most int, show, ofTitle bool) string {
	of := "i film"
	switch {
	case show && ofTitle:
		of = "questa serie"
	case ofTitle:
		of = "questo film"
	case show:
		of = "le serie"
	}
	return fmt.Sprintf("%dp: per %s il massimo è %dp", resolution, of, most)
}

// HoldToMax rejects, among ranked decisions, the accepted ones above most, the
// largest resolution a release is taken by itself with (MAX_RESOLUTION_MOVIES
// and MAX_RESOLUTION_TV, message 593), and puts them after those accepted. It
// is for choosing what to take and never for comparing what there is, which
// keeps its value whatever the maximum is: RankTarget does not know it. A name
// that gives no resolution is not above. most 0: no maximum. ofTitle: see
// OverMaxNote.
func HoldToMax(ds []Decision, most int, show, ofTitle bool) []Decision {
	if most <= 0 {
		return ds
	}
	for i := range ds {
		if ds[i].Accepted() && int(ds[i].Info.Quality.Resolution) > most {
			ds[i].Reject, ds[i].MaxResolution, ds[i].Show, ds[i].OfTitle = RejectedOverMax, most, show, ofTitle
		}
	}
	slices.SortStableFunc(ds, func(a, b Decision) int {
		switch {
		case a.Accepted() == b.Accepted():
			return 0
		case a.Accepted():
			return -1
		}
		return 1
	})
	return ds
}
