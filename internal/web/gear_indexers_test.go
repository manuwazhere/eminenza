package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// «Indexers» is in the menu of the gear (message 480: from the phone the
// main row did not fit): not in the main row, after «Stato», with its dot;
// the gear is lit on its page. The gear has one dot, for orphans, updates
// of the catalog or both; each entry of the menu has its own.
func TestIndexersInTheGear(t *testing.T) {
	src := newCatalogSource(t, madeUp("Tracker finto", "https://finto.example/"))
	a, _ := realAdmin(t, src)
	e := newEnvWith(t, func(o *Options) { o.Indexers = a; o.Config.IndexerMode = "both"; o.Config.DataDir = a.DataDir })

	pg := openPage(t, e, "/indexers", nil)
	nav := pg.body[strings.Index(pg.body, `aria-label="Principale"`):]
	nav = nav[:strings.Index(nav, "</nav>")]
	if strings.Contains(nav, "indexers") {
		t.Errorf("«Indexers» is still in the main row: %s", nav)
	}
	ixHas(t, pg.body, `class="gearbtn on"`, `aria-label="Altro: orfani, stato, indexers"`,
		`<span id="gear-dot" hx-get="ingranaggio/punto" hx-trigger="load" hx-swap="innerHTML"></span>`)
	orfani, entry := strings.Index(pg.body, `role="menuitem" href="orfani"`), strings.Index(pg.body, `<li role="none"><a role="menuitem" href="indexers" aria-current="page">Indexers<span id="ix-dot" hx-get="indexers/punto" hx-trigger="load" hx-swap="innerHTML"></span></a></li>`)
	// The entries are in alphabetical order (message 521).
	if entry < 0 || orfani < entry || strings.Index(pg.body, `role="menuitem" href="stato"`) < orfani {
		t.Errorf("the entries of the gear are not in alphabetical order (%d %d)", entry, orfani)
	}
	// On another page the gear is not lit, and the entry is not current.
	home := openPage(t, e, "/", nil)
	ixHas(t, home.body, `class="gearbtn"`, `<a role="menuitem" href="indexers">Indexers<span id="ix-dot"`)

	// Nothing: no dot anywhere.
	mustStatus(t, e.get("/ingranaggio/punto"), http.StatusNoContent)
	mustStatus(t, e.get("/indexers/punto"), http.StatusNoContent)
	mustStatus(t, e.get("/orfani/punto"), http.StatusNoContent)

	// An update waiting: the dot on the gear and on «Indexers».
	src.set(madeUp("Tracker finto", "https://nuovo.example/"))
	ixDone(t, e, ixSend(t, e, openPage(t, e, "/indexers", nil), "Controlla ora", nil))
	gear := e.get("/ingranaggio/punto")
	mustStatus(t, gear, http.StatusOK)
	ixHas(t, gear.Body.String(), `<span class="geardot" aria-hidden="true"></span><span class="sr">1 aggiornamento del catalogo in attesa</span>`)
	mustContain(t, e.get("/indexers/punto"), `class="navdot"`)
	mustStatus(t, e.get("/orfani/punto"), http.StatusNoContent)

	// Orphans too: still one dot on the gear, both entries with theirs.
	e.orphan("Boh.2001", hash40("d"), requests.Suggestion{})
	e.now = e.now.Add(orphanCountTTL + time.Second)
	gear = e.get("/ingranaggio/punto")
	if n := strings.Count(gear.Body.String(), "geardot"); n != 1 {
		t.Errorf("%d dots on the gear: %s", n, gear.Body.String())
	}
	ixHas(t, gear.Body.String(), `<span class="sr">Ci sono torrent orfani; 1 aggiornamento del catalogo in attesa</span>`)
	mustContain(t, e.get("/orfani/punto"), `class="navdot"`)
	mustContain(t, e.get("/indexers/punto"), `class="navdot"`)
}

// Without the embedded indexers the gear has no «Indexers», and its dot is
// the one of the orphans.
func TestGearDotWithoutIndexers(t *testing.T) {
	e := newEnv(t)
	w := e.get("/")
	mustNotContain(t, w, `href="indexers"`, "indexers/punto")
	mustContain(t, w, `aria-label="Altro: orfani, stato"`)
	mustStatus(t, e.get("/ingranaggio/punto"), http.StatusNoContent)
	e.orphan("Boh.2001", hash40("d"), requests.Suggestion{})
	e.now = e.now.Add(orphanCountTTL + time.Second)
	mustContain(t, e.get("/ingranaggio/punto"), `class="geardot"`, "Ci sono torrent orfani")
}
