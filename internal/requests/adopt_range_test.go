package requests

import (
	"context"
	"strings"
	"testing"
)

// «Aggiungi un torrent…» with a torrent of some episodes of a season, named
// with a range («S01E1-4», «S01E01-04», «S01E01-E04»): the plan, assigned to
// the episodes 1 to 4, must not say that the name points at S01E01 (the
// parser used to read the range as its first episode). Parser cases are in
// release_test.go and testdata/release_names.tsv (db234e8).
func TestAdoptWarnsNothingForARangeOfEpisodes(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"Serie.Finta.S01E1-4.ITA.1080p",
		"Serie.Finta.S01E01-04.ITA",
		"Serie.Finta.S01E01-E04.ITA",
		"serie finta s01e1-4",
		"Serie Finta S01E01-04 [SATrip DivX Ita Mp3] TNT Village",
		"Serie.Finta.S01E01E02E03E04.ITA.1080p.WEB-DL-GRP",
	} {
		t.Run(name, func(t *testing.T) {
			e := newAdoptEnv(t)
			plan, err := e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.show.ID, Hash: e.ours(name, 0.1), Target: &AdoptTarget{Season: 1, Episodes: []int{1, 2, 3, 4}}})
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range plan.Warnings {
				if strings.Contains(w, "indica") {
					t.Errorf("warning %q: the name says episodes 1 to 4", w)
				}
			}
		})
	}
}
