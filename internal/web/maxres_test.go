package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The maximum lowered from the page (message 593, 1): the two selects are one row,
// the downloads above stay and are said with their link, and a 2160p release a
// search had accepted is yellow on the list, taken only by hand.
func TestTheMaximumSavedFromThePage(t *testing.T) {
	t.Parallel()
	set := &memSettings{env: config.Config{MaxResolutionMovies: 2160, MaxResolutionTV: 2160}}
	l, _, old := westworldWith(t, store.GrabImported, false, func(o *Options) { o.Settings = set })
	page := body(l.get("/impostazioni"))
	_, row, _ := strings.Cut(page, `aria-label="Qualità massima"`)
	row, _, _ = strings.Cut(row, `<div class="setrow`)
	for _, want := range []string{`<label for="f-MAX_RESOLUTION_MOVIES">Film</label>`, `<label for="f-MAX_RESOLUTION_TV">Serie</label>`, "Film: predefinito 2160p", "Serie: predefinito 2160p"} {
		if !strings.Contains(row, want) {
			t.Errorf("the row does not have %q:\n%s", want, row)
		}
	}

	// A value refused is said for its own select; nothing is saved.
	w := l.post("/impostazioni", url.Values{"MAX_RESOLUTION_MOVIES": {"2160p"}, "MAX_RESOLUTION_TV": {"720p"}})
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body(w), "Serie: 2160p oppure 1080p.") || strings.Contains(body(w), "Film: 2160p oppure") || len(set.m) != 0 {
		t.Errorf("720p: %d, saved %v", w.Code, set.m)
	}

	w = l.post("/impostazioni", url.Values{"MAX_RESOLUTION_MOVIES": {"2160p"}, "MAX_RESOLUTION_TV": {"1080p"}})
	page = body(l.get("/" + strings.TrimPrefix(w.Header().Get("Location"), "./")))
	if want := `<li><a href="titolo/tv/87108">Chernobyl, stagione 2</a> (2160p, in pausa)</li>`; !strings.Contains(page, want) || strings.Count(page, "(2160p, ") != 1 {
		t.Errorf("after the save %v (%d to %q) the page does not say %q", set.m, w.Code, w.Header().Get("Location"), want)
	}
	if !strings.Contains(page, `name="ripristina" value="MAX_RESOLUTION_TV"`) || strings.Contains(page, `name="ripristina" value="MAX_RESOLUTION_MOVIES"`) {
		t.Error("the box of the default is not only of the setting saved")
	}
	if page = body(l.get("/impostazioni")); strings.Contains(page, "Restano come sono") {
		t.Error("said again without a save")
	}
	if g, _ := l.st.Grab(context.Background(), old.ID); g.State != store.GrabDownloading || len(l.client.Deletes) != 0 {
		t.Errorf("the download above changed: %s, %d removed", g.State, len(l.client.Deletes))
	}

	if err := l.st.ReplaceFound(context.Background(), l.req.ID, 2, 0, []store.FoundRelease{
		{Status: store.FoundAccepted, ReleaseID: "z", Title: "Chernobyl.S02.2160p.WEB-DL.x265.ITA-NEW", Indexer: "Uno", Indexers: "Uno", Size: 6, Score: 100, Quality: "WEBDL-2160p", FoundAt: l.now}}); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/richieste/%d/release?stagione=2&episodio=0", l.req.ID)
	page = body(l.get(path))
	_, row, _ = strings.Cut(page, "ITA-NEW")
	row, _, _ = strings.Cut(row, "\n  </tr>")
	forms := formsIn(row, path, page)
	if !strings.Contains(row, "2160p: per le serie il massimo è 1080p") || !strings.Contains(row, "tone-maybe") || len(forms) != 1 || forms[0].label != "Accetta comunque" || forms[0].values.Get("accetta") != "1" {
		t.Errorf("the 2160p one on the list: %+v\n%s", forms, row)
	}
}
