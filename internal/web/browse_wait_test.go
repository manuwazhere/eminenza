package web

import (
	"io/fs"
	"strings"
	"testing"
)

// Message 610, 4: the form of «Scarica» says the indexer its file is asked
// of, of a release alone and of each copy, and the script writes that name
// after 3 seconds, with no count.
func TestTheWaitOfScaricaNamesTheIndexer(t *testing.T) {
	rels := landmanRels()
	copyOf := rels[1]
	copyOf.Indexer, copyOf.InfoHash, copyOf.GUID = "LagoTorrents", "", "https://lime.example/1"
	b := newFakeBrowser(t, browseGroup{okStatus("a"), append(rels, copyOf)})
	pg := dlSearchPage(t, getEnv(t, b, &addClient{fakeDownloads: &fakeDownloads{}}), b)
	alone := scaricaForms(t, browseRowOf(t, pg.body, landmanMD))
	if len(alone) != 1 || !strings.Contains(alone[0].tag, ` data-indexer="MagnetoDue"`) {
		t.Errorf("the release alone: %+v", alone)
	}
	both := scaricaForms(t, browseRowOf(t, pg.body, landmanTPB))
	seen := map[string]int{}
	for _, f := range both {
		for _, ix := range []string{"The Pirate Bay", "LagoTorrents"} {
			if strings.Contains(f.tag, ` data-indexer="`+ix+`"`) {
				seen[ix]++
			}
		}
	}
	if len(both) != 3 || seen["The Pirate Bay"]+seen["LagoTorrents"] != 3 || seen["The Pirate Bay"] == 0 || seen["LagoTorrents"] == 0 {
		t.Errorf("the two copies and their row: %d forms, %v", len(both), seen)
	}
	js, err := fs.ReadFile(assets, "static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`f.matches("form.scarica, form.usa")`, `"Chiedo il file" + (from ? " a " + from : "") + "…"`, "}, 3000);"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js has no %q", want)
		}
	}
}
