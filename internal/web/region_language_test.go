package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/tmdb"
)

func withLanguage(lang, region string) func(*Options) {
	return func(o *Options) { o.Config.DiscoverLanguage, o.Config.TMDBRegion = lang, region }
}

// The rows of the region and the language come right after the trending
// ones, in the order of the plan; without a language there are no rows of
// "italiani".
func TestHomeRowsOfLanguageAndRegion(t *testing.T) {
	e := newEnvWith(t, withLanguage("it", "IT"))
	html := body(e.get("/"))
	order := []string{`home/riga/tendenza?`, `home/riga/film-italiani?`, `home/riga/serie-italiane?`, `home/riga/novita-streaming?`, `home/riga/film-popolari?`, `home/riga/serie-popolari?`, `home/riga/prossime-uscite?`}
	last := -1
	for _, k := range order {
		i := strings.Index(html, k)
		if i < 0 {

			t.Fatalf("home lacks %s:\n%s", k, html)
		}
		if i < last {
			t.Errorf("%s is out of order", k)
		}
		last = i
	}
	mustContain(t, e.get("/"), "Film italiani", "Serie italiane", "Novità in streaming in Italia")

	none := newEnvWith(t, withLanguage("", "IT"))
	html = body(none.get("/"))
	if strings.Contains(html, "film-italiani") || strings.Contains(html, "serie-italiane") {
		t.Error("rows of italiani without a language")
	}
	if !strings.Contains(html, "novita-streaming") {
		t.Error("the streaming row needs no language")
	}
}

// The italian rows discover by original language, in popularity; the
// streaming row merges the two kinds, newest first, in the region.
func TestLanguageAndStreamingRowsAskTMDB(t *testing.T) {
	e := newEnvWith(t, withLanguage("it", "IT"))
	mustStatus(t, e.get("/home/riga/film-italiani"), http.StatusOK)
	o := e.tmdb.discovered[len(e.tmdb.discovered)-1]
	if o.OriginalLanguage != "it" || o.Streaming || o.Sort != tmdb.SortPopularity {
		t.Errorf("film-italiani asked %+v", o)
	}
	e.tmdb.mu.Lock()
	e.tmdb.discovered = nil
	e.tmdb.mu.Unlock()
	mustStatus(t, e.get("/home/riga/novita-streaming"), http.StatusOK)
	// the rows before it are read again to leave out their titles: only the streaming discovers are looked at
	kinds := 0
	for _, o := range e.tmdb.discovered {
		if !o.Streaming {
			continue
		}
		if o.Sort != tmdb.SortNewest || o.OriginalLanguage != "" {
			t.Errorf("streaming row asked %+v", o)
		}
		kinds++
	}
	if kinds < 2 {
		t.Errorf("streaming row asked %d discovers, want one per kind", kinds)
	}
}

