package view

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The episodes of a release in the plan of «Usa questa», in few words.
func TestThePlanSaysTheEpisodesOfARelease(t *testing.T) {
	for _, c := range []struct {
		in   *requests.PlanInside
		want string
	}{
		{nil, ""},
		{&requests.PlanInside{}, "Che puntate ha: non si sa ancora"},
		{&requests.PlanInside{Known: true}, "Che puntate ha: nessuna di questa stagione"},
		{&requests.PlanInside{Known: true, Episodes: []int{1, 2, 3}}, "Nei file: le puntate 1-3"},
		{&requests.PlanInside{Known: true, Episodes: []int{1, 2, 3}, Asked: true}, "Nei file: le puntate 1-3|le hai già, o sono in arrivo"},
		{&requests.PlanInside{Known: true, Episodes: []int{1, 2, 3}, Asked: true, Gives: []int{1, 2, 3}}, "Nei file: le puntate 1-3|ti mancano tutte"},
		{&requests.PlanInside{Known: true, Episodes: []int{4}, Asked: true, Gives: []int{4}}, "Nei file: la puntata 4|ti manca"},
		{&requests.PlanInside{Known: true, Episodes: []int{1, 2, 3, 5}, Unread: 1, Asked: true, Gives: []int{5}, Lacks: []int{6, 7, 9}},
			"Nei file: le puntate 1-3 e 5|un altro video non dice che puntata è|di queste ti manca la puntata 5|non ha le puntate 6-7 e 9, che ti mancano"},
	} {
		plan := requests.AdoptPlan{Request: store.Request{ID: 1, Kind: "tv", Title: "Serie"}, Inside: c.in, InQBT: true}
		plan.Target = &requests.AdoptTarget{Season: 1}
		got := ""
		for _, s := range AdoptPlanText(plan).Sections {
			if strings.HasPrefix(s.Title, "Nei file") || strings.HasPrefix(s.Title, "Che puntate") {
				got = strings.Join(append([]string{s.Title}, s.Lines...), "|")
			}
		}
		if got != c.want {
			t.Errorf("%+v:\n%q, want\n%q", c.in, got, c.want)
		}
	}
}
