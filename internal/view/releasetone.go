package view

import (
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Tone is the colour of a row of «Release trovate» (messages 424 and 426):
// how likely it is that a release found is wanted.
type Tone string

const (
	ToneOK    Tone = "ok"    // green: accepted
	ToneMaybe Tone = "maybe" // yellow: refused, but one may want it by hand
	ToneNo    Tone = "no"    // red: refused for good (not Italian, another title, the wrong episode...)
	ToneOld   Tone = "old"   // grey: refused with no code, saved before schema 26: not known (message 429)
)

// maybeCodes are the codes of the reasons of a release refused that one may
// want by hand: the yellow ones of the division in tones (outcome 425 §1
// and §2, message 426 point 2). Every other code is red; no code (a row
// saved before schema 26) is grey (message 429).
var maybeCodes = map[string]bool{
	// Rejected by the score (scoring.Decision.RejectCode).
	"excluded":          true, // discarded before: one may want it again (S1)
	"score":             true, // under MIN_SCORE but not non-ITA (S2b)
	"resolution":        true, // SD or unknown with ALLOW_SD=false (S6)
	"source":            true, // HDTV, DVD, Remux not allowed, not a theatrical capture (S7a)
	scoring.CodeOverMax: true, // above MAX_RESOLUTION_MOVIES or MAX_RESOLUTION_TV (message 593)
	"remux_size":        true, // a Remux over MAX_REMUX_GB (S8)

	// Left out by the filters (search.Code).
	string(search.CodePackEpisode): true, // a complete series, searched for an episode (T3)
	string(search.CodePackTaken):   true, // a complete series with a season taken or not asked (T5)
	string(search.CodePartialPack): true, // some episodes of the season (T10)
	string(search.CodeNamesake):    true, // no year, possible for a namesake (T14)
	string(search.CodeNoYearSmall): true, // no year, an exact title and under 600 MiB (M6)
	string(search.CodeNoYearOff):   true, // no year, with ALLOW_NO_YEAR=false (M7)
}

// ReleaseTone is the tone of a release of a saved search from its status and
// the code of its reason (found_releases.reason_code).
func ReleaseTone(status, code string) Tone {
	switch {
	case status == store.FoundAccepted:
		return ToneOK
	case maybeCodes[code]:
		return ToneMaybe
	case code == "":
		return ToneOld
	}
	return ToneNo
}

// RowBadge is the one badge of a row of «Release trovate» (message 424): its
// word, always shown, and its tone; Discard is the line under it about a
// discard of the release for the request ("" when it was not discarded),
// and Reason tells whether the reason of the search is shown too (not when
// it only says the release was discarded: once is enough).
type RowBadge struct {
	Word    string
	Tone    Tone
	Discard string
	Reason  bool
}

// ReleaseBadge is the badge of a release of a saved search from its status,
// the code of its reason and, when it was discarded for the request before
// (discarded_releases), why. A release the search accepted, or refused only
// because it was discarded, is «scartata prima», yellow, with why under it:
// the automatic choice skips it, but one may want it again. final tells a
// discard for a torrent no one can use (requests.FinalDiscard): red. A
// release left out only for a namesake is «omonima?».
func ReleaseBadge(status, code string, discarded bool, why string, final bool) RowBadge {
	b := RowBadge{Word: "esclusa", Reason: true}
	before := discarded && (status == store.FoundAccepted || code == "excluded")
	switch {
	case before:
		b.Word, b.Reason = "scartata prima", false
	case status == store.FoundAccepted:
		return RowBadge{Word: "accettata", Tone: ToneOK, Reason: true}
	case code == string(search.CodeNamesake):
		b.Word = "omonima?"
	case status == store.FoundRejected:
		b.Word = "scartata"
	}
	b.Tone = ReleaseTone(status, code)
	if before {
		b.Tone = ToneMaybe
	}
	if !discarded {
		return b
	}
	if final {
		b.Tone = ToneNo
	}
	switch {
	case before && why != "":
		b.Discard = why
	case why != "":
		b.Discard = "scartata in precedenza: " + why
	default:
		b.Discard = "scartata in precedenza"
	}
	return b
}

// NamesakeOnly reports whether a release of a saved search was left out
// only because its name, with no year, may be a namesake of the show
// (message 420, K3): «Release trovate» puts it right after the accepted
// ones (message 422).
func NamesakeOnly(status, code string) bool {
	return status == store.FoundFiltered && code == string(search.CodeNamesake)
}

// TakesSeries reports whether code is the reason of a pack of several
// seasons left out of a search that «Prendi la serie completa» takes whole
// (deviation 13): for an episode, without the season searched, with a
// season not free.
func TakesSeries(code string) bool {
	switch search.Code(code) {
	case search.CodePackEpisode, search.CodePackOtherSeason, search.CodePackTaken:
		return true
	}
	return false
}
