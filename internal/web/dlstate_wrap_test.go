package web

import (
	"regexp"
	"testing"
)

// Message 477: no text of the column Stato of Download is cut. The state
// and its second line ("in semina fino al minimo", the longest
// "controllo non riuscito: usa Ricontrolla") go to a new line inside the
// column, at every width (measured with Chromium from 900 to 2560 px and
// in split screen, esito 478).
func TestTheColumnStatoWrapsItsTexts(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for _, c := range []struct{ prop, want string }{
		{"white-space", "normal"},
		{"text-overflow", "clip"},
		{"overflow-wrap", "anywhere"},
	} {
		if v := lastDecl(css, ".dltable td.c-stato", c.prop); v != c.want {
			t.Errorf(".dltable td.c-stato: %s %q, want %q", c.prop, v, c.want)
		}
	}
}
