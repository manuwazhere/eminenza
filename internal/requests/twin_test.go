package requests

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A release found without a hash by Prowlarr and by the integrated indexer
// with the same GUID is one row, the one of Prowlarr when it has as many
// seeders (INDEXERS=both, message 496): its hash is read all the same, with
// the integrated copy the merge left out and its sealed link, and the
// release stays downloadable from Prowlarr. The link of the copy goes
// neither in the saved row nor in the log.
func TestCopyOfTheTwoSourcesMergedIsChecked(t *testing.T) {
	e := newEnv(t)
	px := noHash("Isola", "uno", handMovie, gibs(8))
	px.DownloadURL = "http://prowlarr.example/7/download?link=uno"
	in := noHash(integ, "uno", handMovie, gibs(8))
	in.DownloadURL = "sigillato:INTEGRATO"
	pxix := &fakeIndexer{search: func(indexer.Query) []indexer.Release { return []indexer.Release{px} }, statuses: []indexer.Status{{Indexer: "Isola"}}}
	ci := &checkingIndexer{fakeIndexer: e.ix, hashes: map[string]string{"uno": handHash}}
	e.ix.search = func(indexer.Query) []indexer.Release { return []indexer.Release{in} }
	e.ix.statuses = []indexer.Status{{Indexer: integ}}
	var logs bytes.Buffer
	e.svc.Indexer, e.svc.Log = &indexer.Both{Prowlarr: pxix, Embedded: ci}, slog.New(slog.NewTextHandler(&logs, nil))
	m := e.movieRequest(t)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: "adopted:" + handHash, InfoHash: handHash, Title: handMovie, Size: gibs(8), Method: MethodAdopted}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, m.ID, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ResearchItem(ctx, m.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ci.checked, []string{"uno"}) {
		t.Fatalf("checked = %q, want the integrated copy once\n%s", ci.checked, &logs)
	}
	rows := e.remembered(t, m.ID, 0, 0)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one", rows)
	}
	f := rows[0]
	if f.ReleaseID != handHash || f.InfoHash != handHash || f.Indexers != "Isola,"+integ || f.DownloadURL != px.DownloadURL {
		t.Errorf("row: id %q, hash %q, indexers %q, link %q; want the hash of the grab and the link of Prowlarr", f.ReleaseID, f.InfoHash, f.Indexers, f.DownloadURL)
	}
	out := logs.String()
	if !strings.Contains(out, `"same torrent"=true`) || !strings.Contains(out, integ) || strings.Contains(out, "INTEGRATO") {
		t.Errorf("log: want the check on the integrated indexer, without its link:\n%s", out)
	}
}
