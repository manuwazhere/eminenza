package web

import (
	"html"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// The release of an episode with no language tag is judged by the original
// language of the show, as in the search of the request: for a show that is
// originally Italian it scores 100 (its name is of the title of the request)
// and passes, for an English one it is -10000
// (the form of «Usa questa» then asks «Usa comunque»).
func TestBrowseEpisodeScoresByTheOriginalLanguage(t *testing.T) {
	const name = "Chernobyl.S01E02.1080p.WEB-DL.x264-GRP"
	for _, tc := range []struct {
		lang   string
		passes bool
	}{{"it", true}, {"en", false}} {
		b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{browseRel("alpha", name, 5, time.Hour, time.Now(), 5000)}})
		b.openAll()
		e := browseEnv(t, b)
		r := e.seasonsShowIn(5, tc.lang)
		list := body(e.do("GET", seasonListSrc(t, e, r, 1), nil, htmx))
		var link string
		for _, m := range epSearchRe.FindAllStringSubmatch(list, -1) {
			if m[2] == "S01E02" {
				link = html.UnescapeString(m[1])
			}
		}
		first := openPage(t, e, "/"+link, nil)
		pg := settle(t, e, first, pollOf(t, first))
		f := useFormOf(t, pg, name)
		if under := f.fields.Get("accetta") == "1"; under == tc.passes {
			t.Errorf("original %q: under the minimum = %v, want %v:\n%s", tc.lang, under, !tc.passes, f.tag)
		}
		if got := strings.Contains(pg.body, `<span class="tag filtered">non-ITA</span>`); got == tc.passes {
			t.Errorf("original %q: «non-ITA» shown = %v", tc.lang, got)
		}
		// The name is of the title of the request («Chernobyl»): with an
		// Italian original the rule on releases with no language tag gives
		// ITA, as in the search of the request (deviation 1, message 392).
		if got := strings.Contains(pg.body, `<span class="tag accepted">ITA</span>`); got != (tc.lang == "it") {
			t.Errorf("original %q: «ITA» shown = %v", tc.lang, got)
		}
	}
}
