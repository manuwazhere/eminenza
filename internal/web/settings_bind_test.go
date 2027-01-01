package web

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/view"
)

var (
	reSettingsForm = regexp.MustCompile(`(?s)<form class="settings" method="post" action="impostazioni"[^>]*>(.*?)</form>`)
	reTextField    = regexp.MustCompile(`<input id="[^"]*" name="([^"]+)" type="text"[^>]*? value="([^"]*)"`)
	reWasField     = regexp.MustCompile(`<input type="hidden" name="(era\.[^"]+)" value="([^"]*)">`)
	reSelect       = regexp.MustCompile(`(?s)<select id="[^"]*" name="([^"]+)"[^>]*>(.*?)</select>`)
	reOption       = regexp.MustCompile(`<option value="([^"]*)"( selected)?>([^<]*)</option>`)
	reResetBox     = regexp.MustCompile(`<input type="checkbox" name="ripristina" value="([^"]+)" data-field="[^"]*" data-back="([^"]*)"( checked)?>`)
)

// markupOption is a choice of a select as the markup has it.
type markupOption struct {
	value, label string
	selected     bool
}

// selectOptions are the options of the select name in the page.
func selectOptions(t *testing.T, page, name string) []markupOption {
	t.Helper()
	for _, m := range reSelect.FindAllStringSubmatch(page, -1) {
		if m[1] != name {
			continue
		}
		var out []markupOption
		for _, o := range reOption.FindAllStringSubmatch(m[2], -1) {
			out = append(out, markupOption{html.UnescapeString(o[1]), html.UnescapeString(o[3]), o[2] != ""})
		}
		return out
	}
	t.Fatalf("no select %s in the page", name)
	return nil
}

// settingsForm is the form of the Settings page as the browser sends it,
// untouched: every text field with its value, every select with its option
// selected (the first when none is), and the boxes of a reset that are
// ticked.
func settingsForm(t *testing.T, page string) url.Values {
	t.Helper()
	m := reSettingsForm.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no form of the settings in:\n%s", page)
	}
	form := url.Values{}
	for _, f := range reTextField.FindAllStringSubmatch(m[1], -1) {
		form.Set(f[1], html.UnescapeString(f[2]))
	}
	for _, f := range reWasField.FindAllStringSubmatch(m[1], -1) {
		form.Set(f[1], html.UnescapeString(f[2]))
	}
	for _, s := range reSelect.FindAllStringSubmatch(m[1], -1) {
		opts := reOption.FindAllStringSubmatch(s[2], -1)
		if len(opts) == 0 {
			t.Fatalf("select %s with no option", s[1])
		}
		v := opts[0][1]
		for _, o := range opts {
			if o[2] != "" {
				v = o[1]
			}
		}
		form.Set(s[1], html.UnescapeString(v))
	}
	for _, b := range reResetBox.FindAllStringSubmatch(m[1], -1) {
		if b[3] != "" {
			form.Add("ripristina", b[1])
		}
	}
	return form
}

// resetBox is the box of a reset of key in the page: its data-back.
func resetBox(t *testing.T, page, key string) (back string, ok bool) {
	t.Helper()
	for _, b := range reResetBox.FindAllStringSubmatch(page, -1) {
		if b[1] == key {
			return html.UnescapeString(b[2]), true
		}
	}
	return "", false
}

