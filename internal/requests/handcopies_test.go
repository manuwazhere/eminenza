package requests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// checkingIndexer is the fake indexer that also reads hashes, as the
// integrated ones do (indexer.HashChecker): only the releases whose
// indexer ends with " · integrato", by their GUID.
type checkingIndexer struct {
	*fakeIndexer
	mu      sync.Mutex
	hashes  map[string]string // by GUID
	fail    map[string]bool   // by GUID: CheckHash fails
	checked []string          // the GUIDs asked for, in order
	hang    bool              // CheckHash answers only when its context ends
}

func (c *checkingIndexer) Integrated(r indexer.Release) bool { return indexer.IsEmbedded(r) }

func (c *checkingIndexer) CheckHash(ctx context.Context, r indexer.Release) (indexer.Hashes, error) {
	if c.hang {
		<-ctx.Done()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checked = append(c.checked, r.GUID)
	if !c.Integrated(r) {
		return indexer.Hashes{}, indexer.ErrNotIntegrated
	}
	if c.hang {
		return indexer.Hashes{}, errors.New("timeout")
	}
	if c.fail[r.GUID] {
		return indexer.Hashes{}, errors.New("site answered 500")
	}
	return indexer.Hashes{V1: c.hashes[r.GUID]}, nil
}

const handMovie = "Il.Nome.Della.Rosa.1986.ITA.1080p.WEB-DL.x264-MANO"

var handHash = strings.Repeat("ab", 20)

// handEnv is a film whose torrent was added by hand (adopted, downloading),
// searched again with the releases of found: the search reads the hashes
// with the checking indexer. The log is returned.
func handEnv(t *testing.T, found []indexer.Release, mod func(*checkingIndexer)) (*env, *checkingIndexer, store.Request, *bytes.Buffer) {
	t.Helper()
	e := newEnv(t)
	ci := &checkingIndexer{fakeIndexer: e.ix, hashes: map[string]string{}, fail: map[string]bool{}}
	if mod != nil {
		mod(ci)
	}
	var logs bytes.Buffer
	e.svc.Indexer, e.svc.Log = ci, slog.New(slog.NewTextHandler(&logs, nil))
	m := e.movieRequest(t)
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: "adopted:" + handHash, InfoHash: handHash, Title: handMovie, Size: gibs(8), Method: MethodAdopted}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetItem(ctx, m.ID, 0, 0, store.StateSent, ""); err != nil {
		t.Fatal(err)
	}
	e.ix.search = func(indexer.Query) []indexer.Release { return slices.Clone(found) }
	if _, err := e.svc.ResearchItem(ctx, m.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	return e, ci, m, &logs
}

// noHash is a release without an info hash, of indexer ix, with its page.
func noHash(ix, guid, title string, size int64) indexer.Release {
	return indexer.Release{Indexer: ix, Title: title, GUID: guid, Size: size, Seeders: 3, DownloadURL: "https://isola.example/dl/" + guid + "?passkey=SEGRETA",
		Details: "https://isola.example/torrents/" + guid}
}

const integ = "Isola" + indexer.EmbeddedSuffix

func savedByGUID(t *testing.T, e *env, id int64) map[string]store.FoundRelease {
	t.Helper()
	out := map[string]store.FoundRelease{}
	for _, f := range e.remembered(t, id, 0, 0) {
		out[f.GUID] = f
	}
	return out
}

// A candidate (the same name and size as the torrent added by hand, no
// hash) whose .torrent has the hash of the grab is that torrent: its row,
// and the row of Prowlarr with the same page, get the hash.
func TestHandCopyConfirmedByItsTorrent(t *testing.T) {
	px := noHash("Isola", "uno", handMovie, gibs(8))
	px.GUID = "prowlarr-uno" // another GUID, the same page
	e, ci, m, _ := handEnv(t, []indexer.Release{px, noHash(integ, "uno", handMovie, gibs(8))}, func(c *checkingIndexer) { c.hashes["uno"] = handHash })
	if !slices.Equal(ci.checked, []string{"uno"}) {
		t.Fatalf("checked = %q, want the integrated row once", ci.checked)
	}
	for _, f := range e.remembered(t, m.ID, 0, 0) {
		if f.InfoHash != handHash || f.ReleaseID != handHash {
			t.Errorf("row %s of %s: hash %q, ID %q, want the hash of the grab", f.GUID, f.Indexers, f.InfoHash, f.ReleaseID)
		}
	}
}

// Another hash: a row of its own, with its own hash.
func TestHandCandidateWithAnotherHash(t *testing.T) {
	other := strings.Repeat("cd", 20)
	e, _, m, _ := handEnv(t, []indexer.Release{noHash(integ, "uno", handMovie, gibs(8))}, func(c *checkingIndexer) { c.hashes["uno"] = other })
	if f := savedByGUID(t, e, m.ID)["uno"]; f.InfoHash != other || f.ReleaseID != other {
		t.Errorf("row = %+v, want its own hash", f)
	}
}

// At most three candidates are downloaded in a search, one at a time; a
// release that is not a candidate (another name, another size, a hash
// already) never is.
func TestAtMostThreeCandidates(t *testing.T) {
	var found []indexer.Release
	for i := range 5 {
		found = append(found, noHash(integ, fmt.Sprint("c", i), handMovie, gibs(8)))
	}
	withHash := noHash(integ, "conhash", handMovie, gibs(8))
	withHash.InfoHash = strings.Repeat("ef", 20)
	found = append(found, noHash(integ, "altro", "Il.Nome.Della.Rosa.1986.ITA.2160p", gibs(8)), noHash(integ, "grande", handMovie, gibs(12)), withHash)
	e, ci, m, logs := handEnv(t, found, func(c *checkingIndexer) {
		for i := range 5 {
			c.hashes[fmt.Sprint("c", i)] = strings.Repeat(fmt.Sprint(i), 40)
		}
	})
	if !slices.Equal(ci.checked, []string{"c0", "c1", "c2"}) {
		t.Errorf("checked = %q, want the first three candidates", ci.checked)
	}
	saved := savedByGUID(t, e, m.ID)
	for i := range 5 {
		if got := saved[fmt.Sprint("c", i)].InfoHash; (i < 3) != (got != "") {
			t.Errorf("c%d: hash %q", i, got)
		}
	}
	if !strings.Contains(logs.String(), "too many for one search") {
		t.Errorf("the candidates left are not logged:\n%s", logs)
	}
}

// A row only of Prowlarr is never downloaded: it stays without a hash.
func TestProwlarrOnlyCandidateIsNotDownloaded(t *testing.T) {
	e, ci, m, logs := handEnv(t, []indexer.Release{noHash("Isola", "uno", handMovie, gibs(8))}, nil)
	if len(ci.checked) != 0 {
		t.Errorf("checked %q", ci.checked)
	}
	if f := savedByGUID(t, e, m.ID)["uno"]; f.InfoHash != "" {
		t.Errorf("row = %+v, want no hash", f)
	}
	if !strings.Contains(logs.String(), "not on an integrated indexer") {
		t.Errorf("not logged:\n%s", logs)
	}
}

// An error leaves the row without a hash, logs one line with no link and
// no key; the next search tries again. A hash saved by a search is not read
// again by the next one.
func TestCandidateErrorAndSavedHash(t *testing.T) {
	e, ci, m, logs := handEnv(t, []indexer.Release{noHash(integ, "uno", handMovie, gibs(8)), noHash(integ, "due", handMovie, gibs(8))},
		func(c *checkingIndexer) { c.fail["uno"], c.hashes["due"] = true, handHash })
	saved := savedByGUID(t, e, m.ID)
	if saved["uno"].InfoHash != "" || saved["due"].InfoHash != handHash {
		t.Fatalf("rows = %+v", saved)
	}
	if out := logs.String(); !strings.Contains(out, "copy of a torrent of the item not checked") || strings.Contains(out, "SEGRETA") || strings.Contains(out, "isola.example") {
		t.Errorf("log:\n%s", out)
	}
	ci.checked, ci.fail = nil, map[string]bool{}
	ci.hashes["uno"] = handHash
	if _, err := e.svc.ResearchItem(ctx, m.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ci.checked, []string{"uno"}) {
		t.Errorf("checked again = %q, want only the one that failed", ci.checked)
	}
	// Now the same torrent: one release with the hash of the grab.
	for _, f := range e.remembered(t, m.ID, 0, 0) {
		if f.InfoHash != handHash {
			t.Errorf("row after the second search = %+v", f)
		}
	}
}

// Once the hash is given, the row of Prowlarr and the one of the integrated
// indexer with the same page are one row (message 488): both indexers, the
// most seeders and the most leechers, each from its own source.
func TestHandCopiesOfTheTwoSourcesAreOneRow(t *testing.T) {
	n := func(v int) *int { return &v }
	px := noHash("Isola", "uno", handMovie, gibs(8))
	px.GUID, px.Seeders, px.Leechers = "prowlarr-uno", 3, n(7)
	in := noHash(integ, "uno", handMovie, gibs(8))
	in.Seeders, in.Leechers = 9, n(2)
	e, _, m, _ := handEnv(t, []indexer.Release{px, in}, func(c *checkingIndexer) { c.hashes["uno"] = handHash })
	rows := e.remembered(t, m.ID, 0, 0)
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one", rows)
	}
	f := rows[0]
	if f.ReleaseID != handHash || f.Indexers != integ+",Isola" || f.Seeders != 9 || f.Leechers == nil || *f.Leechers != 7 {
		t.Errorf("row: id %q, indexers %q, seeders %d, leechers %v; want the hash, both indexers, 9 and 7", f.ReleaseID, f.Indexers, f.Seeders, f.Leechers)
	}
}

// Two rows with one id: ReplaceFound keeps the first, and the search says
// how many it lost (message 488).
func TestSameIDsAreCounted(t *testing.T) {
	rows := []store.FoundRelease{{ReleaseID: "a"}, {ReleaseID: "b"}, {ReleaseID: "a"}, {ReleaseID: "a"}}
	if n := sameIDs(rows); n != 2 {
		t.Errorf("sameIDs = %d, want 2", n)
	}
}
