package view

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// «Risolvi…» of a download set aside: «Scarta» is recommended when the library
// has all of its episodes, and the plans tell what is on its way for them.
func TestResolveADownloadSetAside(t *testing.T) {
	t.Parallel()
	ch := requests.FailedChoices{Choices: []requests.FailedChoice{{Action: requests.FailedRetry}, {Action: requests.FailedDiscard}}}
	for _, w := range ResolveWays(ch) {
		if w.Recommended {
			t.Errorf("recommended with episodes missing: %+v", w)
		}
	}
	ch.AllThere = true
	if w := ResolveWays(ch)[0]; w.Action != requests.FailedDiscard || !w.Recommended || w.Why != "le sue puntate ci sono già tutte, da altri download" {
		t.Errorf("first way = %+v, want «Scarta» recommended", w)
	}

	text := func(p requests.FailedPlan) string {
		var b strings.Builder
		for _, s := range FailedPlanText(p).Sections {
			b.WriteString(s.Title + "\n" + strings.Join(s.Lines, "\n") + "\n")
		}
		return b.String()
	}
	p := requests.FailedPlan{Action: requests.FailedDiscard, Grab: store.Grab{SetAside: true}}
	p.Coming = []store.Grab{{Title: "Serie.S01-ALTRO"}}
	if got := text(p); !strings.Contains(got, "Per le sue puntate è già in arrivo:\nSerie.S01-ALTRO") || !strings.Contains(got, "le puntate che mancano si cercano già") {
		t.Errorf("plan = %s", got)
	}
	p.Coming, p.AllThere = nil, true
	if got := text(p); strings.Contains(got, "in arrivo") || !strings.Contains(got, "le sue puntate ci sono già tutte") {
		t.Errorf("plan = %s", got)
	}
}
