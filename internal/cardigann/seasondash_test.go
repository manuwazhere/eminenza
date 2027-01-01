package cardigann

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/release"
)

var reNoPunct = regexp.MustCompile("[\\[!\"#$%&'()*+,\\-./:;<=>?@\\]^_`{|}~]")

// A definition that turns the punctuation into spaces takes the dash of a
// range of seasons away too: it comes back when the site wrote it, and an
// episode never becomes a range (message 603, 2).
func TestKeepSeasonDash(t *testing.T) {
	for _, c := range []struct {
		raw     string
		want    string // the title kept, "" for the one of the filters
		seasons []int  // what release.Parse reads of it
	}{
		{"Serie Finta - Sottotitolo S01-04 (2016-2022) ITA ENG FULL SERIES", "Serie Finta Sottotitolo S01-04 2016 2022 ITA ENG FULL SERIES", []int{1, 2, 3, 4}},
		{"Serie Finta [S01-S04] 1080p ITA", "Serie Finta S01-S04 1080p ITA", []int{1, 2, 3, 4}},
		{"Serie Finta S01 - S04 1080p ITA", "Serie Finta S01-S04 1080p ITA", []int{1, 2, 3, 4}},
		{"Serie.Finta.S01-04.1080p.ITA", "Serie Finta S01-04 1080p ITA", []int{1, 2, 3, 4}},
		{"Serie Finta s1-3 ITA", "Serie Finta s1-3 ITA", []int{1, 2, 3}},
		{"Serie Finta S01-04", "Serie Finta S01-04", nil}, // the last word after a dash is the group, for release.Parse
		// No dash on the site: as it was.
		{"Serie Finta S01 04 ITA", "", nil},
		{"Serie Finta S01 S04 ITA", "", []int{1, 4}},
		// Episodes, counts, audio.
		{"Serie Finta S01E04-05 ITA", "", nil},
		{"Serie Finta S01E01-S01E05 ITA", "", nil},
		{"Serie Finta S01 - 04 ITA", "", nil},
		{"Serie Finta S01-04E05 ITA", "", nil},
		{"Serie Finta S01-5.1 AAC ITA", "", nil},
		{"Serie Finta S01-04/10 ITA", "", nil},
		{"Serie Finta S01-1080p ITA", "", nil},
		{"Serie Finta S04-01 ITA", "", nil},
		// The same words twice: which one had the dash is not known.
		{"Serie Finta S01-04 S01 - 04 ITA", "", nil},
	} {
		val := strings.TrimSpace(normalizeSpace(reNoPunct.ReplaceAllString(c.raw, " ")))
		want := c.want
		if want == "" {
			want = val
		}
		got := keepSeasonDash(c.raw, val)
		if got != want {
			t.Errorf("%q: %q, want %q", c.raw, got, want)
		}
		if c.want != "" {
			if s := release.Parse(got).Seasons; !reflect.DeepEqual(s, c.seasons) {
				t.Errorf("%q: read as the seasons %v, want %v", got, s, c.seasons)
			}
		}
	}
	// A definition that writes the word as S01.
	for raw, val := range map[string]string{"Serie Finta Stagioni 1-4 ITA": "Serie Finta S01 4 ITA", "Serie Finta Stagione 01-04 ITA": "Serie Finta S01 04 ITA"} {
		got := keepSeasonDash(raw, val)
		if s := release.Parse(got).Seasons; !reflect.DeepEqual(s, []int{1, 2, 3, 4}) {
			t.Errorf("%q: %q, read as the seasons %v", raw, got, s)
		}
	}
}

// The filters of a definition that takes «Serie completa» and «Completa» out of
// the title, as one of the catalog does: the sign is only in what the site
// wrote (message 606, 3).
func TestTheSignTheFiltersTakeAway(t *testing.T) {
	away := regexp.MustCompile(`(?i)(Serie completa|Completat?a?|in pausa)`)
	four := []int{1, 2, 3, 4}
	for _, c := range []struct {
		raw, want string
		seasons   []int
	}{
		{"Serie Finta S01 04 [Serie completa] ITA 1080p", "Serie Finta S01-04 ITA 1080p", four},
		{"Serie Finta S01.04 - Serie Completa - ITA 1080p", "Serie Finta S01-04 ITA 1080p", four},
		{"Serie Finta S1 4 Serie TV Completa ITA", "Serie Finta S1-4 Serie TV ITA", four},
		{"Serie Finta S01 04 Serie completa", "Serie Finta [S01-04]", four}, // alone at the end, «-04» would be the group
		{"Serie Finta S01 04 (2016-2022) ITA FULL SERIES", "Serie Finta S01-04 2016 2022 ITA FULL SERIES", four},
		// As before.
		{"Serie Finta S01 04 Completa ITA 1080p", "Serie Finta S01 04 ITA 1080p", nil},
		{"Serie Finta S01 04 ITA 1080p", "Serie Finta S01 04 ITA 1080p", nil},
		{"Serie Finta S01 04 di 10 Serie completa ITA", "Serie Finta S01 04 di 10 ITA", nil},
		{"Serie Finta S01 5.1 Serie completa ITA", "Serie Finta S01 5 1 ITA", nil},
	} {
		val := strings.TrimSpace(normalizeSpace(away.ReplaceAllString(reNoPunct.ReplaceAllString(c.raw, " "), "")))
		got := keepSeasonDash(c.raw, val)
		if s := release.Parse(got).Seasons; got != c.want || !reflect.DeepEqual(s, c.seasons) {
			t.Errorf("%q: %q, seasons %v; want %q, %v", c.raw, got, s, c.want, c.seasons)
		}
	}
}
