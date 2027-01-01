package integrated

import (
	"context"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// CheckHash reads the hash of a release with its integrated indexer (the
// made-up tracker on httptest); an error is only its kind: never the link
// of the release nor its key (message 485, B).
func TestCheckHashWithTheIntegratedIndexer(t *testing.T) {
	st, s := openStore(t), newSite(t)
	add(t, st, s, "finto", definition(t), nil)
	set := New(Options{Store: st, Suffix: indexer.EmbeddedSuffix})
	rels, _, err := set.Search(context.Background(), film)
	if err != nil || len(rels) != 1 {
		t.Fatalf("search: %+v %v", rels, err)
	}
	if !set.Integrated(rels[0]) {
		t.Error("a release of the set is not integrated")
	}
	h, err := set.CheckHash(context.Background(), rels[0])
	if err != nil || !strings.HasPrefix(h.V1, "0011") {
		t.Fatalf("hash = %+v, %v", h, err)
	}
	bad := rels[0]
	bad.DownloadURL = s.srv.URL + "/t/manca?passkey=SEGRETISSIMA"
	_, err = set.CheckHash(context.Background(), bad)
	if err == nil || err.Error() != "site answered 404" {
		t.Errorf("error = %v, want only its kind", err)
	}
	if err != nil && (strings.Contains(err.Error(), "SEGRETISSIMA") || strings.Contains(err.Error(), s.srv.URL)) {
		t.Errorf("the error carries the link: %v", err)
	}
}

// Both reads only the releases of the integrated indexers: never one of
// Prowlarr.
func TestBothChecksOnlyIntegratedReleases(t *testing.T) {
	st, s := openStore(t), newSite(t)
	add(t, st, s, "finto", definition(t), nil)
	b := &indexer.Both{Embedded: New(Options{Store: st, Suffix: indexer.EmbeddedSuffix})}
	px := indexer.Release{Indexer: "Tracker finto", Title: "Il Film", DownloadURL: s.srv.URL + "/t/1"}
	if b.Integrated(px) {
		t.Error("a release of Prowlarr is integrated")
	}
	hits := s.hits.Load()
	if _, err := b.CheckHash(context.Background(), px); err != indexer.ErrNotIntegrated {
		t.Errorf("err = %v", err)
	}
	if s.hits.Load() != hits {
		t.Error("a release of Prowlarr was downloaded")
	}
}
