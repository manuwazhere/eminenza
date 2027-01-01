package web

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/upnp"
	"github.com/manuwazhere/eminenza/internal/view"
)

// wholeConfig is engineConfig with the values every configuration has: each
// select then has its value among its choices.
func wholeConfig(t *testing.T) config.Config {
	c := engineConfig(t)
	c.MaxResolutionMovies, c.MaxResolutionTV = 2160, 2160
	return c
}

// Two pages open: each saves the fields changed in it, and does not put back
// what the other saved. Every field goes with the value it was loaded with.
func TestSettingsSaveOnlyWhatChanged(t *testing.T) {
	e, _, st := settingsEnv(t, wholeConfig(t), nil, nil)
	first, second := settingsForm(t, e.get("/impostazioni").Body.String()), settingsForm(t, e.get("/impostazioni").Body.String())
	for _, k := range config.SettingKeys {
		if !first.Has(k) || first.Get(k) != first.Get(wasPrefix+k) || !first.Has(wasPrefix+k) {
			t.Errorf("%s: field %q, loaded with %q", k, first.Get(k), first.Get(wasPrefix+k))
		}
	}
	first.Set("TORRENT_MAX_CONNS", "200")
	first.Set("MAX_RESOLUTION_TV", "1080p")
	first.Set("MAX_BITRATE", "9")
	mustStatus(t, e.post("/impostazioni", first), http.StatusSeeOther)
	second.Set("TORRENT_SEED_CONNS", "5")
	mustStatus(t, e.post("/impostazioni", second), http.StatusSeeOther)
	v := settingsSaved(t, st)
	if len(v) != 4 || v["TORRENT_MAX_CONNS"] != "200" || v["MAX_RESOLUTION_TV"] != "1080p" || v["MAX_BITRATE"] != "9" || v["TORRENT_SEED_CONNS"] != "5" {
		t.Errorf("saved = %v", v)
	}
}

// A page that comes back with an error keeps the values it was loaded with:
// saved again once corrected, it still writes only what was changed in it.
func TestSettingsErrorThenSavedAgain(t *testing.T) {
	e, _, st := settingsEnv(t, wholeConfig(t), nil, nil)
	form := settingsForm(t, e.get("/impostazioni").Body.String())
	if err := st.SetSetting(context.Background(), "TORRENT_MAX_CONNS", "200"); err != nil { // elsewhere, meanwhile
		t.Fatal(err)
	}
	loaded := form.Get(wasPrefix + "TORRENT_PORT")
	form.Set("TORRENT_PORT", "70000")
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusUnprocessableEntity)
	form = settingsForm(t, w.Body.String())
	if form.Get("TORRENT_PORT") != "70000" || form.Get(wasPrefix+"TORRENT_PORT") != loaded || form.Get("TORRENT_MAX_CONNS") != form.Get(wasPrefix+"TORRENT_MAX_CONNS") {
		t.Fatalf("form sent back: %v", form)
	}
	form.Set("TORRENT_PORT", "36001")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	if v := settingsSaved(t, st); len(v) != 2 || v["TORRENT_PORT"] != "36001" || v["TORRENT_MAX_CONNS"] != "200" {
		t.Errorf("saved = %v", v)
	}
}

// Two values checked together: the one not changed here is that of the
// database now, and the page says that it is no longer the one shown.
func TestSettingsPairWithAValueChangedElsewhere(t *testing.T) {
	e, _, st := settingsEnv(t, wholeConfig(t), nil, nil)
	form := settingsForm(t, e.get("/impostazioni").Body.String())
	if err := st.SetSetting(context.Background(), "SEED_RATIO_MAX", "2"); err != nil {
		t.Fatal(err)
	}
	form.Set("SEED_RATIO_MIN", "3")
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, "Nel frattempo questo valore è cambiato (adesso è 2): ricarica la pagina.")
	if v := settingsSaved(t, st); len(v) != 1 {
		t.Errorf("saved = %v", v)
	}
}

