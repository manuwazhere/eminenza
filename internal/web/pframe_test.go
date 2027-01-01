package web

import (
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/view"
)

// In the panel of a request the status is in a frame as a control, not one:
// as high as the controls, with their corner, no background and no hand;
// border and words in the colour of the badge of the same state. On the
// cards of «Richieste» the status has no frame: the badge is on the poster
// (R18b, 30 November).
func TestPanelStatusInAFrameOfTheColourOfItsBadge(t *testing.T) {
	e := newEnv(t)
	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	for prop, want := range map[string]string{"min-height": "var(--ctl-h)", "border": "1px solid", "border-radius": "var(--radius-ctl)", "background": "transparent", "cursor": "default"} {
		if v := lastDecl(css, ".pframe", prop); v != want {
			t.Errorf(".pframe: %s %q, want %q", prop, v, want)
		}
	}
	// The lines of the panel do not widen it (contain: inline-size, R11b);
	// the frame is as wide as its words, so it is not contained: contained
	// a fit-content box is 0 wide and the words go out of it.
	if v := lastDecl(css, ".pfast > .pframe", "contain"); v != "none" {
		t.Errorf(".pfast > .pframe: contain %q, want none", v)
	}
	if v := lastDecl(css, ".pframe", "width"); v != "fit-content" {
		t.Errorf(".pframe: width %q, want fit-content", v)
	}
	colour := map[view.BadgeKey]string{
		view.BadgeAvailable: "var(--ok)", view.BadgePartial: "var(--ok)",
		view.BadgeDownloading: "var(--accent-text)", view.BadgeDownloaded: "var(--accent-text)",
		view.BadgeSearching: "var(--muted)", view.BadgeRequested: "var(--muted)",
		view.BadgeNotFound: "var(--warn)", view.BadgeRefused: "var(--warn)",
		view.BadgeBlocked: "var(--bad)", view.BadgeImportFail: "var(--bad)", view.BadgeMissing: "var(--bad)",
	}
	for k, want := range colour {
		if v := lastDecl(css, ".pframe.k-"+string(k), "color"); v != want {
			t.Errorf(".pframe.k-%s: color %q, want %q", k, v, want)
		}
	}

	requestsOfEveryKind(t, e)
	grid := body(e.get("/richieste"))
	if strings.Contains(grid, "pframe") {
		t.Error("a card of «Richieste» has the frame of the panel")
	}
	rs, err := e.st.Requests(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// «Import non riuscito» is a button to «Risolvi…» (message 420, U2): a
	// link with the same frame (message 422: not filled).
	reKey := regexp.MustCompile(`<(?:p|a) class="pstate pframe k-([a-z_]+)(?: resolve" href="[^"]+)?">([^<]*)</(?:p|a)>`)
	cards := map[string]string{} // status → colour of the badge of its card
	for _, c := range reCard.FindAllString(grid, -1) {
		if b, s := rePill.FindStringSubmatch(c), rePState.FindStringSubmatch(c); b != nil && s != nil {
			cards[s[1]] = b[1]
		}
	}
	for _, r := range rs {
		m := reKey.FindStringSubmatch(e.panelOf(r))
		if m == nil {
			t.Errorf("request %d: no frame in the panel", r.ID)
			continue
		}
		if _, ok := colour[view.BadgeKey(m[1])]; !ok {
			t.Errorf("request %d: frame of the kind %q, with no colour", r.ID, m[1])
		}
		if want, ok := cards[strings.TrimSuffix(m[2], " · Risolvi…")]; ok && m[1] != want {
			t.Errorf("request %d, %q: frame %s, badge of its card %s", r.ID, m[2], m[1], want)
		}
	}
}
