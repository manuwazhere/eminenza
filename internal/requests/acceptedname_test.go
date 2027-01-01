package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// One torrent with two titles (message 500), as two indexers may list
// it: 3 seeders with the title in Italian, 230 with one that says
// no language. The accepted title is the one kept and sent, from its own
// indexer; before, the merge kept the one with the most seeders, refused,
// and the accepted release was gone.
func TestTheAcceptedTitleOfATorrentIsKept(t *testing.T) {
	const ita, eng = "Il.Nome.Della.Rosa.1986.1080p.H264.ITA.ENG.EAC3-FHC", "Il.Nome.Della.Rosa.1986.1080p.NF.WEB-DL.DDP5.1.Atmos.H264-FHC"
	one := func(ix, title string, seeders int) indexer.Release {
		return indexer.Release{Indexer: ix, Title: title, GUID: "guid-" + ix, InfoHash: handHash, Size: gibs(9), Seeders: seeders, DownloadURL: "https://" + ix + ".example/dl"}
	}
	for _, c := range []struct {
		name        string
		rels        []indexer.Release
		title, from string
		status      string
	}{
		{"one accepted", []indexer.Release{one("corallo", ita, 3), one("leet", eng, 230)}, ita, "corallo", store.FoundAccepted},
		{"all accepted", []indexer.Release{one("corallo", ita, 3), one("leet", ita+".mkv", 230)}, ita + ".mkv", "leet", store.FoundAccepted},
		{"none accepted", []indexer.Release{one("corallo", eng+".mkv", 3), one("leet", eng, 230)}, eng, "leet", store.FoundRejected},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			m := e.movieRequest(t)
			e.ix.search = func(indexer.Query) []indexer.Release { return indexer.Merge(c.rels, nil) }
			if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
				t.Fatal(err)
			}
			rows := e.remembered(t, m.ID, 0, 0)
			if len(rows) != 1 || rows[0].Title != c.title || rows[0].Indexer != c.from || rows[0].Status != c.status || rows[0].Seeders != 230 || rows[0].ReleaseID != handHash {
				t.Fatalf("saved %+v, want %s from %s, %s, with 230 seeders", rows, c.title, c.from, c.status)
			}
			grabs, err := e.st.Grabs(ctx, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if sent := c.status == store.FoundAccepted; sent != (len(grabs) == 1) || sent && (grabs[0].Title != c.title || grabs[0].Indexer != c.from) {
				t.Errorf("sent %+v, want %s from %s", grabs, c.title, c.from)
			}
		})
	}
}

// Two titles of one page and no hash (message 502): the hash read for the
// title a merge kept, refused, is of the one accepted too, and whichever of
// the two is the name of a torrent discarded, the hash is asked. The accepted
// title of a discarded torrent is not proposed again.
func TestTheHashReadIsOfEveryTitleOfAPage(t *testing.T) {
	const ita, eng = "Il.Nome.Della.Rosa.1986.1080p.H264.ITA.ENG.EAC3-FHC", "Il.Nome.Della.Rosa.1986.1080p.NF.WEB-DL.DDP5.1.Atmos.H264-FHC"
	for name, discarded := range map[string]string{"the kept title was discarded": eng, "the other title was discarded": ita} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ci := &checkingIndexer{fakeIndexer: e.ix, hashes: map[string]string{"uno": handHash}}
			e.svc.Indexer = ci
			m := e.movieRequest(t)
			if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: handHash, InfoHash: handHash, Title: discarded, Size: gibs(9), State: store.GrabReplaced}); err != nil {
				t.Fatal(err)
			}
			if err := e.st.Discard(ctx, m.ID, handHash, discarded, "bloccata"); err != nil {
				t.Fatal(err)
			}
			kept, other := noHash(integ, "uno", eng, gibs(9)), noHash(integ, "uno", ita, gibs(9))
			kept.Seeders = 230
			e.ix.search = func(indexer.Query) []indexer.Release {
				return indexer.Merge([]indexer.Release{other, kept}, nil)
			}
			if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
				t.Fatal(err)
			}
			if len(ci.checked) != 1 {
				t.Errorf("checked %q, want the page once", ci.checked)
			}
			rows := e.remembered(t, m.ID, 0, 0)
			if len(rows) != 1 || rows[0].InfoHash != handHash || rows[0].Status == store.FoundAccepted {
				t.Errorf("saved %+v, want one row with the hash discarded, not accepted", rows)
			}
			if grabs, err := e.st.Grabs(ctx, m.ID); err != nil || len(grabs) != 1 {
				t.Errorf("grabs %+v (%v), want nothing sent", grabs, err)
			}
		})
	}
}
