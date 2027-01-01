package web

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/indexer"
)

// brokenCatalog is a fakeAdmin whose catalog can stop being readable.
type brokenCatalog struct {
	*fakeAdmin
	err error
}

func (b *brokenCatalog) Catalog() ([]catalog.Item, error) {
	if b.err != nil {
		return nil, b.err
	}
	return b.fakeAdmin.Catalog()
}

var (
	inplaceRe = regexp.MustCompile(`<(\w+)[^>]* hx-boost="true" hx-target="#(\w+)" hx-select="#(\w+)" hx-swap="outerHTML show:none" hx-push-url="true" hx-sync="#(\w+):replace"`)
	boostRe   = regexp.MustCompile(`hx-boost`)
)

// inPlace checks that what chooses what a list shows swaps only that list,
// which is in the page once, and returns the tags that do.
func inPlace(t *testing.T, page, id string) (tags []string) {
	t.Helper()
	if n := len(regexp.MustCompile(`<(section|div)[^>]* id="`+id+`"[^>]* data-inplace[=>]|<div id="`+id+`"[^>]* data-inplace>`).FindAllString(page, -1)); n != 1 {
		t.Errorf("%d parts #%s with data-inplace, want 1", n, id)
	}
	ms := inplaceRe.FindAllStringSubmatch(page, -1)
	if len(ms) != len(boostRe.FindAllString(page, -1)) {
		t.Errorf("%d boosted, %d of them in place", len(boostRe.FindAllString(page, -1)), len(ms))
	}
	for _, m := range ms {
		if m[2] != id || m[3] != id || m[4] != id {
			t.Errorf("in place into %v, want #%s", m[2:], id)
		}
		tags = append(tags, m[1])
	}
	return tags
}

// The filters and the headings of the catalog swap the catalog alone
// (message 514, 2): the answer has it, with the address of the page; without
// the script they lead to its section. When the catalog cannot be read the
// answer to one of them is an error, so that the list on the screen stays.
func TestTheCatalogIsFilteredInPlace(t *testing.T) {
	f := &brokenCatalog{fakeAdmin: &fakeAdmin{}}
	f.items = []catalog.Item{{Entry: catalog.Entry{ID: "finto", Name: "Tracker finto", Type: "public", Language: "it-IT"}, Verdict: catalog.Verdict{Tier: catalog.TierG1}}}
	e := newEnvWith(t, func(o *Options) { o.Indexers = f; o.Config.IndexerMode = "both" })
	page := body(e.get("/indexers?italiano=1&ordina=nome&verso=su"))
	if tags := strings.Join(inPlace(t, page, "catalogo"), " "); tags != "form tr" {
		t.Errorf("in place: %q, want the form of the filters and the row of the headings", tags)
	}
	ixHas(t, page, `<form method="get" action="indexers#catalogo" class="ixfilter"`, `href="indexers?ordina=nome&amp;verso=su#catalogo">Tutti</a>`,
		`href="indexers?italiano=1&amp;ordina=nome&amp;verso=giu#catalogo" data-sort="nome"`, `id="ix-filtra">Filtra</button>`, `data-inplace="ix-filtra"`)
	asked := map[string]string{"HX-Request": "true", "HX-Boosted": "true", "HX-Target": "catalogo"}
	if w := e.do(http.MethodGet, "/indexers?q=finto", nil, asked); w.Code != http.StatusOK || !strings.Contains(body(w), `id="catalogo"`) {
		t.Errorf("filtered: %d", w.Code)
	}
	f.err = errors.New("disk")
	w := e.do(http.MethodGet, "/indexers?q=finto", nil, asked)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("catalog not readable, asked by a filter: %d, want 500", w.Code)
	}
	ixHas(t, body(w), `class="notice error"`, "Il catalogo non si legge")
	if w := e.get("/indexers"); w.Code != http.StatusOK {
		t.Errorf("the page with the catalog not readable: %d, want 200", w.Code)
	}
}

// The same for the two other lists that went back to the top: «Release
// trovate», whose «Rifai la ricerca» keeps the order chosen, and «Cerca
// torrent». The forms of their rows are not in place.
func TestTheOtherListsAreSortedInPlace(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	e.copiesSearch(r)
	page := body(e.get(fmt.Sprintf("/richieste/%d/release?ordina=nome&verso=su", r.ID)))
	if tags := strings.Join(inPlace(t, page, "elenco"), " "); tags != "p form tr" {
		t.Errorf("in place in «Release trovate»: %q", tags)
	}
	ixHas(t, page, `hx-sync="#elenco:replace" hx-select-oob="#rifai">`, `<form class="rifai" id="rifai"`)

	b := newFakeBrowser(t, browseGroup{okStatus("alpha"), []indexer.Release{browseRel("alpha", "Heat 1995 ITA", 9, time.Hour, time.Now(), 2000)}})
	b.openAll()
	e = browseEnv(t, b)
	pg := openPage(t, e, "/cerca-torrent?q=heat", nil)
	last := settle(t, e, pg, pollOf(t, pg))
	if tags := strings.Join(inPlace(t, last.body, "trovati"), " "); tags != "nav tr p" {
		t.Errorf("in place in «Cerca torrent»: %q", tags)
	}
}
