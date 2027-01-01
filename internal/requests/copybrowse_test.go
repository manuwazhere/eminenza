package requests

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

func browsed(ix, title string, size int64, hash string) BrowseRow {
	return BrowseRow{Release: indexer.Release{Indexer: ix + indexer.EmbeddedSuffix, Title: title, Size: size, InfoHash: hash, GUID: "g/" + ix + "/" + title}}
}

// compareRows runs the comparison of rows to its end and returns what it
// read, by row, and how many groups it was to ask.
func compareRows(t *testing.T, e *env, rows []BrowseRow, known func(int) bool) (map[int]string, int) {
	t.Helper()
	got, last := map[int]string{}, 0
	if known == nil {
		known = func(int) bool { return false }
	}
	total, run := e.svc.CompareBrowsed("landman", rows, BrowseCopies{Known: known, Read: func(i int, h string) { got[i] = h }, Tell: func(done, _ int) { last = done }})
	if run != nil {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if run(rctx); rctx.Err() != nil {
			t.Fatal("the comparison does not end")
		}
		if last != total {
			t.Errorf("%d groups told, want %d", last, total)
		}
	}
	return got, total
}

const tib = 31872569989

// Message 610, 3: which rows of a free search may be one torrent. The name of
// MagnetoDue says neither the resolution nor the codec.
func TestWhichRowsOfAFreeSearchAreAsked(t *testing.T) {
	const hash = "ea4906e94e5319f5bda792dba9fc01683aff97b1"
	mdRow := browsed("MagnetoDue", "Landman [2024] s02 YG", 31879395410, "")
	for _, tc := range []struct {
		name  string
		other BrowseRow
		want  int
	}{
		{"the case of the user", browsed("TKB", "Landman.2024.s02.1080p.WEB-DL.H.264.Dual.YG⭐", tib, hash), 1},
		{"another size", browsed("TKB", "Landman.2024.s02.1080p.WEB-DL.H.264.Dual.YG", tib/2, hash), 0},
		{"another group", browsed("TKB", "Landman.2024.s02.1080p.WEB-DL.H.264.Dual.XY", tib, hash), 0},
		{"another season", browsed("TKB", "Landman.2024.s01.1080p.WEB-DL.H.264.Dual.YG", tib, hash), 0},
		{"an episode", browsed("TKB", "Landman.2024.s02e01.1080p.WEB-DL.H.264.Dual.YG", tib, hash), 0},
		{"both with no hash", browsed("TKB", "Landman.2024.s02.1080p.WEB-DL.H.264.Dual.YG", tib, ""), 2},
	} {
		e, _, _, _ := queueEnv(t, nil, nil)
		e.svc.Copies = NewCopyQueue()
		if total, _ := e.svc.CompareBrowsed("x", []BrowseRow{mdRow, tc.other}, BrowseCopies{}); total != tc.want {
			t.Errorf("%s: %d to ask, want %d", tc.name, total, tc.want)
		}
	}
	// Written in both and not the same: two torrents.
	e, _, _, _ := queueEnv(t, nil, nil)
	e.svc.Copies = NewCopyQueue()
	a, b := browsed("A", "Film 2020 1080p x264 GRP", tib, ""), browsed("B", "Film.2020.Ita.720p.x264-GRP", tib, hash)
	if total, _ := e.svc.CompareBrowsed("x", []BrowseRow{a, b}, BrowseCopies{}); total != 0 {
		t.Errorf("1080p and 720p: %d to ask", total)
	}
	known := mdRow
	known.ReadHash = hash
	if total, _ := e.svc.CompareBrowsed("x", []BrowseRow{known, browsed("TKB", "Landman.2024.s02.1080p.WEB-DL.H.264.Dual.YG⭐", tib, hash)}, BrowseCopies{}); total != 0 {
		t.Errorf("a hash «Scarica» read: %d to ask", total)
	}
}

// Message 620: one torrent under names that do not end with its group, one cut
// at 80 characters by The Pirate Bay and one with the words of the site after
// the group. The names, sizes and hashes are the real ones of December 26.
func TestTheCopiesWhoseNameDoesNotEndWithTheGroup(t *testing.T) {
	const bone, tnt = "427d29eb8f9e94fca65349271a37f42548260532", "07711906f91c093da4b33659ca86e236cb6c913e"
	rows := []BrowseRow{
		browsed("Svelto", "The Good the Bad and the Ugly 1966 EXTENDED REMASTERED 1080p (DUAL) BluRay HEVC x265 5.1 BONE", 3113851289, ""),
		browsed("TKB", "The Good the Bad and the Ugly 1966 EXTENDED REMASTERED 1080p (DUAL) BluRay HEVC", 3163837243, bone),
		browsed("Lento", "Il buono il brutto il cattivo The Good the Bad and the Ugly 1966 BDrip 720p H264 Ita Ac3 Eng AC3 5.1 Sub Ita Eng Rus Spaghetti Western Fratposa TNT-Village", 5153960755, ""),
		browsed("Svelto", "Il buono il brutto il cattivo The Good the Bad and the Ugly (1966) [BDrip 720p H264 Ita Ac3 Eng Ac3 5 1 Sub Ita Eng Rus] Spaghetti Western Fratposa [ ]", 5111011082, ""),
		browsed("Corallo", "Il buono il brutto il cattivo 1966 Edizione Restaurata", 5111011082, tnt),
	}
	e, _ := browseQueue(t, map[string]string{rows[0].Release.GUID: bone, rows[2].Release.GUID: tnt, rows[3].Release.GUID: tnt}, nil)
	got, total := compareRows(t, e, rows, nil)
	if total != 3 || got[0] != bone || got[2] != tnt || got[3] != tnt {
		t.Errorf("%d to ask, read %v, want the rows 0, 2 and 3 with the hash of their copy", total, got)
	}

	// Another size, another codec, or the group of two letters: not asked.
	for _, other := range []BrowseRow{
		browsed("TKB", "The Good the Bad and the Ugly 1966 EXTENDED REMASTERED 1080p (DUAL) BluRay HEVC", 4163837243, bone),
		browsed("TKB", "The Good the Bad and the Ugly 1966 EXTENDED REMASTERED 1080p (DUAL) BluRay x264", 3163837243, bone),
		browsed("TKB", "The Good, the Bad and the Ugly 1966 BONE to", 3163837243, bone),
	} {
		row := rows[0]
		row.Release.Title = strings.TrimSuffix(row.Release.Title, "BONE") + "from TO disc"
		if total, _ := e.svc.CompareBrowsed("x", []BrowseRow{row, other}, BrowseCopies{}); total != 0 {
			t.Errorf("%q: %d to ask", other.Release.Title, total)
		}
	}
}

