package web

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// planningAdopter plans the removal of an orphan complete or not, and notes
// whether each plan was asked with the files.
type planningAdopter struct {
	*suggestingAdopter
	complete bool
	mu       sync.Mutex
	asked    []bool
}

func (a *planningAdopter) PlanOrphanRemove(_ context.Context, hash string, files bool, _ requests.BelowMinimum) (requests.OrphanRemovePlan, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, files)
	p := requests.OrphanRemovePlan{Hash: hash, Name: "Mezzo.Film", WithFiles: files, Progress: .4}
	p.Seed.Complete = a.complete
	if a.complete {
		p.Progress = 1
	}
	return p, nil
}

// K5 (message 416): the plan of the removal of an orphan not complete,
// opened with no choice of the files, is the one with its files, and the
// page shows «Torrent e file» chosen; a complete one, or a choice in the
// address, stays as before.
func TestOrphanNotCompleteGoesWithItsFilesByDefault(t *testing.T) {
	for _, tc := range []struct {
		name     string
		complete bool
		query    string
		want     string
		asked    []bool
	}{
		{"not complete", false, "", `value="si" checked`, []bool{false, true}},
		{"not complete, only the torrent chosen", false, "?file=no", `value="no" checked`, []bool{false}},
		{"complete", true, "", `value="no" checked`, []bool{false}},
	} {
		var ad *planningAdopter
		e := newEnvWith(t, func(o *Options) {
			ad = &planningAdopter{suggestingAdopter: &suggestingAdopter{fakeAdopter: o.Adopter.(*fakeAdopter)}, complete: tc.complete}
			o.Config.Downloader = "embedded"
			o.Adopter = ad
		})
		w := e.get("/orfani/" + hash40("a") + "/rimuovi" + tc.query)
		mustStatus(t, w, http.StatusOK)
		if page := body(w); !strings.Contains(page, tc.want) {
			t.Errorf("%s: page without %q:\n%s", tc.name, tc.want, page)
		}
		ad.mu.Lock()
		if !slices.Equal(ad.asked, tc.asked) {
			t.Errorf("%s: plans asked with files %v, want %v", tc.name, ad.asked, tc.asked)
		}
		ad.mu.Unlock()
	}
}
