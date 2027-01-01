package requests

import (
	"context"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/search"
)

// The copies of one torrent under different names in a free search (message
// 610, 3): the same queue and the same rules as for the saved searches
// (copyqueue.go), with another choice of whom to ask and nothing saved.

// MaxBrowseChecks is how many hashes are asked at most for one free search.
const MaxBrowseChecks = 10

// browsedCopies is what a copyJob needs of the free search it is for.
type browsedCopies struct {
	known func(g *copyGroup) bool    // a row of g has its hash by now
	read  func(row int, hash string) // the hash of a row is read
	tell  func(done, total int)      // a group is compared
}

// BrowseCopies is where the comparison of the copies of a free search puts
// what it reads. Its functions are called from the queue.
type BrowseCopies struct {
	Known func(row int) bool // whether the hash of a row is known by now
	Read  func(row int, hash string)
	Tell  func(done, total int)
}

// CompareBrowsed prepares the comparison of the copies of a free search that
// is over: how many groups of rows are to be asked of their sites, 0 for
// none, and the function that waits for its turn in the queue and for its
// end, or for that of ctx, which stops it. Nothing is asked before it.
func (s *Service) CompareBrowsed(text string, rows []BrowseRow, to BrowseCopies) (total int, run func(ctx context.Context)) {
	hc, ok := s.Indexer.(indexer.HashChecker)
	if s.Copies == nil || !ok {
		return 0, nil
	}
	j := newBrowseJob(rows, hc)
	if len(j.ask) == 0 {
		return 0, nil
	}
	over := make(chan struct{})
	j.log = s.log().With("text", text)
	j.over = func() { close(over) }
	j.browsed = &browsedCopies{read: to.Read, tell: to.Tell, known: func(g *copyGroup) bool {
		return slices.ContainsFunc(g.rows, func(r copyRow) bool { return to.Known(r.index) })
	}}
	return min(len(j.ask), j.max), func(ctx context.Context) {
		q := s.Copies
		q.mu.Lock()
		q.jobs = append(q.jobs, j)
		q.tell()
		q.mu.Unlock()
		select {
		case <-over:
		case <-ctx.Done():
			q.mu.Lock()
			q.drop(j.item, j)
			q.tell()
			q.mu.Unlock()
		}
	}
}

// newBrowseJob is the work for the rows of a free search.
func newBrowseJob(rows []BrowseRow, hc indexer.HashChecker) *copyJob {
	j := &copyJob{max: MaxBrowseChecks, stop: make(chan struct{})}
	for _, g := range search.GroupCopies(len(rows), func(i int) string { return rows[i].Release.Title }, func(i int) int64 { return rows[i].Release.Size }, func(i int) string { return rows[i].Hash() }) {
		cg := &copyGroup{}
		for _, i := range g {
			rel := rows[i].Release
			if h := rows[i].Hash(); h != "" {
				cg.hashes = append(cg.hashes, strings.ToLower(h))
			}
			if src := rel.HashSource(); hc.Integrated(src) {
				cg.sources = append(cg.sources, copySource{row: len(cg.rows), rel: src})
			}
			cg.rows = append(cg.rows, copyRow{index: i, title: rel.Title, size: rel.Size, group: groupWord(rel.Title), words: nameWords(rel.Title), info: release.Parse(rel.Title)})
		}
		j.groups = append(j.groups, cg)
	}
	j.toAsk((*copyGroup).likely, (*copyGroup).maybe)
	return j
}

// likely reports whether two groups of a free search may be one torrent under
// two names: a release of each of the same size and release group, for the
// same season and episodes, with the same resolution and codec, or not
// written in one of the names. Wider than alike, which wants them both
// written the same, and with no release accepted: here every row is for
// whoever searched. The hash decides.
func (a *copyGroup) likely(b *copyGroup) bool {
	return a.anyPair(b, copyRow.sameGroup)
}

// maybe is likely, or with a name that does not end with its group
// (mayBeNamed, message 620).
func (a *copyGroup) maybe(b *copyGroup) bool {
	return a.anyPair(b, copyRow.mayBeNamed)
}

// anyPair reports whether a release of each group may be the same one by all
// but the release group, which named compares.
func (a *copyGroup) anyPair(b *copyGroup, named func(x, y copyRow) bool) bool {
	for _, x := range a.rows {
		for _, y := range b.rows {
			p, q := x.info, y.info
			if search.SameSize(x.size, y.size) &&
				p.TV == q.TV && p.Season == q.Season && slices.Equal(p.Seasons, q.Seasons) && slices.Equal(p.Episodes, q.Episodes) &&
				(p.Quality.Resolution == q.Quality.Resolution || p.Quality.Resolution == 0 || q.Quality.Resolution == 0) &&
				(p.Codec == q.Codec || p.Codec == release.CodecUnknown || q.Codec == release.CodecUnknown) && named(x, y) {
				return true
			}
		}
	}
	return false
}
