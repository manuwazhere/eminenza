package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
)

// The address of the solver from the page: in force at once in Stato and among
// the addresses a .torrent is never taken from; one that is wrong or has a
// password saves nothing; empty is none, though the environment has one.
func TestSolverFromTheSettingsPage(t *testing.T) {
	const key = config.SolverKey
	const env = "http://u:segreto@192.0.2.4:8191"
	e := newEnvWith(t, func(o *Options) {
		base, err := config.Load(func(k string) string {
			return map[string]string{"TMDB_READ_TOKEN": "x", "DATA_DIR": t.TempDir(), key: env}[k]
		})
		if err != nil {
			t.Fatal(err)
		}
		base.AllowedHosts = o.Config.AllowedHosts
		o.Config, o.Settings = base, app.NewSettings(base, o.Store, nil)
		o.Getenv = func(k string) string { return map[string]string{key: env}[k] }
	})
	page := e.get("/impostazioni")
	mustContain(t, page, `name="FLARESOLVERR_URL" type="text" class="wide" inputmode="url" autocapitalize="off" spellcheck="false" value="http://192.0.2.4:8191"`, `name="era.FLARESOLVERR_URL" value="http://192.0.2.4:8191"`, "Indirizzo del solver")
	if strings.Contains(page.Body.String()+e.get("/stato").Body.String(), "segreto") {
		t.Error("the password of the environment is shown")
	}
	save := func(was, v string) *httptest.ResponseRecorder {
		return e.post("/impostazioni", url.Values{key: {v}, "era." + key: {was}})
	}
	// The page sent back as it is does not save the address without its password.
	mustStatus(t, save("http://192.0.2.4:8191", "http://192.0.2.4:8191"), http.StatusSeeOther)
	if v := settingsSaved(t, e.st); len(v) != 0 {
		t.Errorf("nothing changed, saved %v", v)
	}
	for _, bad := range []string{"192.0.2.5:8191", "http://u:p@192.0.2.5:8191"} {
		w := save("http://192.0.2.4:8191", bad)
		mustStatus(t, w, http.StatusUnprocessableEntity)
		mustContain(t, w, "Un indirizzo completo, per esempio http://192.168.50.50:8191")
	}

	var asked atomic.Int32
	solver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.Add(1) }))
	defer solver.Close()
	w := save("http://192.0.2.4:8191", " "+solver.URL+"/ ")
	mustStatus(t, w, http.StatusSeeOther)
	mustContain(t, e.get("/"+strings.TrimPrefix(w.Header().Get("Location"), "./")), "applicato subito: indirizzo del solver", "Usa il valore dell&#39;ambiente (http://192.0.2.4:8191)")
	mustContain(t, e.get("/stato"), solver.URL)
	saved, err := e.srv.savedSettings(context.Background())
	if err != nil || app.SourceOptions(e.srv.opt.Config, saved).Services[1] != solver.URL {
		t.Errorf("the services: %v, %v", saved, err)
	}

	mustStatus(t, save(solver.URL, ""), http.StatusSeeOther)
	if v, ok := settingsSaved(t, e.st)[key]; !ok || v != "" {
		t.Errorf("none saved as %q, %v", v, ok)
	}
	mustContain(t, e.get("/impostazioni"), `name="FLARESOLVERR_URL" type="text" class="wide" inputmode="url" autocapitalize="off" spellcheck="false" value=""`)
	if strings.Contains(e.get("/stato").Body.String(), "192.0.2.4:8191") {
		t.Error("Stato still has the one of the environment")
	}
	if asked.Load() != 0 {
		t.Error("a save asked something to the solver")
	}
	mustStatus(t, e.post("/impostazioni", url.Values{"ripristina": {key}}), http.StatusSeeOther)
	if v := settingsSaved(t, e.st); len(v) != 0 {
		t.Errorf("after the reset: %v", v)
	}
}
