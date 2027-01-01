package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// settingsEnv is the interface with the Settings page over the real backend
// and the real engine: env is the environment alone, the engine starts with
// the settings of the database over it, as serve does.
func settingsEnv(t *testing.T, env config.Config, db, environ map[string]string) (*env, *embedded.Engine, *store.Store) {
	t.Helper()
	inForce, err := app.CheckSettings(env, db)
	if err != nil {
		t.Fatal(err)
	}
	eng, st := openEngine(t, inForce)
	for k, v := range db {
		if err := st.SetSetting(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnvWith(t, func(o *Options) {
		inForce.AllowedHosts = o.Config.AllowedHosts
		o.Config = inForce // what the rest of the interface has: the settings in force
		o.Settings = app.NewSettings(env, st, eng)
		o.Getenv = func(k string) string { return environ[k] }
		o.Downloads = &app.Downloads{DownloadEngine: eng, Store: st, Log: slog.New(slog.DiscardHandler)}
	})
	return e, eng, st
}

func settingsSaved(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	v, err := st.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Check, save, apply: the values of the form are saved, those that can be
// are in force in the engine at once (limits, ratios, queue), the
// encryption from the next start, and the page says which is which.
func TestSettingsSavedAndApplied(t *testing.T) {
	e, eng, st := settingsEnv(t, engineConfig(t), nil, nil)
	mustStatus(t, e.get("/impostazioni"), http.StatusOK)
	form := url.Values{"TORRENT_DOWNLOAD_KIB": {"300"}, "TORRENT_UPLOAD_KIB": {"40"}, "SEED_RATIO_MIN": {"1,5"}, "SEED_RATIO_MAX": {"4"},
		"TORRENT_MAX_ACTIVE": {"2"}, "TORRENT_ENCRYPTION": {config.EncryptionRequire}}
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusSeeOther)
	w = e.get(afterRedirect(t, w))
	mustContain(t, w, "Salvato; applicato subito:", "dal prossimo avvio:")
	if down, up := eng.RateLimits(); down != 300*1024 || up != 40*1024 {
		t.Errorf("limits of the engine = %d, %d", down, up)
	}
	if lo, hi := eng.SeedRatios(); lo != 1.5 || hi != 4 {
		t.Errorf("ratios of the engine = %g, %g", lo, hi)
	}
	if n := eng.MaxActive(); n != 2 {
		t.Errorf("downloads at once = %d", n)
	}
	// The engine took all but the encryption; what a command writes meanwhile it does not have.
	waiting := func() []string {
		t.Helper()
		b := e.srv.opt.Settings
		saved, err := b.Environment().WithSettings(settingsSaved(t, st))
		if err != nil {
			t.Fatal(err)
		}
		return view.SettingsWaiting(saved, b.InUse(e.srv.opt.Config))
	}
	if got := waiting(); !slices.Equal(got, []string{"TORRENT_ENCRYPTION"}) {
		t.Errorf("waiting %q", got)
	}
	if err := st.SetSetting(context.Background(), "TORRENT_MAX_ACTIVE", "5"); err != nil {
		t.Fatal(err)
	}
	if got := waiting(); !slices.Equal(got, []string{"TORRENT_ENCRYPTION", "TORRENT_MAX_ACTIVE"}) {
		t.Errorf("waiting after a command %q", got)
	}
	v := settingsSaved(t, st)
	if v["TORRENT_ENCRYPTION"] != config.EncryptionRequire || v["SEED_RATIO_MIN"] != "1.5" || v["TORRENT_DOWNLOAD_KIB"] != "300" {
		t.Errorf("saved = %v", v)
	}
}

// A form serve would refuse saves nothing and applies nothing: the page
// marks the value.
func TestSettingsRefusedSavesNothing(t *testing.T) {
	e, eng, st := settingsEnv(t, engineConfig(t), nil, nil)
	w := e.post("/impostazioni", url.Values{"SEED_RATIO_MIN": {"3"}, "SEED_RATIO_MAX": {"2"}, "TORRENT_DOWNLOAD_KIB": {"300"}})
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, "Niente è stato salvato")
	if v := settingsSaved(t, st); len(v) != 0 {
		t.Errorf("saved = %v, want nothing", v)
	}
	if down, _ := eng.RateLimits(); down != 0 {
		t.Errorf("limit applied = %d, want none", down)
	}
}

// refusingSettings is the real backend over an engine that takes nothing.
type refusingSettings struct{ real *app.Settings }

func (r refusingSettings) Settings(ctx context.Context) (map[string]string, error) {
	return r.real.Settings(ctx)
}
func (r refusingSettings) SaveSettings(ctx context.Context, set map[string]string, unset []string) error {
	return r.real.SaveSettings(ctx, set, unset)
}
func (r refusingSettings) Environment() config.Config { return r.real.Environment() }
func (r refusingSettings) InUse(start config.Config) config.Config {
	return r.real.InUse(start)
}
func (refusingSettings) EngineDown() string                            { return "" }
func (refusingSettings) DNS(context.Context) (s []string, system bool) { return nil, false }
func (refusingSettings) ApplySettings(context.Context, config.Config) error {
	return errors.New("engine closed")
}

// An engine that does not take the values: they stay saved, and the page
// says «salvato, si applicherà al riavvio».
func TestSettingsSavedWhenTheEngineRefuses(t *testing.T) {
	cfg := engineConfig(t)
	eng, st := openEngine(t, cfg)
	e := newEnvWith(t, func(o *Options) {
		cfg.AllowedHosts = o.Config.AllowedHosts
		o.Config = cfg
		o.Settings = refusingSettings{app.NewSettings(cfg, st, eng)}
	})
	w := e.post("/impostazioni", url.Values{"TORRENT_MAX_ACTIVE": {"3"}})
	mustStatus(t, w, http.StatusSeeOther)
	mustContain(t, e.get(afterRedirect(t, w)), "Salvato, si applicherà al riavvio")
	if v := settingsSaved(t, st); v["TORRENT_MAX_ACTIVE"] != "3" {
		t.Errorf("saved = %v, want the value kept", v)
	}
}

// A reset is saved with «Salva», with the rest of the form, in one
// transaction: the setting goes back to the environment (not to the value in
// force before: the page reads the environment from the backend), its row
// goes (no default is written), and the other field changed is saved too.
// The field of the setting reset is not read, whatever it has.
func TestSettingsResetSavedWithTheRest(t *testing.T) {
	envCfg := engineConfig(t)
	envCfg.TorrentDownloadLimit = 500 * 1024 // TORRENT_DOWNLOAD_KIB=500 in the environment
	e, eng, st := settingsEnv(t, envCfg, map[string]string{"TORRENT_DOWNLOAD_KIB": "100"}, map[string]string{"TORRENT_DOWNLOAD_KIB": "500"})
	if down, _ := eng.RateLimits(); down != 100*1024 {
		t.Fatalf("the engine starts with %d, want the database's 100 KiB/s", down)
	}
	page := body(e.get("/impostazioni"))
	for _, want := range []string{`<input id="f-TORRENT_DOWNLOAD_KIB" name="TORRENT_DOWNLOAD_KIB"`,
		`<input type="checkbox" name="ripristina" value="TORRENT_DOWNLOAD_KIB" data-field="f-TORRENT_DOWNLOAD_KIB" data-back="500"> Usa il valore dell`,
		`<p class="sethint resetnote" id="r-TORRENT_DOWNLOAD_KIB" hidden>torna al valore dell`, `src="static/settings.js"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "impostazioni/ripristina") {
		t.Error("the page still posts a reset on its own")
	}

	// Another value wrong: nothing removed, the box ticked again.
	w := e.post("/impostazioni", url.Values{"ripristina": {"TORRENT_DOWNLOAD_KIB"}, "TORRENT_DOWNLOAD_KIB": {"100"}, "TORRENT_MAX_ACTIVE": {"tanti"}})
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, `value="TORRENT_DOWNLOAD_KIB" data-field="f-TORRENT_DOWNLOAD_KIB" data-back="500" checked>`)
	if v := settingsSaved(t, st); v["TORRENT_DOWNLOAD_KIB"] != "100" || len(v) != 1 {
		t.Errorf("saved after a form refused = %v, want as before", v)
	}

	w = e.post("/impostazioni", url.Values{"ripristina": {"TORRENT_DOWNLOAD_KIB"}, "TORRENT_DOWNLOAD_KIB": {"100"}, "TORRENT_MAX_ACTIVE": {"2"}})
	mustStatus(t, w, http.StatusSeeOther)
	if down, _ := eng.RateLimits(); down != 500*1024 {
		t.Errorf("limit after the reset = %d, want the environment's 500 KiB/s", down)
	}
	if n := eng.MaxActive(); n != 2 {
		t.Errorf("downloads at once = %d, want 2 saved with the reset", n)
	}
	if v := settingsSaved(t, st); len(v) != 1 || v["TORRENT_MAX_ACTIVE"] != "2" {
		t.Errorf("saved = %v, want only the queue: the limit's row removed, no default written", v)
	}
	mustContain(t, e.get(afterRedirect(t, w)), "Salvato; applicato subito:")
}

// A reset whose whole set serve would refuse removes nothing: the maximum
// ratio of the database stays above the minimum only with the minimum of
// the database, so removing the minimum alone is refused.
func TestSettingsResetCheckedWithTheWhole(t *testing.T) {
	e, _, st := settingsEnv(t, engineConfig(t), map[string]string{"SEED_RATIO_MIN": "2", "SEED_RATIO_MAX": "3"}, nil)
	w := e.post("/impostazioni", url.Values{"ripristina": {"SEED_RATIO_MIN"}, "SEED_RATIO_MAX": {"0,5"}})
	mustStatus(t, w, http.StatusUnprocessableEntity)
	if v := settingsSaved(t, st); v["SEED_RATIO_MIN"] != "2" || v["SEED_RATIO_MAX"] != "3" {
		t.Errorf("saved = %v, want as before", v)
	}
}

// afterRedirect is the address a redirect of a form of /impostazioni leads
// to, resolved as the browser does.
func afterRedirect(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	base, _ := url.Parse("http://arr.lan:8787/impostazioni")
	to, err := base.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return to.RequestURI()
}

// settings.js and the markup agree: the boxes it looks for, the attributes
// it reads, the id of the note.
func TestSettingsScriptMatchesTheMarkup(t *testing.T) {
	src, err := os.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	for _, want := range []string{`input[name="ripristina"]`, "box.dataset.field", "box.dataset.back", `"r-" + box.value`} {
		if !strings.Contains(js, want) {
			t.Errorf("settings.js lacks %q", want)
		}
	}
	e, _, _ := settingsEnv(t, engineConfig(t), map[string]string{"TORRENT_MAX_ACTIVE": "3"}, nil)
	page := body(e.get("/impostazioni"))
	for _, want := range []string{`name="ripristina" value="TORRENT_MAX_ACTIVE" data-field="f-TORRENT_MAX_ACTIVE" data-back="0"`,
		`id="f-TORRENT_MAX_ACTIVE"`, `id="r-TORRENT_MAX_ACTIVE" hidden>torna al predefinito al salvataggio`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}
