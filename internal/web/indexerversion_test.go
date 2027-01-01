package web

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A definition of our own with a login on a host.
func withLogin(host, name string) string {
	return "id: privato\nname: " + name + "\ntype: private\nlanguage: it-IT\nlinks: [https://" + host + "/]\n" +
		"settings:\n  - {name: username, type: text, label: Username}\n  - {name: password, type: password, label: Password}\n" +
		"login:\n  path: entra\n  method: post\n  inputs: {uid: \"{{ .Config.username }}\", pwd: \"{{ .Config.password }}\"}\n" +
		"search:\n  paths: [{path: cerca}]\n  rows: {selector: li}\n  fields: {title: {selector: a}}\n"
}

// The credentials typed in a form go only to the hosts that form showed: a
// definition changed meanwhile gets nothing, and is shown again (review of
// message 548, 6).
func TestCredentialsGoOnlyWhereTheFormSaid(t *testing.T) {
	a, st := realAdmin(t, newCatalogSource(t, madeUp("Tracker finto", "https://finto.example/")))
	e := newEnvWith(t, func(o *Options) { o.Indexers = a; o.Config.IndexerMode = "both"; o.Config.DataDir = a.DataDir })
	p := filepath.Join(a.DataDir, integrated.LocalDir, "privato.yml")
	put := func(def string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(def), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	typed := url.Values{"set-username": {"mario"}, "set-password": {"Segreta-Di-Mario"}}

	put(withLogin("a.example", "Privato"))
	add := openPage(t, e, "/indexers/aggiungi?def=privato&origine=tue", nil)
	ixHas(t, add.body, "Le credenziali possono andare solo a questi host: a.example.")
	put(withLogin("b.example", "Privato"))
	pg := ixSend(t, e, add, "Prova e aggiungi", typed)
	ixHas(t, pg.body, "«privato» non aggiunto: la definizione è cambiata da quando hai aperto la pagina", "Le credenziali possono andare solo a questi host: b.example.")
	if _, running := e.srv.ixNotices(); running {
		t.Error("the test search started with a definition nobody saw")
	}

	// The settings of an indexer, whose definition is updated meanwhile.
	old, nw := []byte(withLogin("a.example", "Privato")), []byte(withLogin("b.example", "Privato"))
	ix, err := st.AddIndexer(context.Background(), store.Indexer{DefID: "privato", Origin: "catalog", Schema: 11, DefSHA: catalog.BlobSHA(old), DefYAML: old, Name: "Privato", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	list := openPage(t, e, "/indexers", nil)
	ask := openPage(t, e, list.resolve(t, "indexers/2/elimina", nil).RequestURI(), nil)
	if err := st.ReplaceIndexerDefinition(context.Background(), ix, catalog.BlobSHA(old), catalog.BlobSHA(nw), nw, "Privato", ""); err != nil {
		t.Fatal(err)
	}
	pg = ixSend(t, e, list, "Salva le impostazioni di Privato", typed)
	ixHas(t, pg.body, "«Privato»: impostazioni non salvate: la definizione è cambiata")
	if row, _ := st.FindIndexer(context.Background(), "privato"); strings.Contains(row.Settings["username"], "mario") {
		t.Errorf("saved in another definition: %+v", row.Settings)
	}
	pg = ixSend(t, e, ask, "Elimina", nil)
	ixHas(t, pg.body, "«Privato» non eliminato: l&#39;indexer è cambiato da quando hai aperto la pagina.")
	if _, err := st.FindIndexer(context.Background(), "privato"); err != nil {
		t.Errorf("deleted from a page of before: %v", err)
	}
	// From the page of now both work.
	pg = ixSend(t, e, pg, "Salva le impostazioni di Privato", typed)
	ixHas(t, pg.body, "impostazioni della definizione salvate")
	pg = ixSend(t, e, openPage(t, e, "/indexers/2/elimina", nil), "Elimina", nil)
	if _, err := st.FindIndexer(context.Background(), "privato"); err == nil {
		t.Errorf("not deleted:\n%s", pg.body)
	}
}
