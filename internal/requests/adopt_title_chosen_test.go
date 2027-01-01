package requests

import (
	"context"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// A release of a search chosen by hand for a title with no request: the plan
// keeps the choice, and the confirmation records the grab as a choice by hand
// (event «chosen»), as it does for a request.
func TestAdoptForTitleKeepsTheChoiceOfASearch(t *testing.T) {
	t.Parallel()
	e := specialTitleEnv(t)
	ctx := context.Background()
	pl := indexer.Payload{Torrent: torrentOf(titleSpecial2)}
	tr := specialTitle(&pl, 2)
	tr.Chosen = &Chosen{ReleaseID: "alpha|sp2", Indexer: "alpha", Score: 100, Quality: "1080p"}
	plan, err := e.titlePlan(t, tr)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Chosen == nil || plan.Chosen.ReleaseID != "alpha|sp2" || plan.ForTitle == nil || !plan.ForTitle.SpecialsOnly {
		t.Fatalf("plan: chosen %+v, title %+v", plan.Chosen, plan.ForTitle)
	}
	// Planned again as the web does (the plan carries the choice): the same.
	again, err := e.svc.PlanAdopt(ctx, AdoptRequest{ForTitle: plan.ForTitle, Payload: &pl, Target: plan.Target, Chosen: tr.Chosen})
	if err != nil || again.Chosen == nil || again.Chosen.ReleaseID != "alpha|sp2" {
		t.Fatalf("planned again: %+v, %v", again.Chosen, err)
	}
	res, err := e.svc.AdoptForTitle(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := e.st.Events(ctx, res.Grab.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range evs {
		found = found || ev.GrabID == res.Grab.ID && ev.Kind == EventChosen
	}
	if !found {
		t.Errorf("no event %q for the grab: %+v", EventChosen, evs)
	}
}
