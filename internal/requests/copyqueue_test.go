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
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// copyIndexer reads the hashes of the copies in the background: each
// CheckHash waits for gate (when set) or the end of its context. The
// indexers named «Lento» go through the solver.
type copyIndexer struct {
	*fakeIndexer
	hashes map[string]string // by GUID; one not there fails
	gate   chan struct{}
	asking chan string // each GUID as it is asked, when set

	mu      sync.Mutex
	asked   []string
	limits  []time.Duration
	running int
	most    int
}

func (c *copyIndexer) Integrated(r indexer.Release) bool { return indexer.IsEmbedded(r) }
func (c *copyIndexer) UsesSolver(_ context.Context, r indexer.Release) bool {
	return strings.HasPrefix(r.Indexer, "Lento")
}

func (c *copyIndexer) CheckHash(ctx context.Context, r indexer.Release) (indexer.Hashes, error) {
	c.mu.Lock()
	c.asked = append(c.asked, r.GUID)
	if d, ok := ctx.Deadline(); ok {
		c.limits = append(c.limits, time.Until(d).Round(time.Second))
	}
	c.running++
	c.most = max(c.most, c.running)
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.running--; c.mu.Unlock() }()
	if c.asking != nil {
		c.asking <- r.GUID
	}
	if c.gate != nil {
		select {
		case <-c.gate:
		case <-ctx.Done():
			return indexer.Hashes{}, ctx.Err()
		}
	}
	if h := c.hashes[r.GUID]; h != "" {
		return indexer.Hashes{V1: h}, nil
	}
	return indexer.Hashes{}, errors.New("site answered 500")
}

func (c *copyIndexer) guids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked)
}

const (
	slowIx    = "Lento" + indexer.EmbeddedSuffix
	copyNameA = "Il Nome Della Rosa 1986 ITA ENG 1080p x264-GRP"
	copyNameB = "Il.Nome.Della.Rosa.Edizione.Bella.1986.ITA.1080p.x264 GRP.mkv"
)

var copyHash = strings.Repeat("cd", 20)

// copyPair is one torrent on one site with two names and no hash.
func copyPair() []indexer.Release {
	return []indexer.Release{noHash(integ, "a", copyNameA, gibs(5)), noHash(integ, "b", copyNameB, gibs(5))}
}

// queueEnv is a film with a torrent added by hand, of another size, whose
// search finds found; the queue is there and does not run yet.
func queueEnv(t *testing.T, found []indexer.Release, mod func(*copyIndexer)) (*env, *copyIndexer, store.Request, *bytes.Buffer) {
	t.Helper()
	e, _, m, _ := handEnv(t, nil, nil)
	ci := &copyIndexer{fakeIndexer: e.ix, hashes: map[string]string{"a": copyHash, "b": copyHash}}
	if mod != nil {
		mod(ci)
	}
	logs := &bytes.Buffer{}
	e.svc.Indexer, e.svc.Copies, e.svc.Log = ci, NewCopyQueue(), slog.New(slog.NewTextHandler(logs, nil))
	e.ix.search = func(indexer.Query) []indexer.Release { return slices.Clone(found) }
	copySearch(t, e, m.ID)
	return e, ci, m, logs
}

func copySearch(t *testing.T, e *env, id int64) {
	t.Helper()
	if _, err := e.svc.ResearchItem(ctx, id, 0, 0); err != nil {
		t.Fatal(err)
	}
}

// runCopies runs the queue until the function returned, which waits for its
// end, or the end of the test.
func runCopies(t *testing.T, e *env) (stop func()) {
	t.Helper()
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); e.svc.RunCopies(rctx) }()
	stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the queue does not stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

