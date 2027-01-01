package web

import (
	"strings"
	"testing"
)

// Block 1b, commit 4: «Esplora le puntate» is under the form of the request
// (after «Hai già il torrent?», which is in its line, before «Dove guardarlo
// in Italia»), the menu is beside the title with no label «Stagione», and the
// menu is transparent like the other fields; the title has the face and the
// size of «Quali stagioni vuoi?».
func TestExploreCardIsUnderTheRequestWithTheMenuBesideTheTitle(t *testing.T) {
	e, _ := titleEnv(t, 3, nil)
	page := body(e.get("/titolo/tv/87108"))
	at := func(s string) int {
		t.Helper()
		i := strings.Index(page, s)
		if i < 0 {
			t.Fatalf("page lacks %q:\n%s", s, page)
		}
		return i
	}
	form, torrent, explore := at(`id="stagioni"`), at("Hai già il torrent? Aggiungilo a mano"), at(`id="esplora-puntate"`)
	if !(form < torrent && torrent < explore) {
		t.Errorf("order: form %d, «Hai già il torrent?» %d, «Esplora le puntate» %d; want them in this order", form, torrent, explore)
	}
	if i := strings.Index(page, `id="h-where"`); i >= 0 && i < explore {
		t.Errorf("«Dove guardarlo in Italia» (%d) is before «Esplora le puntate» (%d)", i, explore)
	}

	// The title and the menu in one line, the menu named by the title.
	line := page[at(`<div class="exploreline">`):]
	line = line[:strings.Index(line, "</select>")]
	if !strings.Contains(line, `<h2 id="esplora-titolo">Esplora le puntate</h2>`) || !strings.Contains(line, `<select id="esplora-stagione" name="stagione" aria-labelledby="esplora-titolo"`) {
		t.Errorf("the title and the menu are not in one line:\n%s", line)
	}
	if strings.Contains(page, `<label for="esplora-stagione">`) || strings.Contains(page, ">Stagione</label>") {
		t.Error("the menu still has the label «Stagione»")
	}
	// «Speciali» right after «Scegli una stagione».
	menu := page[at(`<select id="esplora-stagione"`):]
	menu = menu[:strings.Index(menu, "</select>")]
	if a, b := strings.Index(menu, "Scegli una stagione"), strings.Index(menu, "Speciali"); a < 0 || b < a || strings.Index(menu, "Stagione 1") < b {
		t.Errorf("the specials are not right after «Scegli una stagione»:\n%s", menu)
	}

	top, _ := appCSS(t)
	for _, c := range []struct{ sel, prop, want string }{
		{".explore select", "background-color", "transparent"},
		{".explore h2", "font-size", "1rem"},
		{".explore h2", "font-weight", "600"},
		{".seasonsbox > legend", "font-weight", "600"},
		{".exploreline", "display", "flex"},
	} {
		if v := lastDecl(top, c.sel, c.prop); v != c.want {
			t.Errorf("%s: %s %q, want %q", c.sel, c.prop, v, c.want)
		}
	}
}
