package web

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/view"
)

type stillPlayer struct{ *watcher }

func (stillPlayer) Status() view.PlayerStatus { return view.PlayerStatus{On: true, Works: true} }

// Stato in three columns from 1500 px (message 686): the boxes are placed by
// the style alone, each where the markup has it, so the order that is heard is
// the one that is seen at every width; the player is a box of its own.
func TestStatoInThreeColumnsKeepsItsOrder(t *testing.T) {
	const program, player = `aria-labelledby="h-app"`, `aria-labelledby="h-player"`
	e := newEnvWith(t, func(o *Options) { o.Player = stillPlayer{&watcher{Handler: http.NotFoundHandler()}} })
	page := body(e.get("/stato"))
	var got []string
	for _, m := range regexp.MustCompile(`<section[^>]* aria-labelledby="(h-[a-z]+)"`).FindAllStringSubmatch(page, -1) {
		got = append(got, m[1])
	}
	if want := []string{"h-conn", "h-next", "h-rounds", "h-app", "h-player", "h-cfg"}; !slices.Equal(got, want) {
		t.Errorf("the boxes are %v, want %v", got, want)
	}
	i, j := strings.Index(page, program), strings.Index(page, player)
	if i < 0 || j < i || !strings.Contains(page[i:j], "</section>") {
		t.Error("the player is inside the section of the program: it cannot have a place of its own")
	}
	if off := body(newEnv(t).get("/stato")); !strings.Contains(off, program) || strings.Contains(off, player) {
		t.Error("without the player the page has a box for it")
	}

	css := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(body(e.get("/static/app.css")), "")
	top, media := splitMedia(t, css)
	wide := ""
	for _, m := range media {
		if m.query == "(min-width: 1500px)" {
			wide += m.body
		}
	}
	for _, c := range []struct{ sel, prop, want string }{
		{".stcol", "display", "contents"},
		{".stapp", "display", "contents"},
		{".stcols", "grid-template-rows", "1fr auto"}, // the searches grow, the rounds do not
		{`.stcols [aria-labelledby="h-next"]`, "grid-row", "1"},
		{`.stcols [aria-labelledby="h-rounds"]`, "grid-row", "2"},
		{".stapp > .stplayer", "grid-column", "1 / -1"},
	} {
		if v := lastDecl(wide, c.sel, c.prop); v != c.want {
			t.Errorf("from 1500 px %s { %s: %q }, want %q", c.sel, c.prop, v, c.want)
		}
	}
	if n := len(strings.Split(lastDecl(wide, ".stcols", "grid-template-columns"), "minmax")) - 1; n != 3 {
		t.Errorf("from 1500 px %d columns, want 3", n)
	}
	if v := lastDecl(top, ".stcols", "grid-template-columns"); v != "minmax(0, 2fr) minmax(0, 1fr)" {
		t.Errorf("under 1500 px the columns are %q, want the two of before", v)
	}
	if regexp.MustCompile(`(?:^|[;{\s])order:`).MatchString(wide) {
		t.Error("the style changes the order of the boxes")
	}
}
