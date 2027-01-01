package web

import (
	"regexp"
	"testing"
)

// The genres of a title are as high as the controls, their words placed as
// theirs (R18d, 30 November): a flex box of --ctl-h with the words in the
// middle and the lift of the controls; letters, border and corner as before.
func TestGenresAreAsHighAsTheControls(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for prop, want := range map[string]string{
		"display": "inline-flex", "align-items": "center", "height": "var(--ctl-h)", "padding": "0 var(--s3)", "padding-bottom": "var(--ctl-lift)",
		"border": "1px solid var(--line)", "border-radius": "var(--radius-ctl)", "font-size": ".85rem",
	} {
		if v := lastDecl(css, ".genres li", prop); v != want {
			t.Errorf(".genres li: %s %q, want %q", prop, v, want)
		}
	}
	// A genre that is a link: the link fills its height.
	for prop, want := range map[string]string{"display": "flex", "align-items": "center", "align-self": "stretch", "padding": "0 var(--s3)", "padding-bottom": "var(--ctl-lift)"} {
		if v := lastDecl(css, ".genres a", prop); v != want {
			t.Errorf(".genres a: %s %q, want %q", prop, v, want)
		}
	}
	if v := lastDecl(css, ".genres li:has(a)", "padding"); v != "0" {
		t.Errorf(".genres li:has(a): padding %q, want 0", v)
	}
	mustContain(t, e.get("/titolo/movie/192"), `<ul class="genres">`)
}
