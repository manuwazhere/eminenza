package view

import (
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// What happens without sources is in the plan, with the hours of the setting,
// and a release the person had chosen is said to be theirs (message 695).
func TestRefillSaysWhatHappensWithoutSources(t *testing.T) {
	fetch := func(waits bool) requests.RefillTitle {
		return requests.RefillTitle{RequestID: 1, Title: "Uno", Kind: requests.RefillFetch, Waits: waits}
	}
	for name, c := range map[string]struct {
		titles     []requests.RefillTitle
		want, text string
	}{
		"goes":  {[]requests.RefillTitle{fetch(false)}, "Se per 9 ore nessuno ha più il torrent, si cerca un'altra release.", "Uno"},
		"waits": {[]requests.RefillTitle{fetch(true)}, "non si cerca un'altra release", "Uno (resta ad aspettare)"},
		"both":  {[]requests.RefillTitle{fetch(true), fetch(false)}, "Dove c'è scritto «resta ad aspettare» no.", "Uno (resta ad aspettare)"},
		"chosen": {[]requests.RefillTitle{{RequestID: 1, Title: "Uno", Kind: requests.RefillSearch, Chosen: true}}, "",
			"Uno (la release l'avevi scelta tu: se ne cerca un'altra)"},
	} {
		p := requests.RefillPlan{Titles: c.titles, StallAfter: 9 * time.Hour}
		for _, x := range c.titles {
			if x.Kind == requests.RefillSearch {
				p.Search++
			} else {
				p.Fetch++
			}
		}
		r := RefillOf(p)
		if !strings.Contains(strings.Join(r.Notes, "\n"), c.want) || r.Parts[0].Names[0] != c.text {
			t.Errorf("%s: notes %q, names %q", name, r.Notes, r.Parts[0].Names)
		}
	}
}
