package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The page says how the last action went, and not how one before it did: an
// upload that waits for its confirmation takes away the error of the file
// before, and «Applica» pressed twice does not say that the update has changed
// (review of message 548, 6).
func TestTheOutcomeOfTheLastAction(t *testing.T) {
	src := newCatalogSource(t, madeUp("Tracker finto", "https://finto.example/"))
	a, _ := realAdmin(t, src)
	e := newEnvWith(t, func(o *Options) { o.Indexers = a; o.Config.IndexerMode = "both"; o.Config.DataDir = a.DataDir })
	upload := func(def string) {
		t.Helper()
		mustStatus(t, e.postMultipart("/indexers/tue", nil, []byte(def)), http.StatusSeeOther)
	}
	twice := func(address, done string) {
		t.Helper()
		method, to, v := ixForm(t, openPage(t, e, address, nil), "Applica", url.Values{"azione": {"applica"}})
		for range 2 {
			mustStatus(t, e.do(method, to.RequestURI(), v, nil), http.StatusSeeOther)
		}
		pg := openPage(t, e, "/indexers", nil)
		ixHas(t, pg.body, done)
		ixLacks(t, pg.body, "è cambiato da quando è stato mostrato")
	}

	mine := strings.Replace(madeUp("Tracker mio", "https://mio.example/"), "id: finto", "id: mio", 1)
	upload(mine)
	upload("id: [rotto")
	ixHas(t, openPage(t, e, "/indexers", nil).body, "File non salvato")
	upload(strings.Replace(mine, "mio.example", "mio2.example", 1))
	ixLacks(t, openPage(t, e, "/indexers/tue/mio/aggiornamento", nil).body, "File non salvato")
	twice("/indexers/tue/mio/aggiornamento", "«mio»: definizione tua aggiornata.")

	src.set(madeUp("Tracker finto", "https://nuovo.example/"))
	ixDone(t, e, ixSend(t, e, openPage(t, e, "/indexers", nil), "Controlla ora", nil))
	twice("/indexers/1/aggiornamento", "«Tracker finto»: definizione aggiornata.")
}
