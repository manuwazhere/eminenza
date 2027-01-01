package requests

import (
	"cmp"
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The copies of one torrent under different names (message 500). After a
// search is saved, the hashes of the releases that may be one torrent are
// read in the background, one at a time for the whole service, and saved in
// their rows: the page puts the ones with the same hash in one row. Nothing
// is chosen, sent or moved: the name says whom to ask, the hash decides, and
// it counts only in the view and to know a torrent already sent or discarded.

// MaxCopyChecks is how many hashes are asked at most for one saved search:
// a net, the rest is left to the next one.
const MaxCopyChecks = 30

// maxSiteFailures is how many times in a row an indexer may fail before it
// is left alone for that search.
const maxSiteFailures = 2

// copySolverTimeout is the limit of a hash read through the challenge
// solver (indexer.SolverUser); the others have hashCheckTimeout.
var copySolverTimeout = 60 * time.Second

// copyItem is an item of a request, whose saved search is compared.
type copyItem struct {
	request         int64
	season, episode int
}

// CopyQueue is the queue of the saved searches whose copies are to be
// compared, one for the service, with how it goes for each item. nil does
// nothing. RunCopies works on it.
type CopyQueue struct {
	mu      sync.Mutex
	jobs    []*copyJob // in order; the first may be running
	joined  map[copyItem]int
	busy    int             // searches running on the indexers
	files   map[string]int  // files being fetched, or about to, by indexer read through the solver
	hands   map[string]int  // of those, the ones chosen by hand that wait
	file    map[string]bool // indexers a file is being fetched from
	reading string          // the indexer whose hash is being read through the solver
	changed chan struct{}   // closed, and made again, at each change
}

// NewCopyQueue returns an empty queue.
func NewCopyQueue() *CopyQueue {
	return &CopyQueue{joined: map[copyItem]int{}, changed: make(chan struct{})}
}

// copyJob is the work for one saved search.
type copyJob struct {
	item    copyItem
	foundAt time.Time
	groups  []*copyGroup
	ask     []*copyGroup // the ones with no hash known, in the order to ask
	done    int
	max     int            // how many hashes are asked at most
	stop    chan struct{}  // closed when a new search of the item took its place
	over    func()         // told when the work is over or stopped, when not nil
	browsed *browsedCopies // the copies of a free search, nil for a saved one
	log     *slog.Logger
}

// stopped reports whether the work was taken away from the queue: its context
// ends a moment later, and in that moment nothing more is asked or kept.
func (j *copyJob) stopped() bool {
	select {
	case <-j.stop:
		return true
	default:
		return false
	}
}

// copyGroup is the copies the page has in one row already, by name and size.
type copyGroup struct {
	rows     []copyRow
	hashes   []string // known, lower case
	sources  []copySource
	unlikely bool // asked after the others: no copy of it ends with the same group
}

// copyRow is a saved release, with what it is compared by.
type copyRow struct {
	id, title  string
	size       int64
	accepted   bool
	resolution int
	codec      release.Codec
	group      string
	page       string
	index      int // of a free search: its place in the rows given
	info       release.Info
	words      string // its name (nameWords)
}

// copySource is where the hash of a row can be read.
type copySource struct {
	row  int // in copyGroup.rows
	rel  indexer.Release
	slow bool // through the solver
}

// CopyCheck is how the comparison of the copies of an item goes.
type CopyCheck struct {
	Working     bool // running, or waiting for its turn
	Done, Total int  // the groups of copies compared, of how many
	// Joined counts the groups found to be the torrent of another one since
	// the service started: a page that was made with less has an old list.
	Joined int
}

// CopyCheck tells how the comparison of the copies of an item goes.
func (s *Service) CopyCheck(requestID int64, season, episode int) CopyCheck {
	q := s.Copies
	if q == nil {
		return CopyCheck{}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	it := copyItem{requestID, season, episode}
	c := CopyCheck{Joined: q.joined[it]}
	for _, j := range q.jobs {
		if j.item == it {
			c.Working, c.Done, c.Total = true, j.done, len(j.ask)
		}
	}
	return c
}

// tell wakes who waits for a change; q.mu is held.
func (q *CopyQueue) tell() {
	close(q.changed)
	q.changed = make(chan struct{})
}

// searching notes that a search runs on the indexers, until the function
// returned is called: the queue asks nothing new meanwhile.
func (q *CopyQueue) searching() (end func()) {
	if q == nil {
		return func() {}
	}
	add := func(n int) {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.busy += n
		q.tell()
	}
	add(1)
	return func() { add(-1) }
}

// put gives the item of j its new work, nil for none, in the place of what
// it had, which stops.
func (q *CopyQueue) put(it copyItem, j *copyJob) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.drop(it, nil)
	if j != nil {
		q.jobs = append(q.jobs, j)
	}
	q.tell()
}

// drop takes away the work of an item, only the one given when it is not
// nil; q.mu is held.
func (q *CopyQueue) drop(it copyItem, only *copyJob) {
	q.jobs = slices.DeleteFunc(q.jobs, func(j *copyJob) bool {
		if j.item != it || only != nil && j != only {
			return false
		}
		close(j.stop)
		return true
	})
}

// next waits for the first work of the queue.
func (q *CopyQueue) next(ctx context.Context) (*copyJob, error) {
	for {
		q.mu.Lock()
		ch := q.changed
		if len(q.jobs) > 0 {
			j := q.jobs[0]
			q.mu.Unlock()
			return j, ctx.Err()
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
	}
}

// fetching notes that the file of a release is fetched from slow, an indexer
// read through the solver ("" for any other: nothing to do), until the
// function returned is called: the queue asks nothing to that indexer
// meanwhile, and the one it asked already is waited for, as is the file of
// another release. Two requests at once would be two challenges for one site.
// A file chosen by hand goes before the others that wait.
func (q *CopyQueue) fetching(ctx context.Context, slow string, byHand bool) (end func(), err error) {
	if q == nil || slow == "" {
		return func() {}, nil
	}
	add := func(n int) {
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.files == nil {
			q.files, q.hands, q.file = map[string]int{}, map[string]int{}, map[string]bool{}
		}
		q.files[slow] += n
		if byHand && n > 0 {
			q.hands[slow]++
		}
		q.tell()
	}
	add(1)
	for {
		q.mu.Lock()
		ch, free := q.changed, q.reading != slow && !q.file[slow] && (byHand || q.hands[slow] == 0)
		free = free && ctx.Err() == nil
		if free {
			q.file[slow] = true
			if byHand {
				q.hands[slow]--
			}
		}
		q.mu.Unlock()
		if free {
			return func() {
				q.mu.Lock()
				q.file[slow] = false
				q.mu.Unlock()
				add(-1)
			}, nil
		}
		select {
		case <-ctx.Done():
			if byHand {
				q.mu.Lock()
				q.hands[slow]--
				q.mu.Unlock()
			}
			add(-1)
			return nil, ctx.Err()
		case <-ch:
		}
	}
}

// quiet waits until no search runs on the indexers and, for slow, an indexer
// read through the solver, until no file is fetched from it: then the hash
// is being read from slow until the function returned is called.
func (q *CopyQueue) quiet(ctx context.Context, slow string) (end func(), err error) {
	for {
		q.mu.Lock()
		if err := ctx.Err(); err != nil {
			q.mu.Unlock()
			return nil, err
		}
		if q.busy == 0 && (slow == "" || q.files[slow] == 0) {
			q.reading = slow
			q.mu.Unlock()
			return func() {
				q.mu.Lock()
				defer q.mu.Unlock()
				q.reading = ""
				q.tell()
			}, nil
		}
		ch := q.changed
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ch:
		}
	}
}

// RunCopies compares the copies of the saved searches, one hash at a time,
// until ctx ends; what is left then is left to the next searches.
func (s *Service) RunCopies(ctx context.Context) {
	for {
		j, err := s.Copies.next(ctx)
		if err != nil {
			return
		}
		jctx, cancel := context.WithCancel(ctx)
		go func() {
			select {
			case <-j.stop:
				cancel()
			case <-jctx.Done():
			}
		}()
		s.compare(jctx, j)
		cancel()
		if j.over != nil {
			j.over()
		}
		q := s.Copies
		q.mu.Lock()
		q.drop(j.item, j)
		q.tell()
		q.mu.Unlock()
	}
}

// compareCopies queues the work for the search just saved for an item: the
// one it had stops, also when there is nothing to ask now. The lock of the
// request is held: nothing is asked here.
func (r *run) compareCopies(ctx context.Context, season, episode int, rep search.Report) {
	if r.Copies == nil || r.dry {
		return
	}
	it := copyItem{r.req.ID, season, episode}
	var j *copyJob
	if hc, ok := r.Indexer.(indexer.HashChecker); ok {
		log := r.log().With("request", r.req.ID, "title", r.req.Title, "season", season, "episode", episode)
		saved, err := r.Store.Found(ctx, r.req.ID, season, episode)
		if err != nil {
			log.Warn("copies not compared: saved search not read", "err", err)
		}
		grabs, err := r.Store.Grabs(ctx, r.req.ID)
		if err != nil {
			log.Warn("copies not compared: grabs not read", "err", err)
		}
		j = newCopyJob(saved, rep.Releases, grabs, hc)
		if j != nil {
			j.item, j.log = it, log
		}
	}
	r.Copies.put(it, j)
}

// newCopyJob is the work for a saved search: the groups of copies of the
// page that may be the torrent of another one (alike, maybeAlike) and have no hash to
// say it. nil when there is nothing to ask.
func newCopyJob(saved []store.FoundRelease, rels map[string]indexer.Release, grabs []store.Grab, hc indexer.HashChecker) *copyJob {
	saved = slices.DeleteFunc(slices.Clone(saved), func(f store.FoundRelease) bool { return f.Status == store.FoundFiltered })
	if len(saved) == 0 {
		return nil
	}
	j := &copyJob{foundAt: saved[0].FoundAt, max: MaxCopyChecks, stop: make(chan struct{})}
	for _, g := range search.GroupCopies(len(saved), func(i int) string { return saved[i].Title }, func(i int) int64 { return saved[i].Size }, func(i int) string { return saved[i].InfoHash }) {
		cg := &copyGroup{}
		for _, i := range g {
			f := saved[i]
			info := release.Parse(f.Title)
			if f.InfoHash != "" {
				cg.hashes = append(cg.hashes, strings.ToLower(f.InfoHash))
			}
			for _, gr := range grabs {
				if gr.ReleaseID == f.ReleaseID {
					cg.hashes = append(cg.hashes, gr.IDs()...)
				}
			}
			if rel := rels[f.ReleaseID].HashSource(); rel.Title != "" && hc.Integrated(rel) {
				cg.sources = append(cg.sources, copySource{row: len(cg.rows), rel: rel})
			}
			cg.rows = append(cg.rows, copyRow{id: f.ReleaseID, title: f.Title, size: f.Size, accepted: f.Status == store.FoundAccepted,
				resolution: info.Quality.Resolution, codec: info.Codec, group: groupWord(f.Title), words: nameWords(f.Title), page: pageOf(f)})
		}
		j.groups = append(j.groups, cg)
	}
	if j.toAsk((*copyGroup).alike, (*copyGroup).maybeAlike); len(j.ask) == 0 {
		return nil
	}
	return j
}

// toAsk puts in ask the groups with no hash known that may be the torrent of
// another one, as maybe has it, the ones likely has too first.
func (j *copyJob) toAsk(likely, maybe func(a, b *copyGroup) bool) {
	for _, a := range j.groups {
		if len(a.hashes) > 0 || len(a.sources) == 0 {
			continue
		}
		as := func(alike func(a, b *copyGroup) bool) bool {
			return slices.ContainsFunc(j.groups, func(b *copyGroup) bool {
				return b != a && (len(b.hashes) > 0 || len(b.sources) > 0) && alike(a, b)
			})
		}
		if as(maybe) {
			a.unlikely = !as(likely)
			j.ask = append(j.ask, a)
		}
	}
	slices.SortStableFunc(j.ask, func(a, b *copyGroup) int { return compareSlow(a.unlikely, b.unlikely) })
}

// alike reports whether two groups may be one torrent under two names: a
// release of each of the same size, resolution, codec and release group, at
// least one of the two accepted.
func (a *copyGroup) alike(b *copyGroup) bool {
	return a.anyAlike(b, copyRow.sameGroup)
}

// maybeAlike is alike, or with a name that does not end with its group
// (mayBeNamed, message 622): then the resolution and the codec are written.
func (a *copyGroup) maybeAlike(b *copyGroup) bool {
	return a.anyAlike(b, func(x, y copyRow) bool {
		return x.sameGroup(y) || x.resolution != 0 && x.codec != release.CodecUnknown && x.mayBeNamed(y)
	})
}

// anyAlike reports whether a release of each group may be the same one by
// all but the release group, which named compares.
func (a *copyGroup) anyAlike(b *copyGroup, named func(x, y copyRow) bool) bool {
	for _, x := range a.rows {
		for _, y := range b.rows {
			if (x.accepted || y.accepted) && x.resolution == y.resolution && x.codec == y.codec && search.SameSize(x.size, y.size) && named(x, y) {
				return true
			}
		}
	}
	return false
}

// sameGroup reports whether two names end with the same release group.
func (r copyRow) sameGroup(o copyRow) bool { return r.group != "" && r.group == o.group }

// mayBeNamed is sameGroup, or with a name that does not end with its group:
// cut short by its site, or with words of the site after the group.
func (r copyRow) mayBeNamed(o copyRow) bool {
	return r.sameGroup(o) || r.cutOf(o) || o.cutOf(r) || r.groupIn(o) || o.groupIn(r)
}

// cutOf reports whether the name of r is the beginning of the one of o: some
// sites cut the names at 64 or 80 characters, also in the middle of a word.
func (r copyRow) cutOf(o copyRow) bool { return r.words != "" && strings.HasPrefix(o.words, r.words) }

// groupIn reports whether the group of r is a word of the name of o, which
// has others after it (the site it comes from). Two letters say nothing.
func (r copyRow) groupIn(o copyRow) bool {
	return len(r.group) > 2 && slices.Contains(strings.Fields(o.words), r.group)
}

// siteName is the address of a site before a name, «www.site.org - ».
var siteName = regexp.MustCompile(`(?i)^\W*www\.[a-z0-9.-]+\W*\s-\s+`)

// nameWords is the words of a name, lower case, with a space between them,
// without the address of a site before it. Only for whom to ask.
func nameWords(title string) string {
	return strings.Join(wordsOf(siteName.ReplaceAllString(title, "")), " ")
}

// notGroups are the last words of a name after the one of its release group:
// an extension, also cut short, and the «CREW» some sites add.
var notGroups = []string{"mkv", "mp4", "avi", "m", "crew"}

// tagWord is a last word that is a tag of the name and not a group: a
// number (a year, a channel count), a resolution, a codec, an audio, a
// source or a language.
var tagWord = regexp.MustCompile(`^(\d+|\d{3,4}[ip]|[248]k|[xh]26[45]|hevc|avc|av1|xvid|divx|\d+bit|hdr\d*|hdr10plus|dv|sdr|dovi|` +
	`(e?ac3|ddp?|dts|aac|truehd|atmos|flac|mp3|opus|hd|ma)\d*|web|webdl|webrip|dl|rip|bluray|bdrip|brrip|dvdrip|dvd|hdtv|remux|repack|proper|` +
	`ita|italian|eng|english|multi|\d*(multi)?subs?|forced|completa|nogroup|nf|amzn|dsnp|atvp|hmax)$`)

// groupWord is the release group of a name as the copies write it, its last
// word, "" when that is a tag: the sites that write the names without dashes («… AC3 DiClonius»)
// leave nothing else to tell it by (release.Info.Group wants the dash).
func groupWord(title string) string {
	for _, w := range slices.Backward(wordsOf(title)) {
		if slices.Contains(notGroups, w) {
			continue
		}
		if tagWord.MatchString(w) {
			return "" // the name ends without its group
		}
		return w
	}
	return ""
}

// wordsOf is the words of a name, lower case.
func wordsOf(title string) []string {
	return strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// compare asks the hashes of a work and saves them.
func (s *Service) compare(ctx context.Context, j *copyJob) {
	began := time.Now()
	asked, joined, failed, left, why := 0, 0, 0, 0, "done"
	defer func() {
		if ctx.Err() != nil || j.stopped() {
			why = "stopped"
		}
		j.log.Info("copies compared", "outcome", why, "groups", len(j.ask), "compared", j.done, "asked", asked, "failed", failed, "joined", joined, "left", left,
			"took", time.Since(began).Round(time.Millisecond).String())
	}()
	// After the run that saved this search has done with what it holds the
	// lock for, taken and left at once. Not after its send: the lock is let go
	// while a file is fetched, and the queue goes on meanwhile (message 523).
	if j.browsed == nil {
		unlock, err := s.Store.RequestLocks().Lock(ctx, j.item.request)
		if err != nil {
			return
		}
		unlock()
	}
	hc, ok := s.Indexer.(indexer.HashChecker)
	if !ok {
		return
	}
	// The fast sites first, in a group and among the groups, the likely ones
	// before the others.
	if su, ok := hc.(indexer.SolverUser); ok {
		slow := map[string]bool{}
		for _, g := range j.ask {
			for i := range g.sources {
				src := &g.sources[i]
				if _, ok := slow[src.rel.Indexer]; !ok {
					slow[src.rel.Indexer] = su.UsesSolver(ctx, src.rel)
				}
				src.slow = slow[src.rel.Indexer]
			}
			slices.SortStableFunc(g.sources, func(a, b copySource) int { return compareSlow(a.slow, b.slow) })
		}
		slices.SortStableFunc(j.ask, func(a, b *copyGroup) int {
			return cmp.Or(compareSlow(a.unlikely, b.unlikely), compareSlow(a.sources[0].slow, b.sources[0].slow))
		})
	}
	failures := map[string]int{} // in a row, by indexer
	for n, g := range j.ask {
		for _, src := range g.sources {
			if j.browsed != nil && j.browsed.known(g) {
				break // «Scarica» read it meanwhile
			}
			if failures[src.rel.Indexer] >= maxSiteFailures {
				continue
			}
			if asked == j.max {
				left = len(j.ask) - n
				why = "too many for one search"
				return
			}
			slow := ""
			if src.slow {
				slow = src.rel.Indexer
			}
			end, err := s.Copies.quiet(ctx, slow)
			if err != nil {
				return
			}
			if j.stopped() {
				end()
				return
			}
			asked++
			hash, err := s.askHash(ctx, j, src)
			end()
			if ctx.Err() != nil || j.stopped() {
				return
			}
			if err != nil {
				failures[src.rel.Indexer]++
				failed++
				continue
			}
			failures[src.rel.Indexer] = 0
			saved, err := s.saveHash(ctx, j, g, src.row, hash)
			if err != nil {
				j.log.Warn("hash of a copy not saved", "err", err)
				return
			}
			if !saved {
				why = "the saved search is another one"
				return
			}
			if slices.ContainsFunc(j.groups, func(o *copyGroup) bool { return o != g && slices.Contains(o.hashes, hash) }) {
				joined++
				s.Copies.mu.Lock()
				s.Copies.joined[j.item]++
				s.Copies.mu.Unlock()
			}
			g.hashes = append(g.hashes, hash)
			break
		}
		s.Copies.mu.Lock()
		j.done++
		s.Copies.mu.Unlock()
		if j.browsed != nil {
			j.browsed.tell(j.done, min(len(j.ask), j.max))
		}
	}
}

func compareSlow(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

// askHash reads the hash of a release from its indexer: the one the groups
// of j know the torrent by, when it has more than one.
func (s *Service) askHash(ctx context.Context, j *copyJob, src copySource) (string, error) {
	limit := hashCheckTimeout
	if src.slow {
		limit = copySolverTimeout
	}
	actx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	began := time.Now()
	h, err := s.Indexer.(indexer.HashChecker).CheckHash(actx, src.rel)
	took := time.Since(began).Round(time.Millisecond).String()
	hash := strings.ToLower(h.Primary())
	if err == nil && hash == "" {
		err = indexer.ErrNoHash
	}
	if err != nil {
		if ctx.Err() == nil {
			j.log.Warn("hash of a copy not read", "indexer", src.rel.Indexer, "release", src.rel.Title, "took", took, "reason", err.Error())
		}
		return "", err
	}
	for _, id := range h.All() {
		id = strings.ToLower(id)
		if slices.ContainsFunc(j.groups, func(g *copyGroup) bool { return slices.Contains(g.hashes, id) }) {
			hash = id
			break
		}
	}
	j.log.Info("hash of a copy read", "indexer", src.rel.Indexer, "release", src.rel.Title, "took", took, "slow", src.slow)
	return hash, nil
}

// saveHash saves the hash of a row of g, and of the rows of g with the same
// page. false: the saved search is no longer the one of j.
func (s *Service) saveHash(ctx context.Context, j *copyJob, g *copyGroup, row int, hash string) (bool, error) {
	if j.browsed != nil {
		j.browsed.read(g.rows[row].index, hash)
		return true, nil
	}
	saved := false
	for i, r := range g.rows {
		if i != row && (r.page == "" || r.page != g.rows[row].page) {
			continue
		}
		ok, err := s.Store.SetFoundHash(ctx, j.item.request, j.item.season, j.item.episode, r.id, j.foundAt, hash)
		if err != nil {
			return false, err
		}
		saved = saved || ok
	}
	return saved, nil
}

// pageOf is the page of a saved release (indexer.PageKey), else its GUID on
// its indexer.
func pageOf(f store.FoundRelease) string {
	return pageOfRelease(indexer.Release{Indexer: f.Indexer, GUID: f.GUID, Details: f.Details})
}

func pageOfRelease(r indexer.Release) string {
	if k := indexer.PageKey(r); k != "" {
		return k
	}
	if r.GUID == "" {
		return ""
	}
	return r.Indexer + "|guid|" + r.GUID
}

// foundHashes are the hashes of the pages of a saved search.
type foundHashes map[string]string

func pageHashes(saved []store.FoundRelease) foundHashes {
	out := foundHashes{}
	for _, f := range saved {
		if p := pageOf(f); p != "" && f.InfoHash != "" {
			out[p] = strings.ToLower(f.InfoHash)
		}
	}
	return out
}

func (h foundHashes) of(r indexer.Release) string {
	if len(h) == 0 {
		return ""
	}
	return h[pageOfRelease(r)]
}

// keepHashes gives the rows of a new search with no hash the one the search
// before has for the same page. Their IDs stay.
func keepHashes(rows, before []store.FoundRelease) {
	pages := pageHashes(before)
	for i, f := range rows {
		if f.InfoHash == "" && f.Status != store.FoundFiltered {
			rows[i].InfoHash = pages.of(indexer.Release{Indexer: f.Indexer, GUID: f.GUID, Details: f.Details})
		}
	}
}