// The ones whose groups are the same are asked before the others, also when
// their site is slow: at most ten are asked.
func TestTheLikelyCopiesAreAskedFirst(t *testing.T) {
	likely, hashes := pairs(func(int) string { return "Lento" }, MaxBrowseChecks)
	size := int64(77e9)
	cut := []BrowseRow{browsed("Svelto", "Altro 2020 1080p x264 GRP", size, ""), browsed("TKB", "Altro 2020 1080p", size, strings.Repeat("f", 40))}
	e, ci := browseQueue(t, hashes, nil)
	got, total := compareRows(t, e, append(cut, likely...), nil)
	if total != MaxBrowseChecks || len(got) != MaxBrowseChecks || slices.Contains(ci.guids(), cut[0].Release.GUID) {
		t.Errorf("%d to ask, asked %v, want the ten likely ones", total, ci.guids())
	}
}

// pairs are n releases with no hash and their copies with one, each of its size.
func pairs(ix func(i int) string, n int) (rows []BrowseRow, hashes map[string]string) {
	hashes = map[string]string{}
	for i := range n {
		h := fmt.Sprintf("%040x", i+1)
		size := int64(1e9) * int64(i+1) * 2
		a := browsed(ix(i), fmt.Sprintf("Film%d YG", i), size, "")
		rows = append(rows, a, browsed("Con", fmt.Sprintf("Film%d.2020.1080p.x264-YG", i), size, h))
		hashes[a.Release.GUID] = h
	}
	return rows, hashes
}

func browseQueue(t *testing.T, hashes map[string]string, mod func(*copyIndexer)) (*env, *copyIndexer) {
	t.Helper()
	e, ci, _, _ := queueEnv(t, nil, mod)
	ci.hashes = hashes
	if e.svc.Copies == nil {
		e.svc.Copies = NewCopyQueue()
	}
	runCopies(t, e)
	return e, ci
}

// At most ten, one at a time, the fast sites first; a site that fails twice is
// left; what «Scarica» read meanwhile is not asked.
func TestTheCopiesOfAFreeSearchAreAskedAFewAtATime(t *testing.T) {
	rows, hashes := pairs(func(i int) string { return []string{"Lento", "Svelto"}[i%2] }, 14)
	e, ci := browseQueue(t, hashes, nil)
	got, total := compareRows(t, e, rows, nil)
	asked := ci.guids()
	if total != MaxBrowseChecks || len(asked) != MaxBrowseChecks || len(got) != MaxBrowseChecks || ci.most != 1 {
		t.Errorf("%d to ask, %d asked, %d read, %d at once", total, len(asked), len(got), ci.most)
	}
	for i, g := range asked {
		if fast := strings.Contains(g, "Svelto"); fast != (i < 7) {
			t.Errorf("asked in the order %v, want the fast site first", asked)
			break
		}
	}

	rows, _ = pairs(func(int) string { return "Rotto" }, 5)
	e, ci = browseQueue(t, nil, nil)
	if got, _ := compareRows(t, e, rows, nil); len(got) != 0 || len(ci.guids()) != 2 {
		t.Errorf("a site that fails: asked %d times, read %v", len(ci.guids()), got)
	}

	rows, hashes = pairs(func(int) string { return "Svelto" }, 3)
	e, ci = browseQueue(t, hashes, nil)
	if got, _ := compareRows(t, e, rows, func(i int) bool { return i == 0 }); len(got) != 2 || slices.Contains(ci.guids(), rows[0].Release.GUID) {
		t.Errorf("a hash known by now was asked: %v, read %v", ci.guids(), got)
	}
}

// The end of its context (a new search, «Pulisci», the expiry) stops the work
// in the middle, and the queue goes on with the next.
func TestTheCopiesOfAFreeSearchStop(t *testing.T) {
	rows, hashes := pairs(func(int) string { return "Svelto" }, 3)
	e, ci := browseQueue(t, hashes, func(c *copyIndexer) { c.gate, c.asking = make(chan struct{}), make(chan string, 9) })
	_, run := e.svc.CompareBrowsed("x", rows, BrowseCopies{Known: func(int) bool { return false }, Read: func(int, string) { t.Error("read after the stop") }, Tell: func(int, int) {}})
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); run(rctx) }()
	nextAsked(t, ci)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("not stopped")
	}
	close(ci.gate)
	if got, _ := compareRows(t, e, rows, nil); len(got) != 3 {
		t.Errorf("the next one read %v", got)
	}
}
