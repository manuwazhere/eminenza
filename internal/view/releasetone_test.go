package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The division in tones (outcome 425 §1-§2 with message 426 point 2): one
// row per code of a refused release, its tone written out, so that a code
// added to search or scoring without a decision fails here.
func TestReleaseToneOfEveryCode(t *testing.T) {
	R, F := store.FoundRejected, store.FoundFiltered
	cases := []struct {
		status, code string
		want         Tone
	}{
		{store.FoundAccepted, "", ToneOK},
		// Rejected by the score.
		{R, "excluded", ToneMaybe},                        // S1
		{R, "score_non_ita", ToneNo},                      // S2 (MULTi without ITA too: point 3)
		{R, "score", ToneMaybe},                           // S2b
		{R, "quality", ToneNo},                            // S3
		{R, "dubbing", ToneNo},                            // S4
		{R, "seeders", ToneNo},                            // S5: red (message 426)
		{R, "resolution", ToneMaybe},                      // S6
		{R, "source", ToneMaybe},                          // S7a: yellow (message 426)
		{R, "source_pirated", ToneNo},                     // S7b
		{R, "remux_size", ToneMaybe},                      // S8
		{R, "", ToneOld},                                  // saved before schema 26: grey (message 429)
		{F, string(search.CodeCategory), ToneNo},          // F1
		{F, string(search.CodeSizeUnknown), ToneNo},       // F2
		{F, string(search.CodeSizeSmall), ToneNo},         // F3
		{F, string(search.CodeOtherTitle), ToneNo},        // F4
		{F, string(search.CodePackUnsupported), ToneNo},   // T1
		{F, string(search.CodePackUnknownSeason), ToneNo}, // T2
		{F, string(search.CodePackEpisode), ToneMaybe},    // T3
		{F, string(search.CodePackOtherSeason), ToneNo},   // T4: red (message 426)
		{F, string(search.CodePackTaken), ToneMaybe},      // T5
		{F, string(search.CodeYearOutside), ToneNo},       // T6, T8
		{F, string(search.CodeNoEpisode), ToneNo},         // T7
		{F, string(search.CodeUnknownEpisode), ToneNo},    // T9: red (message 426)
		{F, string(search.CodeOtherEpisodeTitle), ToneNo}, // as T9 (message 556, 3)
		{F, string(search.CodePartialPack), ToneMaybe},    // T10
		{F, string(search.CodeSeason0Pack), ToneNo},       // T11
		{F, string(search.CodeSeason0Untagged), ToneNo},   // T12
		{F, string(search.CodeWrongEpisode), ToneNo},      // T13
		{F, string(search.CodeNamesake), ToneMaybe},       // T14
		{F, string(search.CodeMovieIsShow), ToneNo},       // M1-M3
		{F, string(search.CodeYearOff), ToneNo},           // M4
		{F, string(search.CodeNoYearLoose), ToneNo},       // M5
		{F, string(search.CodeNoYearSmall), ToneMaybe},    // M6: yellow (message 426)
		{F, string(search.CodeNoYearOff), ToneMaybe},      // M7
		{F, string(search.CodeBlockedTwin), ToneNo},       // the same torrent as a blocked download (message 477)
		{F, "", ToneOld},                                  // saved before schema 26: grey (message 429)
	}
	seen := map[string]bool{}
	for _, c := range cases {
		if got := ReleaseTone(c.status, c.code); got != c.want {
			t.Errorf("ReleaseTone(%s, %q) = %s, want %s", c.status, c.code, got, c.want)
		}
		seen[c.code] = true
	}
	// Every code scoring gives has its row.
	for r := scoring.RejectedExcluded; r <= scoring.RejectedRemuxSize; r++ {
		if code := (scoring.Decision{Reject: r}).RejectCode(); !seen[code] {
			t.Errorf("no decision for the code %q of rejection %d", code, r)
		}
	}
}

// One badge per row: its word always, its tone, and the discard under it.
func TestReleaseBadge(t *testing.T) {
	A, R, F := store.FoundAccepted, store.FoundRejected, store.FoundFiltered
	blocked := "download bloccato: fermo da 9 ore"
	final := "torrent non valido" // any reason: final is told apart by the caller
	cases := []struct {
		name         string
		status, code string
		discarded    bool
		why          string
		final        bool
		want         RowBadge
	}{
		{"accepted", A, "", false, "", false, RowBadge{"accettata", ToneOK, "", true}},
		{"accepted, discarded after", A, "", true, blocked, false, RowBadge{"scartata prima", ToneMaybe, blocked, false}},
		{"accepted, discarded for good", A, "", true, final, true, RowBadge{"scartata prima", ToneNo, final, false}},
		{"accepted, discarded with no reason", A, "", true, "", false, RowBadge{"scartata prima", ToneMaybe, "scartata in precedenza", false}},
		{"rejected for the discard", R, "excluded", true, blocked, false, RowBadge{"scartata prima", ToneMaybe, blocked, false}},
		{"rejected for a final discard", R, "excluded", true, final, true, RowBadge{"scartata prima", ToneNo, final, false}},
		{"rejected, not Italian", R, "score_non_ita", false, "", false, RowBadge{"scartata", ToneNo, "", true}},
		{"rejected, HDTV", R, "source", false, "", false, RowBadge{"scartata", ToneMaybe, "", true}},
		{"rejected, HDTV, discarded", R, "source", true, blocked, false, RowBadge{"scartata", ToneMaybe, "scartata in precedenza: " + blocked, true}},
		{"left out, partial pack", F, string(search.CodePartialPack), false, "", false, RowBadge{"esclusa", ToneMaybe, "", true}},
		{"left out, partial pack, discarded for good", F, string(search.CodePartialPack), true, final, true, RowBadge{"esclusa", ToneNo, "scartata in precedenza: " + final, true}},
		{"left out, wrong episode", F, string(search.CodeWrongEpisode), false, "", false, RowBadge{"esclusa", ToneNo, "", true}},
		{"namesake", F, string(search.CodeNamesake), false, "", false, RowBadge{"omonima?", ToneMaybe, "", true}},
		{"old row", F, "", false, "", false, RowBadge{"esclusa", ToneOld, "", true}},            // grey (message 429)
		{"old row, rejected", R, "", false, "", false, RowBadge{"scartata", ToneOld, "", true}}, // grey (message 429)
		{"old row, discarded for good", R, "", true, final, true, RowBadge{"scartata", ToneNo, "scartata in precedenza: " + final, true}},
	}
	for _, c := range cases {
		if got := ReleaseBadge(c.status, c.code, c.discarded, c.why, c.final); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// The rows the page groups and the button it offers come from the code,
// never from the sentence.
func TestNamesakeOnlyAndTakesSeries(t *testing.T) {
	if !NamesakeOnly(store.FoundFiltered, string(search.CodeNamesake)) || NamesakeOnly(store.FoundRejected, string(search.CodeNamesake)) || NamesakeOnly(store.FoundFiltered, "") {
		t.Error("NamesakeOnly: only a filtered row with the code of a namesake")
	}
	for code, want := range map[string]bool{
		string(search.CodePackEpisode): true, string(search.CodePackOtherSeason): true, string(search.CodePackTaken): true,
		string(search.CodePackUnknownSeason): false, string(search.CodePackUnsupported): false, string(search.CodePartialPack): false, "": false,
	} {
		if TakesSeries(code) != want {
			t.Errorf("TakesSeries(%q) = %v, want %v", code, !want, want)
		}
	}
}
