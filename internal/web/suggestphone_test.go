package web

import (
	"net/http"
	"regexp"
	"testing"
)

// On a phone the suggestions go from a margin of the page to the other and
// what does not fit under the header scrolls in the list; over 700 px they are
// as wide as the field (message 686).
func TestTheSuggestionsOfAPhoneGoFromMarginToMargin(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	phone := ""
	for _, m := range media {
		if m.query == "(max-width: 700px)" {
			phone += m.body
		}
	}
	for _, c := range []struct{ where, css, sel, prop, want string }{
		{"wide", top, ".search", "position", "relative"},
		{"wide", top, ".suggest", "left", "0"},
		{"wide", top, ".suggest", "right", "0"},
		{"wide", top, ".suggest-list", "max-height", ""},
		{"phone", phone, ".search", "position", "static"}, // the sides are the header's
		{"phone", phone, ".suggest", "left", "var(--gutter)"},
		{"phone", phone, ".suggest", "right", "var(--gutter)"},
		{"phone", phone, ".suggest", "top", "auto"}, // under the field, whatever its height
		{"phone", phone, ".suggest-list", "overflow-y", "auto"},
		{"phone", phone, ".suggest-list li:not(.all) a", "flex-wrap", "wrap"}, // a long state goes under the title
	} {
		if v := lastDecl(c.css, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s { %s: %q }, want %q", c.where, c.sel, c.prop, v, c.want)
		}
	}
	if !regexp.MustCompile(`max-height: calc\(100vh - 5rem\); max-height: calc\(100dvh - 5rem\)`).MatchString(phone) {
		t.Error("the list is not as high as the screen left by the header, with a value for the browsers without dvh")
	}
	if v := lastDecl(phone, ".suggest-list", "overscroll-behavior"); v != "" {
		t.Error("at the end of the list the finger does not go on to the page: the last rows stay behind a keyboard that covers them")
	}

	// A list that scrolls is a stop of the Tab key unless it says it is not: the arrows walk it from the field.
	w := e.do(http.MethodGet, "/cerca?q=rosa", nil, htmx)
	if !regexp.MustCompile(`<ul class="suggest-list"[^>]* tabindex="-1">`).MatchString(body(w)) {
		t.Error("the list of the suggestions is a stop of the Tab key")
	}
}