// bindEnv is the interface with the Settings page over the real backend,
// for the bind: the environment of env (config.Load, nothing real read),
// the settings of db already in the database, the interfaces given.
func bindEnv(t *testing.T, environ, db map[string]string, ifaces []view.NetInterface) (*env, func() map[string]string) {
	t.Helper()
	envCfg, err := config.Load(func(k string) string { return environ[k] })
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvWith(t, func(o *Options) {
		envCfg.AllowedHosts = o.Config.AllowedHosts
		o.Config = envCfg
		o.Settings = app.NewSettings(envCfg, o.Store, nil) // no engine: nothing applied at once
		o.Getenv = func(k string) string { return environ[k] }
		o.Interfaces = func() []view.NetInterface { return ifaces }
	})
	for k, v := range db {
		if err := e.st.SetSetting(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}
	return e, func() map[string]string { return settingsSaved(t, e.st) }
}

var testInterfaces = []view.NetInterface{
	{Name: "lo", IPv4: "127.0.0.1", Up: true, Loopback: true},
	{Name: "eth0", IPv4: "192.168.50.108", Up: true},
	{Name: "wg1", IPv4: "10.0.0.2"},
}

// The choices of TORRENT_BIND: «Nessun vincolo», the interfaces with an
// IPv4 address that are not a loopback (one down marked «spenta»), the one
// of the environment selected; the DNS next to it; both from the next
// start, and no longer among the variables shown only. The form sent back
// untouched writes nothing; an interface chosen without the DNS is refused
// under the DNS and saves nothing; with the DNS it is saved; «Nessun
// vincolo» over the bind of the environment is saved as empty, with the box
// that gives the environment's back.
func TestSettingsBindChoices(t *testing.T) {
	environ := map[string]string{"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/dl", "TORRENT_BIND": "eth0", "TORRENT_DNS": "192.168.50.106"}
	e, saved := bindEnv(t, environ, nil, testInterfaces)
	page := body(e.get("/impostazioni"))
	got := selectOptions(t, page, "TORRENT_BIND")
	want := []markupOption{{"", "Nessun vincolo", false}, {"eth0", "eth0 — 192.168.50.108", true}, {"wg1", "wg1 — 10.0.0.2 (spenta)", false}}
	if len(got) != len(want) {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("option %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	for _, k := range []string{"TORRENT_BIND", "TORRENT_DNS"} {
		if !regexp.MustCompile(`name="` + k + `"[^>]*>(?s:.*?)<span class="tag restart">al riavvio</span>`).MatchString(page) {
			t.Errorf("%s is not marked «al riavvio»", k)
		}
		if strings.Contains(page, `<code class="setvar">`+k+`</code>`) {
			t.Errorf("%s is still among the variables shown only", k)
		}
	}
	form := settingsForm(t, page)
	if form.Get("TORRENT_BIND") != "eth0" || form.Get("TORRENT_DNS") != "192.168.50.106" {
		t.Fatalf("form of the page = %v", form)
	}

	// Sent back untouched: nothing written.
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	if v := saved(); len(v) != 0 {
		t.Errorf("saved after the form untouched = %v, want nothing", v)
	}

	// An interface without the DNS: refused under the DNS, nothing saved.
	form.Set("TORRENT_BIND", want[2].value)
	form.Set("TORRENT_DNS", "")
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusUnprocessableEntity)
	refused := body(w)
	mustContain(t, w, `<p class="seterr" id="e-TORRENT_DNS">Con un&#39;interfaccia scelta serve il DNS raggiungibile da lì (quello della VPN): senza, non si salva niente.</p>`,
		"Niente è stato salvato")
	if strings.Contains(refused, `id="e-TORRENT_BIND"`) || strings.Contains(refused, `id="e-SEED_RATIO_MAX"`) {
		t.Error("the refusal is told under another field than the DNS")
	}
	if v := saved(); len(v) != 0 {
		t.Errorf("saved after the refusal = %v, want nothing", v)
	}
	if o := selectOptions(t, refused, "TORRENT_BIND"); !o[2].selected {
		t.Errorf("the page sent back does not keep the interface chosen: %+v", o)
	}

	// With the DNS: saved, from the next start.
	form.Set("TORRENT_DNS", "10.0.0.1")
	w = e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusSeeOther)
	mustContain(t, e.get(afterRedirect(t, w)), "Salvato; dal prossimo avvio: interfaccia di rete, server DNS.")
	if v := saved(); len(v) != 2 || v["TORRENT_BIND"] != "wg1" || v["TORRENT_DNS"] != "10.0.0.1" {
		t.Errorf("saved = %v", v)
	}

	// «Nessun vincolo» over eth0 of the environment: saved as empty.
	page = body(e.get("/impostazioni"))
	form = settingsForm(t, page)
	form.Set("TORRENT_BIND", "")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	if v := saved(); len(v) != 2 || v["TORRENT_BIND"] != "" || v["TORRENT_DNS"] != "10.0.0.1" {
		t.Errorf("saved after «Nessun vincolo» = %v", v)
	}
	page = body(e.get("/impostazioni"))
	if o := selectOptions(t, page, "TORRENT_BIND"); !o[0].selected {
		t.Errorf("«Nessun vincolo» not selected: %+v", o)
	}
	if back, ok := resetBox(t, page, "TORRENT_BIND"); !ok || back != "eth0" {
		t.Errorf("box of the reset of the bind = %q, %v; want the environment's eth0", back, ok)
	}
	mustContain(t, e.get("/impostazioni"), "Usa il valore dell&#39;ambiente (eth0)")
}

// A bind saved that is not there now (D3): shown as «wg0 (assente ora)»,
// selected, with the line under it; the form sent back for another value
// leaves it as it is (never «Nessun vincolo» by itself); the boxes of the
// reset take it away, with its DNS, to the default.
func TestSettingsBindAbsent(t *testing.T) {
	environ := map[string]string{"DOWNLOADER": "embedded", "DOWNLOAD_DIR": "/dl"}
	e, saved := bindEnv(t, environ, map[string]string{"TORRENT_BIND": "wg0", "TORRENT_DNS": "10.128.0.1"}, testInterfaces)
	page := body(e.get("/impostazioni"))
	o := selectOptions(t, page, "TORRENT_BIND")
	if last := o[len(o)-1]; last != (markupOption{"wg0", "wg0 (assente ora)", true}) {
		t.Fatalf("options = %+v, want wg0 absent and selected last", o)
	}
	mustContain(t, e.get("/impostazioni"), "Assente ora: il motore resta senza download finché non torna. Per scaricare senza, scegli «Nessun vincolo».")
	if back, ok := resetBox(t, page, "TORRENT_BIND"); !ok || back != "" {
		t.Errorf("box of the reset of the bind = %q, %v; want the default (empty)", back, ok)
	}

	form := settingsForm(t, page)
	form.Set("TORRENT_MAX_ACTIVE", "3")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	if v := saved(); len(v) != 3 || v["TORRENT_BIND"] != "wg0" || v["TORRENT_DNS"] != "10.128.0.1" || v["TORRENT_MAX_ACTIVE"] != "3" {
		t.Errorf("saved after another value = %v, want wg0 kept", v)
	}

	form = settingsForm(t, body(e.get("/impostazioni")))
	form.Add("ripristina", "TORRENT_BIND")
	form.Add("ripristina", "TORRENT_DNS")
	mustStatus(t, e.post("/impostazioni", form), http.StatusSeeOther)
	if v := saved(); len(v) != 1 || v["TORRENT_MAX_ACTIVE"] != "3" {
		t.Errorf("saved after the resets = %v, want only the queue", v)
	}
}
