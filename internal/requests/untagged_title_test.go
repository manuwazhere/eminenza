package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The search of a request gives the scoring its Italian titles: a release with
// no language tag of an Italian film counts as ITA only with the Italian title
// in its name (deviation 1, message 392). Here the English RALBG, with
// more seeders, scored 100 and is now rejected; the one with the Italian
// title is sent.
func TestSearchGivesTheItalianTitlesToTheScoring(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.tmdb.movie = tmdb.Movie{Details: tmdb.Details{ID: 192, Title: "Il silenzio dei prosciutti", OriginalTitle: "Il silenzio dei prosciutti",
		OriginalLanguage: "it", Year: 1994, EnglishTitle: "The Silence of the Hams"}, Runtime: 85}
	english := rel("The Silence of the Hams 1994 1080p BluRay x265 RALBG", gibs(2), 900)
	italian := rel("Il.Silenzio.Dei.Prosciutti.1994.1080p.BluRay.x264-GRP", gibs(3), 5)
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{english, italian} }
	req := e.movieRequest(t)

	res, err := e.svc.Process(context.Background(), req.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outcomes) != 1 || res.Outcomes[0].State != store.StateSent || len(res.Outcomes[0].Picks) != 1 {
		t.Fatalf("outcomes = %+v", res.Outcomes)
	}
	if got := res.Outcomes[0].Picks[0].Release.Title; got != italian.Title {
		t.Errorf("sent %q, want the release with the Italian title", got)
	}
	found, _ := e.st.Found(context.Background(), req.ID, 0, 0)
	scores := map[string]int{}
	for _, f := range found {
		scores[f.Title] = f.Score
	}
	if scores[italian.Title] != 100 || scores[english.Title] != 0 {
		t.Errorf("scores = %v, want 100 for the Italian title and 0 for the English one", scores)
	}
}

// A held pack is judged today with the Italian titles of the request too, as
// in its search: an untagged release of the Italian title keeps its ITA.
func TestSeasonTargetHasTheItalianTitles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	req := store.Request{Title: "Gomorra - La serie", OriginalTitle: "Gomorra", OriginalLanguage: "it", Runtime: 50}
	target := seasonTarget(e.svc.Profile, req, []store.Episode{{Season: 1, Episode: 1, Runtime: 50}}, 1)
	if len(target.Italian) != 2 || target.Italian[0] != req.Title || target.Italian[1] != req.OriginalTitle {
		t.Fatalf("target.Italian = %q, want the it-IT and the original title", target.Italian)
	}
	held := store.Grab{Title: "Gomorra.S01.1080p.WEB-DL.H264-GRP", Size: 10 << 30}
	if d := decideToday(e.svc.Profile, target, held); d.Score != 100 {
		t.Errorf("held pack scored %d today, want 100", d.Score)
	}
}