// settled waits until nothing is left to compare for the item.
func settled(t *testing.T, e *env, id int64) CopyCheck {
	t.Helper()
	for range 1000 {
		if c := e.svc.CopyCheck(id, 0, 0); !c.Working {
			return c
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the copies are still being compared")
	return CopyCheck{}
}

func nextAsked(t *testing.T, ci *copyIndexer) string {
	t.Helper()
	select {
	case g := <-ci.asking:
		return g
	case <-time.After(5 * time.Second):
		t.Fatal("nothing asked")
		return ""
	}
}

// Two names of one torrent, of the same size, resolution, codec and group:
// the fast site is asked first, with 30 s, then the one through the solver,
// with 60, one at a time; the hash goes in the rows, whose IDs stay; the
// log has no address. A release of another group, and one with another size,
// are not asked.
func TestCopiesAreComparedInTheBackground(t *testing.T) {
	e, ci, m, logs := queueEnv(t, []indexer.Release{
		noHash(slowIx, "lento", copyNameA, gibs(5)), noHash(integ, "svelto", copyNameB, gibs(5)),
		noHash(integ, "altro", "Il Nome Della Rosa 1986 ITA 1080p x264-DIVERSO", gibs(5)), noHash(integ, "grande", copyNameA, gibs(7)),
	}, func(c *copyIndexer) { c.hashes["lento"], c.hashes["svelto"] = copyHash, strings.ToUpper(copyHash) })
	if c := e.svc.CopyCheck(m.ID, 0, 0); c != (CopyCheck{Working: true, Total: 2}) {
		t.Fatalf("before it runs: %+v", c)
	}
	stop := runCopies(t, e)
	if c := settled(t, e, m.ID); c.Joined != 1 {
		t.Errorf("joined %+v, want 1", c)
	}
	stop()
	if got := ci.guids(); !slices.Equal(got, []string{"svelto", "lento"}) || ci.most != 1 {
		t.Errorf("asked %q, %d together", got, ci.most)
	}
	if !slices.Equal(ci.limits, []time.Duration{30 * time.Second, 60 * time.Second}) {
		t.Errorf("limits %v", ci.limits)
	}
	rows := savedByGUID(t, e, m.ID)
	for _, g := range []string{"svelto", "lento"} {
		if f := rows[g]; f.InfoHash != copyHash || f.ReleaseID != "guid:"+g {
			t.Errorf("row %s: hash %q, ID %q", g, f.InfoHash, f.ReleaseID)
		}
	}
	if rows["altro"].InfoHash+rows["grande"].InfoHash != "" {
		t.Error("a release that is no copy has a hash")
	}
	if l := logs.String(); strings.Count(l, "hash of a copy read") != 2 || strings.Count(l, "copies compared") != 1 || strings.Contains(l, "http") || strings.Contains(l, "SEGRETA") {
		t.Errorf("log:\n%s", l)
	}
	// The next search takes the hash of the page: nothing left to ask.
	copySearch(t, e, m.ID)
	if c := e.svc.CopyCheck(m.ID, 0, 0); c.Working || savedByGUID(t, e, m.ID)["lento"].InfoHash != copyHash {
		t.Errorf("after the next search: %+v", c)
	}
}

// While a search runs on the indexers the queue asks nothing.
func TestTheSearchComesBeforeTheCopies(t *testing.T) {
	e, ci, m, _ := queueEnv(t, copyPair(), nil)
	end := e.svc.Copies.searching()
	runCopies(t, e)
	time.Sleep(50 * time.Millisecond)
	if got := ci.guids(); len(got) != 0 {
		t.Fatalf("asked %q during a search", got)
	}
	end()
	if settled(t, e, m.ID); len(ci.guids()) != 2 {
		t.Errorf("asked %q after it", ci.guids())
	}
}

// A new search of the item stops the work of the one before, whose answer is
// not written, and starts its own; the end of the service does not wait for
// the site.
func TestANewSearchStopsTheWorkOfTheOneBefore(t *testing.T) {
	e, ci, m, logs := queueEnv(t, copyPair(), func(c *copyIndexer) { c.gate, c.asking = make(chan struct{}), make(chan string) })
	stop := runCopies(t, e)
	first := nextAsked(t, ci)
	copySearch(t, e, m.ID)
	if again := nextAsked(t, ci); again != first {
		t.Errorf("asked %q after the new search, want %q again", again, first)
	}
	if rows := savedByGUID(t, e, m.ID); rows["a"].InfoHash+rows["b"].InfoHash != "" {
		t.Error("the work that was stopped has written a hash")
	}
	began := time.Now()
	if stop(); time.Since(began) > time.Second {
		t.Errorf("stopped in %s", time.Since(began))
	}
	if n := strings.Count(logs.String(), "outcome=stopped"); n != 2 {
		t.Errorf("%d works stopped in the log, want 2:\n%s", n, logs)
	}
}

// A list saved while the site answers is not written over.
func TestTheHashOfAnotherListIsNotWritten(t *testing.T) {
	e, ci, m, logs := queueEnv(t, copyPair(), func(c *copyIndexer) { c.gate, c.asking = make(chan struct{}), make(chan string, 2) })
	stop := runCopies(t, e)
	nextAsked(t, ci)
	e.st.SetClock(func() time.Time { return time.Now().Add(time.Minute) })
	if err := e.st.ReplaceFound(ctx, m.ID, 0, 0, e.remembered(t, m.ID, 0, 0)); err != nil {
		t.Fatal(err)
	}
	close(ci.gate)
	settled(t, e, m.ID)
	stop()
	for g, f := range savedByGUID(t, e, m.ID) {
		if f.InfoHash != "" {
			t.Errorf("row %s has the hash of the list before", g)
		}
	}
	if len(ci.guids()) != 1 || !strings.Contains(logs.String(), "the saved search is another one") {
		t.Errorf("asked %q:\n%s", ci.guids(), logs)
	}
}

// Two failures in a row of a site and it is asked no more in that search;
// the others go on.
func TestASiteThatFailsTwiceIsLeft(t *testing.T) {
	var rels []indexer.Release
	for i := range 4 {
		rels = append(rels, noHash("Rotto"+indexer.EmbeddedSuffix, fmt.Sprintf("rotto%d", i), copyNameA, gibs(float64(2+2*i))), noHash(integ, fmt.Sprintf("buono%d", i), copyNameB, gibs(float64(2+2*i))))
	}
	e, ci, m, _ := queueEnv(t, rels, func(c *copyIndexer) {
		for i := range 4 {
			c.hashes[fmt.Sprintf("buono%d", i)] = strings.Repeat(fmt.Sprintf("e%d", i), 20)
		}
	})
	runCopies(t, e)
	settled(t, e, m.ID)
	broken := 0
	for _, g := range ci.guids() {
		if strings.HasPrefix(g, "rotto") {
			broken++
		}
	}
	if broken != maxSiteFailures || len(ci.guids()) != maxSiteFailures+4 {
		t.Errorf("asked %q", ci.guids())
	}
}

// No more than MaxCopyChecks for one search.
func TestTheCopiesOfOneSearchHaveACap(t *testing.T) {
	var rels []indexer.Release
	for i := range MaxCopyChecks/2 + 2 {
		size := gibs(4) + int64(i)*200<<20
		rels = append(rels, noHash(integ, fmt.Sprintf("a%d", i), copyNameA, size), noHash(integ, fmt.Sprintf("b%d", i), copyNameB, size))
	}
	e, ci, m, logs := queueEnv(t, rels, func(c *copyIndexer) {
		for i, r := range rels {
			c.hashes[r.GUID] = fmt.Sprintf("%040x", i+1)
		}
	})
	stop := runCopies(t, e)
	settled(t, e, m.ID)
	stop()
	if n := len(ci.guids()); n != MaxCopyChecks || !strings.Contains(logs.String(), "left=4") {
		t.Errorf("%d asked:\n%s", n, logs)
	}
}

// A copy with another name of a blocked torrent, told by the hash read here:
// the next search does not take it (as the twin of a blocked one, told by
// its name and size).
func TestTheTwinOfABlockedOneByTheHashReadHere(t *testing.T) {
	e, _, m, _ := queueEnv(t, copyPair(), nil)
	runCopies(t, e)
	settled(t, e, m.ID)
	// «a» was sent and blocked: its grab knows the hash, the discard its page.
	if _, err := e.st.AddGrab(ctx, store.Grab{RequestID: m.ID, ReleaseID: "guid:a", InfoHash: copyHash, Title: copyNameA, Size: gibs(5), State: store.GrabReplaced}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Discard(ctx, m.ID, "guid:a", copyNameA, blockedReason); err != nil {
		t.Fatal(err)
	}
	copySearch(t, e, m.ID)
	for g, f := range savedByGUID(t, e, m.ID) {
		if f.Status == store.FoundAccepted {
			t.Errorf("%s is proposed again: %+v", g, f)
		}
	}
}

// The last word of a name is its group only when it is not a tag.
func TestGroupWord(t *testing.T) {
	for title, want := range map[string]string{
		"Film 2025 iTA ENG 1080p WEB H265 DiClonius":          "diclonius",
		"Film.2025.1080p.NF.WEB-DL.DDP5.1.H.264 FHC_CREW.mkv": "fhc",
		"Film 2025 iTA ENG WEBDL 1080p x264 CYBER m":          "cyber",
		"Film.2025.1080p.H264-MONCrew":                        "moncrew",
		"Film (2025) 1080p H264 iTA EnG AC3 Sub iTA EnG":      "",
		"Film.2025.ITA.1080p.x265.mkv":                        "",
		"Film ITA 2025":                                       "",
		"Film 2025 2160p":                                     "",
		"Film 2025 ITA DDP5.1":                                "",
		"Film 2025 ITA ENG 1080p x264 Dr4gon [Multisubs]":     "",
	} {
		if got := groupWord(title); got != want {
			t.Errorf("groupWord(%q) = %q, want %q", title, got, want)
		}
	}
}

// Message 622: a saved search with four cases, with
// real names, sizes and hashes. Two torrents were on more than one row,
// under names that do not end with their group: one row each after the
// comparison. The other two cases are torrents apart, and stay so.
func TestTheSavedCopiesWhoseNameDoesNotEndWithTheGroup(t *testing.T) {
	const (
		bone = "427d29eb8f9e94fca65349271a37f42548260532"
		tnt  = "07711906f91c093da4b33659ca86e236cb6c913e"
		paso = "b221623fc7bbf8d232d24840cbc94802db9979f7"
		tkb  = "f1c249e632f841de186820a0f1988cb23d2de797"
		yify = "10971e23782efb0afd17226463bf931a7415428f"
		hd4  = "6ede3c2a7043b77153c0a5c14876a53b3d348b6d"
	)
	list := []struct {
		title      string
		size       int64
		saved, has string // the hash in the saved row, and the real one
	}{
		{"Il Buono Il Brutto Il Cattivo (1966 ITA/ENG) [1080p x265] [Paso77]", 10415295692, "", paso},
		{"Il Buono Il Brutto Il Cattivo 1966 ITA ENG 1080p x265 Paso77", 10458245365, paso, paso},
		{"The Good the Bad and the Ugly 1966 EXTENDED REMASTERED 1080p (DUAL) BluRay HEVC x265 5 1 BONE", 3167538380, "", bone},
		{"The Good the Bad and the Ugly 1966 EXTENDED REMASTERED 1080p (DUAL) BluRay HEVC", 3163837243, bone, bone},
		{"The Good the Bad and the Ugly 1966 EXTENDED REMASTERED 1080p (DUAL) BluRay HEVC x265 5.1 BONE", 3113851289, "", bone},
		{"The Good, the Bad and the Ugly 1966 Extended 1080p DTS multi [mk", 10416941777, tkb, tkb},
		{"Il buono il brutto il cattivo The Good the Bad and the Ugly 1966 BDrip 720p H264 Ita Ac3 Eng AC3 5.1 Sub Ita Eng Rus Spaghetti Western Fratposa TNT-Village", 5153960755, "", tnt},
		{"Il buono il brutto il cattivo The Good the Bad and the Ugly (1966) [BDrip 720p H264 Ita Ac3 Eng Ac3 5 1 Sub Ita Eng Rus] Spaghetti Western Fratposa [ ]", 5111011082, "", tnt},
		{"Il buono, il brutto, il cattivo. (1966) 720p BrRip x264 YIFY", 1288490188, "", yify},
		{"Il buono il brutto il cattivo (1966) 720p BrRip x264 YIFY", 1288490188, "", yify},
		{"Il buono, il brutto, il cattivo. (1966) 720p BrRip x264 -YIFY", 1292532284, yify, yify},
		{"Il Buono Il Brutto Il Cattivo 1966 SD H265 AAC ITA HD4ME", 1299227607, hd4, hd4},
		{"Il buono il brutto il cattivo 1966 Edizione Restaurata", 5111011082, tnt, tnt},
	}
	e, ci, m, _ := queueEnv(t, nil, nil)
	rels := map[string]indexer.Release{}
	var rows []store.FoundRelease
	for i, l := range list {
		r := noHash(integ, fmt.Sprintf("r%d", i), l.title, l.size)
		id := "guid:" + r.GUID
		rels[id], ci.hashes[r.GUID] = r, l.has
		rows = append(rows, store.FoundRelease{ReleaseID: id, Status: store.FoundAccepted, Title: l.title, Size: l.size, Indexer: r.Indexer, GUID: r.GUID, Details: r.Details, InfoHash: l.saved})
	}
	if err := e.st.ReplaceFound(ctx, m.ID, 0, 0, rows); err != nil {
		t.Fatal(err)
	}
	groups := func() (out []string, saved []store.FoundRelease) {
		saved, err := e.st.Found(ctx, m.ID, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range search.GroupCopies(len(saved), func(i int) string { return saved[i].Title }, func(i int) int64 { return saved[i].Size }, func(i int) string { return saved[i].InfoHash }) {
			out = append(out, fmt.Sprint(g))
		}
		return out, saved
	}
	before, saved := groups()
	if want := []string{"[0 1]", "[2 4]", "[3]", "[5]", "[6]", "[7]", "[8 9 10]", "[11]", "[12]"}; !slices.Equal(before, want) {
		t.Fatalf("rows before: %v, want %v", before, want)
	}
	j := newCopyJob(saved, rels, nil, ci)
	if j == nil {
		t.Fatal("nothing to ask")
	}
	j.item, j.log = copyItem{m.ID, 0, 0}, e.svc.log()
	e.svc.Copies.put(j.item, j)
	runCopies(t, e)
	if c := settled(t, e, m.ID); c.Joined != 3 || len(ci.guids()) != 3 {
		t.Errorf("asked %v, joined %d, want 3 and 3", ci.guids(), c.Joined)
	}
	after, _ := groups()
	if want := []string{"[0 1]", "[2 3 4]", "[5]", "[6 7 12]", "[8 9 10]", "[11]"}; !slices.Equal(after, want) {
		t.Errorf("rows after: %v, want %v", after, want)
	}
}

// The address of a site before a name is not part of it for the comparison:
// only an address at the beginning, with a dash after it.
func TestTheSiteBeforeAName(t *testing.T) {
	for title, want := range map[string]string{
		"www.Unodice.example    -    Il Film 2020 x264-LoRD": "il film 2020 x264 lord",
		"[ www.Sito.it ] - Il Film 2020":                     "il film 2020",
		"www.sito.it Il Film 2020":                           "www sito it il film 2020",
		"Il Film www.sito.it - 2020":                         "il film www sito it 2020",
		"Mr.Robot - S01":                                     "mr robot s01",
	} {
		if got := nameWords(title); got != want {
			t.Errorf("%q: %q, want %q", title, got, want)
		}
	}
	// The case of 25.8 GB: the name cut in the middle of the codec.
	e, _, _, _ := queueEnv(t, nil, nil)
	total, _ := e.svc.CompareBrowsed("x", []BrowseRow{
		browsed("A", "www.Unodice.example - Il buono il brutto il cattivo 1966 Theatrical Cut 1080p UHD BluRay DD 5 1 x264-LoRD", 27702539059, ""),
		browsed("TKB", "Il buono il brutto il cattivo 1966 Theatrical Cut 1080p UHD BluRay DD 5 1 x", 27697170350, strings.Repeat("ac", 20)),
	}, BrowseCopies{})
	if total != 1 {
		t.Errorf("%d to ask, want 1", total)
	}
}
