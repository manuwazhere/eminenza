package web

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The row of MAX_BITRATE, after «Qualità massima»: the page as it comes is
// saved with nothing written, a value is taken at once, the box puts it back.
func TestSettingsMaxBitrate(t *testing.T) {
	cfg := engineConfig(t)
	e, _, st := settingsEnv(t, cfg, nil, nil)
	page := body(e.get("/impostazioni"))
	field := regexp.MustCompile(`name="MAX_BITRATE" type="text" inputmode="decimal" value="([^"]*)"`).FindStringSubmatch(page)
	if field == nil || field[1] != "12" {
		t.Fatalf("field = %v", field)
	}
	for _, want := range []string{"Bitrate massimo preferito", `<span class="unit">Mbit/s</span>`, "per un 1080p in H.264; il resto si calcola da qui", "H.265 e AV1", "film di 2 ore",
		`data-default="12"`, "Con questo valore il limite diventa", "la metà. Per una serie conta la durata della puntata."} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if a, b, c := strings.Index(page, `name="MAX_RESOLUTION_TV"`), strings.Index(page, `name="MAX_BITRATE"`), strings.Index(page, `name="AUTO_UPGRADE"`); a > b || b > c {
		t.Error("the row is not after «Qualità massima»")
	}
	mustStatus(t, e.post("/impostazioni", url.Values{"MAX_BITRATE": {field[1]}}), http.StatusSeeOther)
	if v := settingsSaved(t, st); len(v) != 0 {
		t.Errorf("the page as it came wrote %v", v)
	}
	w := e.post("/impostazioni", url.Values{"MAX_BITRATE": {"24"}})
	mustStatus(t, w, http.StatusSeeOther)
	mustContain(t, e.get(afterRedirect(t, w)), "applicato subito: bitrate massimo preferito", "75,0", "62,9 GiB", `name="ripristina" value="MAX_BITRATE"`)
	if v := settingsSaved(t, st); v["MAX_BITRATE"] != "24" {
		t.Errorf("saved %v", v)
	}
	w = e.post("/impostazioni", url.Values{"MAX_BITRATE": {"900"}})
	mustStatus(t, w, http.StatusUnprocessableEntity)
	mustContain(t, w, "da 1 a 200", `value="900"`)
	mustStatus(t, e.post("/impostazioni", url.Values{"MAX_BITRATE": {"12"}, "ripristina": {"MAX_BITRATE"}}), http.StatusSeeOther)
	if v := settingsSaved(t, st); len(v) != 0 {
		t.Errorf("after the box %v", v)
	}
}

// settings.js reads the attributes the page writes, and has no limit of its own.
func TestSettingsScriptReadsTheRatesOfThePage(t *testing.T) {
	src, err := os.ReadFile("static/settings.js")
	if err != nil {
		t.Fatal(err)
	}
	e, _, _ := settingsEnv(t, engineConfig(t), nil, nil)
	page := body(e.get("/impostazioni"))
	for attr, read := range map[string]string{"data-factor": "dataset.factor", "data-fixed": "dataset.fixed", "data-gib": "dataset.gib", "data-default": "dataset.default",
		"data-exact": "dataset.exact"} {
		if !strings.Contains(page, attr+`="`) || !strings.Contains(string(src), read) {
			t.Errorf("%s is not in both", attr)
		}
	}
	if regexp.MustCompile(`0\.65|0\.838|2\.386|3\.125`).Match(src) {
		t.Error("settings.js has a number of the profile")
	}
}