// Esplora: the filter is a field of the order form, the choices are named
// after the settings, and a filter combines with genre and order.
func TestExploreFilter(t *testing.T) {
	e := newEnvWith(t, withLanguage("it", "IT"))
	w := e.get("/esplora/?tipo=film")
	mustContain(t, w, `<select name="filtro" aria-label="Filtro">`, `<option value="" selected>Tutti</option>`, `<option value="it">Solo italiani</option>`, `<option value="streaming">In streaming in Italia</option>`)
	last := func() tmdb.DiscoverOptions {
		e.tmdb.mu.Lock()
		defer e.tmdb.mu.Unlock()
		return e.tmdb.discovered[len(e.tmdb.discovered)-1]
	}
	w = e.get("/esplora/?tipo=film&filtro=it&ordine=popolari")
	mustStatus(t, w, http.StatusOK)
	if o := last(); o.OriginalLanguage != "it" || o.Streaming {
		t.Errorf("filter it asked %+v", o)
	}
	mustContain(t, w, `<option value="it" selected>Solo italiani</option>`, `filtro=it`) // the chips and the next page keep it
	// Trending has no filtered list: the order falls on the popular ones.
	mustNotContain(t, e.get("/esplora/?tipo=serie&filtro=streaming&ordine=tendenza"), `value="tendenza"`)
	e.get("/esplora/?tipo=serie&filtro=streaming&genere=35&ordine=votati")
	if o := last(); !o.Streaming || o.Genre != 35 || o.Sort != tmdb.SortVote {
		t.Errorf("streaming + genre + order asked %+v", o)
	}
	// Upcoming movies with a filter come from a discover, not from the list of TMDB.
	e.tmdb.mu.Lock()
	e.tmdb.discovered = nil
	e.tmdb.mu.Unlock()
	e.get("/esplora/?tipo=film&filtro=it&ordine=in-uscita")
	if len(e.tmdb.discovered) == 0 || last().Sort != tmdb.SortUpcoming {
		t.Error("filtered upcoming did not use a discover")
	}
	// An unknown filter is no filter.
	e.tmdb.mu.Lock()
	e.tmdb.discovered = nil
	e.tmdb.mu.Unlock()
	e.get("/esplora/?tipo=film&filtro=xx&ordine=popolari")
	if len(e.tmdb.discovered) != 0 { // the plain popular list of TMDB
		t.Errorf("unknown filter asked %+v", e.tmdb.discovered)
	}
	// The kind and genre buttons carry the filter by the form.
	mustContain(t, e.get("/esplora/?tipo=film&filtro=it"), `hx-include="[name=ordine],[name=filtro]"`)

	// Without a language the choice is not offered, and the address that asks for it is ignored.
	none := newEnvWith(t, withLanguage("", "IT"))
	w = none.get("/esplora/?tipo=film&filtro=it&ordine=popolari")
	mustNotContain(t, w, `Solo italiani`)
	mustContain(t, w, `<option value="streaming">In streaming in Italia</option>`)
	// Another language names the choice after it; another region, the streaming.
	other := newEnvWith(t, withLanguage("en", "US"))
	mustContain(t, other.get("/esplora/?tipo=film"), `Solo in en`, `In streaming (US)`)
}

// The legacy address of an italian row leads to Esplora with the filter.
func TestItalianRowLeadsToTheFilter(t *testing.T) {
	e := newEnvWith(t, withLanguage("it", "IT"))
	w := e.get("/esplora/film-italiani")
	if got := w.Header().Get("Location"); !strings.Contains(got, "filtro=it") || !strings.Contains(got, "tipo=film") {
		t.Errorf("film-italiani leads to %q (%d)", got, w.Code)
	}
}

// The two settings are on the Settings page; a form that sends back the
// defaults writes none of them, and an empty language (no filter) is saved
// as the person's choice.
func TestSettingsRegionAndLanguage(t *testing.T) {
	cfg := engineConfig(t)
	cfg.TMDBRegion, cfg.DiscoverLanguage = "IT", "it" // what Load gives
	e, _, st := settingsEnv(t, cfg, nil, nil)
	mustContain(t, e.get("/impostazioni"), `name="TMDB_REGION" type="text" value="IT"`, `name="DISCOVER_LANGUAGE" type="text" value="it"`)
	w := e.post("/impostazioni", url.Values{"TMDB_REGION": {"IT"}, "DISCOVER_LANGUAGE": {"it"}})
	mustStatus(t, w, http.StatusSeeOther)
	if v := settingsSaved(t, st); len(v) != 0 {
		t.Errorf("the defaults sent back were saved: %v", v)
	}
	w = e.post("/impostazioni", url.Values{"TMDB_REGION": {"us"}, "DISCOVER_LANGUAGE": {""}})
	mustStatus(t, w, http.StatusSeeOther)
	v := settingsSaved(t, st)
	if got, ok := v["DISCOVER_LANGUAGE"]; !ok || got != "" || v["TMDB_REGION"] != "US" {
		t.Errorf("saved = %v", v)
	}
	w = e.post("/impostazioni", url.Values{"TMDB_REGION": {"ITA"}})
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, "Un codice di paese di due lettere")
}
