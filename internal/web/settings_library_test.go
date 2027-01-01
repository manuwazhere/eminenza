package web

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/config"
)

// The «Libreria» section of the Settings page: the three settings of the
// automatic upgrades, shown with their words, sent as the browser sends them
// (the values of the markup and what is typed), saved for the next start,
// and refused when serve would refuse them.
func TestSettingsLibrarySection(t *testing.T) {
	cfg := engineConfig(t)
	cfg.AutoUpgradeMinFree, cfg.AutoUpgradeInterval = 20, 168 // what Load gives with nothing in the environment
	e, _, st := settingsEnv(t, cfg, nil, nil)
	page := body(e.get("/impostazioni"))
	for _, want := range []string{
		`<h2 id="h-Libreria">Libreria</h2>`,
		`<label for="f-AUTO_UPGRADE">Sostituzioni automatiche</label><code class="setkey">AUTO_UPGRADE</code>`,
		`<option value="off" selected>Spente (predefinito)</option>`,
		`<option value="on">Accese</option>`,
		`<label for="f-AUTO_UPGRADE_MIN_FREE_GB">Spazio minimo per le sostituzioni automatiche</label>`,
		`<label for="f-AUTO_UPGRADE_INTERVAL_HOURS">Ogni quante ore ricercare le voci sotto 1080p</label>`,
		`id="f-AUTO_UPGRADE_MIN_FREE_GB" name="AUTO_UPGRADE_MIN_FREE_GB" type="text" inputmode="numeric" value="20"`,
		`id="f-AUTO_UPGRADE_INTERVAL_HOURS" name="AUTO_UPGRADE_INTERVAL_HOURS" type="text" inputmode="numeric" value="168"`,
		`<span class="unit">GiB</span>`, `<span class="unit">ore</span>`,
	} {
		if !strings.Contains(page, want) && !strings.Contains(page, html.EscapeString(want)) {
			t.Errorf("page lacks %q", want)
		}
	}
	// All three apply from the next start, and the section comes last.
	for _, k := range []string{"AUTO_UPGRADE", "AUTO_UPGRADE_MIN_FREE_GB", "AUTO_UPGRADE_INTERVAL_HOURS"} {
		if !regexp.MustCompile(`name="` + k + `"[^>]*>(?s:.*?)<span class="tag restart">al riavvio</span>`).MatchString(page) {
			t.Errorf("%s is not marked «al riavvio»", k)
		}
	}
	if strings.Index(page, `id="h-Libreria"`) < strings.Index(page, `id="h-Rete"`) {
		t.Error("the Libreria section is not after Rete")
	}

	// What the browser sends: the option chosen and the numbers typed.
	form := url.Values{"AUTO_UPGRADE": {"on"}, "AUTO_UPGRADE_MIN_FREE_GB": {"0"}, "AUTO_UPGRADE_INTERVAL_HOURS": {"48"}}
	w := e.post("/impostazioni", form)
	mustStatus(t, w, http.StatusSeeOther)
	mustContain(t, e.get(afterRedirect(t, w)), "Salvato; dal prossimo avvio:", "sostituzioni automatiche")
	v := settingsSaved(t, st)
	if v["AUTO_UPGRADE"] != "on" || v["AUTO_UPGRADE_MIN_FREE_GB"] != "0" || v["AUTO_UPGRADE_INTERVAL_HOURS"] != "48" || len(v) != 3 {
		t.Errorf("saved = %v", v)
	}
	again := body(e.get("/impostazioni"))
	for _, want := range []string{`<option value="on" selected>Accese</option>`, `name="AUTO_UPGRADE_INTERVAL_HOURS" type="text" inputmode="numeric" value="48"`} {
		if !strings.Contains(again, want) {
			t.Errorf("page after the save lacks %q", want)
		}
	}
}

// A value of the library serve would refuse saves nothing: the page marks
// the field with its sentence.
func TestSettingsLibraryRefused(t *testing.T) {
	cfg := engineConfig(t)
	cfg.AutoUpgradeMinFree, cfg.AutoUpgradeInterval = 20, 168
	e, _, st := settingsEnv(t, cfg, nil, nil)
	w := e.post("/impostazioni", url.Values{"AUTO_UPGRADE": {"true"}, "AUTO_UPGRADE_MIN_FREE_GB": {"-5"}, "AUTO_UPGRADE_INTERVAL_HOURS": {"12"}})
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, "Una delle due scelte.", "Un numero intero di GiB, da 0 (nessuna guardia) in su.", "Un numero intero di ore, da 24 in su.", "Niente è stato salvato")
	if v := settingsSaved(t, st); len(v) != 0 {
		t.Errorf("saved = %v, want nothing", v)
	}
}

// With qBittorrent the page says which settings are for the embedded engine
// (speed, seeding, queue and network) and not the library ones.
func TestSettingsNoticeWithQBittorrent(t *testing.T) {
	cfg := engineConfig(t)
	_, st := openEngine(t, cfg)
	e := newEnvWith(t, func(o *Options) {
		cfg.AllowedHosts = o.Config.AllowedHosts
		cfg.Downloader = config.DownloaderQBittorrent
		o.Config = cfg
		o.Settings = app.NewSettings(cfg, st, nil)
	})
	mustContain(t, e.get("/impostazioni"), "Velocità, semina, coda e rete servono al motore integrato: con <code>DOWNLOADER=qbittorrent</code> si salvano ma non hanno effetto.")
}