// With its port taken the engine is down, and the interface works: the
// Settings page answers and saves another port, and it and Download say why
// (Status: TestStatusPageWithThePortTaken of cmd/eminenza).
func TestSettingsWithThePortTaken(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	e, eng, st := settingsEnv(t, wholeConfig(t), map[string]string{"TORRENT_PORT": port}, nil)
	if eng.Down() == nil {
		t.Fatal("the engine is up")
	}
	why := "Motore torrent non avviato: la porta " + port + " è già occupata da un altro programma. Riprova da solo ogni mezzo minuto; se non basta, cambiala in Impostazioni e riavvia."
	w := e.get("/impostazioni")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<p class="notice error">`+why+`</p>`)
	form := settingsForm(t, w.Body.String())
	if form.Get("TORRENT_PORT") != port {
		t.Errorf("port shown %q", form.Get("TORRENT_PORT"))
	}
	form.Set("TORRENT_PORT", "0")
	form.Set("TORRENT_MAX_ACTIVE", "3") // taken at once by an engine that runs
	w = e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusSeeOther)
	mustContain(t, e.get(afterRedirect(t, w)), "Salvato; dal prossimo avvio: porta dei peer, download insieme.")
	if v := settingsSaved(t, st); v["TORRENT_PORT"] != "0" {
		t.Errorf("saved = %v", v)
	}
	w = e.get("/download")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, `<p class="notice">`+why+`</p>`)
	mustContain(t, e.get("/download/dati"), why)
}

// The three limits of the connections have a maximum, told under the field: a
// huge number would end the process at every start.
func TestSettingsMaximumOfTheConnections(t *testing.T) {
	e, _, st := settingsEnv(t, wholeConfig(t), nil, nil)
	form := settingsForm(t, e.get("/impostazioni").Body.String())
	keys := map[string]string{"TORRENT_MAX_CONNS": "da 0 (nessun tetto) a 10000.", "TORRENT_MAX_CONNS_PER_TORRENT": "da 1 a 10000.", "TORRENT_SEED_CONNS": "da 1 a 10000."}
	for k := range keys {
		form.Set(k, "1000000000")
	}
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusUnprocessableEntity)
	for k, want := range keys {
		mustContain(t, w, `id="e-`+k+`">Un numero intero `+want)
		form.Set(k, "10000")
	}
	if v := settingsSaved(t, st); len(v) != 0 {
		t.Errorf("saved = %v", v)
	}
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
}

// The port and the interface are looked at as they will be together: the same
// port as the web interface is good on another address, and the address
// cannot be taken away while the port stays.
func TestSettingsPortAndInterfaceTogether(t *testing.T) {
	env := wholeConfig(t)
	env.ListenAddr, env.TorrentBind, env.TorrentDNS = "127.0.0.1:8787", "", ""
	e, _, st := settingsEnv(t, env, nil, nil)
	const refused = `id="e-TORRENT_PORT">La porta 8787 è quella della pagina web`
	form := settingsForm(t, e.get("/impostazioni").Body.String())
	form.Set("TORRENT_PORT", "8787")
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, refused)
	form.Set("TORRENT_BIND", "192.0.2.7")
	form.Set("TORRENT_DNS", "192.0.2.1")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	saved := settingsSaved(t, st)
	if saved["TORRENT_PORT"] != "8787" || saved["TORRENT_BIND"] != "192.0.2.7" {
		t.Fatalf("saved = %v", saved)
	}
	form = settingsForm(t, e.get("/impostazioni").Body.String())
	form.Set("TORRENT_BIND", "")
	w = e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, refused)
	form = settingsForm(t, e.get("/impostazioni").Body.String())
	form["ripristina"] = []string{"TORRENT_BIND"}
	mustStatus(t, e.post("/impostazioni", form), http.StatusUnprocessableEntity)
	if err := app.NewSettings(env, st, nil).SaveSettings(context.Background(), nil, []string{"TORRENT_BIND"}); !errors.Is(err, config.ErrPortIsWeb) {
		t.Errorf("the interface taken away under the page: %v", err)
	}
	form = settingsForm(t, e.get("/impostazioni").Body.String())
	form.Set("TORRENT_BIND", "")
	form.Set("TORRENT_PORT", "36001")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
}

// The port of the web interface is refused under its field; one saved before
// LISTEN_ADDR changed does not refuse the other settings.
func TestSettingsPortOfTheWebInterface(t *testing.T) {
	env := engineConfig(t)
	env.ListenAddr = "127.0.0.1:8787"
	e, _, st := settingsEnv(t, env, nil, nil)
	form := settingsForm(t, e.get("/impostazioni").Body.String())
	form.Set("TORRENT_PORT", "8787")
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, `id="e-TORRENT_PORT">La porta 8787 è quella della pagina web`)
	if v := settingsSaved(t, st); len(v) != 0 {
		t.Errorf("saved = %v", v)
	}
	e, eng, st := settingsEnv(t, env, map[string]string{"TORRENT_PORT": "8787"}, nil)
	if eng.Down() == nil {
		t.Fatal("the engine took the port of the web interface")
	}
	form = settingsForm(t, e.get("/impostazioni").Body.String())
	form.Set("TORRENT_MAX_ACTIVE", "3")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	if v := settingsSaved(t, st); v["TORRENT_MAX_ACTIVE"] != "3" {
		t.Errorf("saved = %v", v)
	}
}

// UPnP with an interface chosen: the page says that it is off, keeps the
// value, and takes both changes in one save.
func TestSettingsUPnPWithAnInterface(t *testing.T) {
	env := engineConfig(t)
	env.TorrentBind, env.TorrentDNS = "", ""
	e, _, st := settingsEnv(t, env, map[string]string{"TORRENT_BIND": "127.0.0.1", "TORRENT_DNS": "127.0.0.1:1"}, nil)
	w := e.get("/impostazioni")
	const why = "Spento finché è scelta un&#39;interfaccia di rete"
	mustContain(t, w, why)
	form := settingsForm(t, w.Body.String())
	form.Set("TORRENT_BIND", "")
	form.Set("TORRENT_UPNP", selectOptions(t, w.Body.String(), "TORRENT_UPNP")[1].value)
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	if v := settingsSaved(t, st); v["TORRENT_UPNP"] != "true" || v["TORRENT_BIND"] != "" {
		t.Errorf("saved = %v", v)
	}
	if strings.Contains(e.get("/impostazioni").Body.String(), why) {
		t.Error("still said off with no interface")
	}
}

// The six are fields in their groups, and no longer among the variables of
// the environment alone.
func TestEngineSettingsInTheirGroups(t *testing.T) {
	got := map[string]string{}
	for _, s := range view.SettingsForm(view.SettingsInput{}) {
		for _, f := range s.Fields {
			got[f.Key] = s.Title + "/" + f.Label + "/" + f.Default
		}
	}
	for k, want := range map[string]string{
		"TORRENT_PORT": "Rete/Porta dei peer/0 (automatica)", "TORRENT_UPNP": "Rete/Apri la porta sul router (UPnP)/Spento (predefinito)",
		"TORRENT_UTP": "Rete/uTP accanto a TCP/Spento (predefinito)", "TORRENT_MAX_CONNS": "Connessioni/Connessioni in tutto/400",
		"TORRENT_MAX_CONNS_PER_TORRENT": "Connessioni/Per torrent che scarica/80", "TORRENT_SEED_CONNS": "Connessioni/Per torrent in semina/10",
	} {
		if got[k] != want {
			t.Errorf("%s: %q, want %q", k, got[k], want)
		}
	}
	var names []string
	for _, r := range view.EngineEnvRows(config.Config{}) {
		names = append(names, r.Name)
	}
	if strings.Join(names, " ") != "DOWNLOADER DOWNLOAD_DIR TORRENT_STATE_DIR" {
		t.Errorf("from the environment alone: %v", names)
	}
}

// routerDownloads is the engine with what its router said.
type routerDownloads struct {
	*app.Downloads
	router upnp.Status
}

func (d routerDownloads) Stats(ctx context.Context) (*view.EngineStats, error) {
	st, err := d.Downloads.Stats(ctx)
	if st != nil {
		st.Router = d.router
	}
	return st, err
}

// The page says under UPnP how it went with the router, with the words of the
// lamp of the port in Download; nothing when the engine that runs has it off.
func TestSettingsSayWhatTheRouterDid(t *testing.T) {
	env := engineConfig(t)
	eng, st := openEngine(t, env)
	at := time.Now()
	router := upnp.Status{State: upnp.Answered, Port: 36001, TCP: upnp.Result{Outcome: upnp.Open, External: 36001, At: at}}
	for _, on := range []bool{true, false} {
		e := newEnvWith(t, func(o *Options) {
			env.AllowedHosts, env.TorrentUPnP = o.Config.AllowedHosts, on
			o.Config = env
			without := env
			without.TorrentBind, without.TorrentDNS = "", ""
			o.Settings = app.NewSettings(without, st, eng)
			o.Downloads = routerDownloads{&app.Downloads{DownloadEngine: eng, Store: st, Log: slog.New(slog.DiscardHandler)}, router}
		})
		said := "Il router ha aperto la porta 36001 (TCP), alle " + at.Format("15:04") + "."
		if got := strings.Contains(e.get("/impostazioni").Body.String(), said); got != on {
			t.Errorf("UPnP %v: said %v", on, got)
		}
		if on {
			mustContain(t, e.get("/download"), said)
		}
	}
}
