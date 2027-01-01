package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
	"github.com/manuwazhere/eminenza/internal/view"
)

// TorrentBrowser is the free search of the page «Cerca torrent» (D49):
// *requests.Service. nil: the page and its menu entry are not there.
type TorrentBrowser interface {
	BrowseTorrents(ctx context.Context, text string, burst *requests.Burst, each func(rs []indexer.Release, st indexer.Status), onWait func(until time.Time)) ([]indexer.Status, error)
	// Annotate scores a release; original is the original language of the
	// title the search is for ("" for a free search), italian its Italian
	// titles (requests.ItalianTitles).
	Annotate(rel indexer.Release, original string, italian []string) requests.BrowseRow
	// Fetch gets what to send for a release of the search («Scarica»): its
	// magnet or its .torrent. A failure is a *requests.FetchError (the
	// message: view.FetchMessage), ErrNoIndexer when there is no indexer.
	Fetch(ctx context.Context, rel indexer.Release) (indexer.Payload, error)
}

var _ TorrentBrowser = (*requests.Service)(nil)

// BrowseComparer compares the copies of a free search by their hashes, in the
// background: a TorrentBrowser that does not leaves the rows as they are.
type BrowseComparer interface {
	CompareBrowsed(text string, rows []requests.BrowseRow, to requests.BrowseCopies) (total int, run func(ctx context.Context))
}

var _ BrowseComparer = (*requests.Service)(nil)

const (
	browseTTL      = 15 * time.Minute // a search is forgotten this long after it was last looked at
	browseMaxJobs  = 8                // searches kept at once: the oldest goes
	browseMaxRows  = 1000             // releases kept for a search
	browsePageRows = 100              // releases shown without «Mostra tutti»
)

// browseJob is one free search: what the indexers gave, kept in memory.
type browseJob struct {
	token   string
	text    string
	touched time.Time // under browseJobs.mu
	cancel  context.CancelFunc

	// scope is what the search is for (a special of a request now, a puzzle
	// piece D50 reuses for the episodes), nil for a free search. Fixed when
	// the search starts and never changed: the pages and the forms get it from
	// the search (the token), not from what the browser sends back.
	scope *browseContext
	seq   int // the order the searches were made in, set by browseJobs.add

	mu     sync.Mutex
	all    []indexer.Release // as the indexers gave them
	rows   []requests.BrowseRow
	hashes map[string]string // the hashes read after a search, by browseKey (learn)
	keep   func(key, hash string)
	chips  []browseChip
	asked  int       // how many indexers the search asks; 0: not known
	until  time.Time // when the wait for the turn is expected to end; zero: not waiting
	done   bool
	failed string

	// The comparison of the copies by hash, after the search (message 610, 3).
	comparing        bool
	compared, toComp int                // groups of copies, of how many
	joined           int                // the ones found to be another one's torrent
	stopCompare      context.CancelFunc // nil: none
}

// browseContext says what a search of «Cerca torrent» is for: one episode of
// a request, or one of a title with no request. The episodes of every season
// of a request are there (D50); a title with no request only has its specials
// (season 0) for now.
type browseContext struct {
	RequestID int64  // the request; 0 when the search is for a title with no request
	Kind      string // for a title with no request: "tv"
	TMDBID    int    // and its id on TMDB
	Season    int
	Episode   int
	Label     string   // «Chernobyl — S00E03 (speciale)»
	Original  string   // original language of the show (TMDB code), for the releases with no language tag
	Italian   []string // its Italian titles (it-IT and original), for the same rule
}

// forTitle: the search is for an episode of a show that had no request when
// the search was made.
func (c *browseContext) forTitle() bool {
	return c.RequestID == 0 && c.Kind == string(tmdb.KindShow) && c.TMDBID > 0
}

// TitleKey is how the address says the title of a search for a title with no
// request: «tv:87108».
func (c *browseContext) TitleKey() string { return fmt.Sprintf("%s:%d", c.Kind, c.TMDBID) }

// usable: there is something «Usa questa» can link the torrent to.
func (c *browseContext) usable() bool {
	return c != nil && c.Season >= 0 && c.Episode > 0 && (c.RequestID > 0 || c.forTitle())
}

// browseChip is what one indexer did.
type browseChip struct {
	Indexer string
	Text    string
	Bad     bool
}

// browseJobs keeps the searches. There is no database: a restart forgets
// them, and the page says to search again.
type browseJobs struct {
	mu   sync.Mutex
	jobs map[string]*browseJob

	// last is the token of the last search made: the page of the menu shows
	// it again (with choices, the ones last shown) until a new search, «Pulisci»
	// or a restart. It is exempt from the sweep and never the one that makes
	// room, but it counts among the browseMaxJobs.
	last    string
	choices browseParams
	seq     int // the searches made so far

	// hashes are the ones read after a search, by browseKey, for the
	// searches to come too: Back from the Download page may make the search
	// again, and the site is not asked twice for one release (message 610).
	hashes map[string]string
}

// browseMaxHashes is how many hashes are remembered: past it they are
// forgotten, and read again when needed.
const browseMaxHashes = 1000

func (b *browseJobs) remembered() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.hashes)
}

func (b *browseJobs) rememberHash(key, hash string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hashes == nil || len(b.hashes) >= browseMaxHashes {
		b.hashes = map[string]string{}
	}
	b.hashes[key] = hash
}

// get returns a search that is still there, and counts the look.
func (b *browseJobs) get(token string, now time.Time) (*browseJob, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	j, ok := b.jobs[token]
	if ok {
		j.touched = now
	}
	return j, ok
}

// sweep forgets the searches not looked at for browseTTL, except the last.
func (b *browseJobs) sweep(now time.Time) {
	for tok, j := range b.jobs {
		if tok != b.last && now.Sub(j.touched) > browseTTL {
			j.cancel()
			delete(b.jobs, tok)
		}
	}
}

// add keeps a new search, making room for it.
func (b *browseJobs) add(j *browseJob, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.jobs == nil {
		b.jobs = map[string]*browseJob{}
	}
	b.sweep(now)
	for len(b.jobs) >= browseMaxJobs {
		var oldest *browseJob
		for _, o := range b.jobs {
			if o.token != b.last && (oldest == nil || o.seq < oldest.seq) {
				oldest = o
			}
		}
		if oldest == nil {
			break // only the last one is there (browseMaxJobs is 1 or less)
		}
		oldest.cancel()
		delete(b.jobs, oldest.token)
	}
	j.touched = now
	b.seq++
	j.seq = b.seq
	b.jobs[j.token] = j
	// The new search is the one remembered; the old one is an ordinary job.
	b.last, b.choices = j.token, browseParams{sort: browseSortDefault, desc: true}
}

// stopComparing ends the comparison of the copies of every search but one.
func (b *browseJobs) stopComparing(but *browseJob) {
	b.mu.Lock()
	jobs := slices.Collect(maps.Values(b.jobs))
	b.mu.Unlock() // before any lock of a search: learn takes them the other way round
	for _, j := range jobs {
		if j == but {
			continue
		}
		j.mu.Lock()
		if j.stopCompare != nil {
			j.stopCompare()
		}
		j.mu.Unlock()
	}
}

// remember keeps the choices of the page of a search that is there, and makes
// it the last one: the tab looked at is the one the menu shows again. The one
// that was last is an ordinary job from then on.
func (b *browseJobs) remember(p browseParams) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p.token == "" {
		return
	}
	if _, ok := b.jobs[p.token]; !ok {
		return
	}
	p.text = ""
	b.last, b.choices = p.token, p
}

// tabs are the searches that are there, the oldest first: the tabs of the page.
// A search not looked at for browseTTL is not one (sweep). Looking at them
// does not count as a look at the search.
func (b *browseJobs) tabs(now time.Time) []*browseJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweep(now)
	out := make([]*browseJob, 0, len(b.jobs))
	for _, j := range b.jobs {
		out = append(out, j)
	}
	slices.SortFunc(out, func(x, y *browseJob) int {
		return x.seq - y.seq
	})
	return out
}

// closeTab cancels and forgets a search. If it was the last one, the one
// looked at before it (the most recent look) is the last, and none if it was
// the only one.
func (b *browseJobs) closeTab(token string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	j, ok := b.jobs[token]
	if !ok {
		return
	}
	j.cancel()
	delete(b.jobs, token)
	if token != b.last {
		return
	}
	var next *browseJob
	for _, o := range b.jobs {
		if next == nil || o.touched.After(next.touched) || (o.touched.Equal(next.touched) && o.token < next.token) {
			next = o
		}
	}
	if next == nil {
		b.last, b.choices = "", browseParams{}
		return
	}
	b.last, b.choices = next.token, browseParams{sort: browseSortDefault, desc: true}
}

// lastSearch returns the last search with the choices last shown, and counts the look.
func (b *browseJobs) lastSearch(now time.Time) (browseParams, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	j, ok := b.jobs[b.last]
	if !ok {
		return browseParams{}, false
	}
	j.touched = now
	p := b.choices
	p.token = j.token
	return p, true
}

// clear cancels and forgets the last search.
func (b *browseJobs) clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if j, ok := b.jobs[b.last]; ok {
		j.cancel()
		delete(b.jobs, b.last)
	}
	b.last, b.choices = "", browseParams{}
}

// newToken is a random name for a search, which nobody can guess.
func newToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("browse token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// startBrowse begins a search in the background, in the context of the
// server, so that the shutdown waits for it.
func (s *Server) startBrowse(text string, scope *browseContext) (*browseJob, error) {
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	now := s.opt.Now()
	ctx, cancel := context.WithCancel(s.ctx)
	j := &browseJob{token: token, text: text, cancel: cancel, scope: scope, hashes: s.browse.remembered(), keep: s.browse.rememberHash}
	s.browse.add(j, now)
	s.browse.stopComparing(j) // a new search comes before the copies of the others
	browser := s.opt.TorrentBrowser
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		_, err := browser.BrowseTorrents(indexer.WithAsked(ctx, j.asks), text, &s.browseBurst, func(rs []indexer.Release, st indexer.Status) {
			j.arrive(browser, rs, st)
		}, j.waiting)
		// Known before the search is said to be over: the last answer to the
		// page says whether there is more to ask for.
		var compare func(context.Context)
		cctx, stop := context.WithCancel(ctx)
		defer stop()
		if bc, ok := browser.(BrowseComparer); ok && err == nil {
			compare = j.prepareCompare(bc, stop)
		}
		j.finish(err, s.log)
		if compare != nil {
			compare(cctx)
			j.mu.Lock()
			j.comparing, j.stopCompare = false, nil
			j.mu.Unlock()
		}
	}()
	return j, nil
}

func (j *browseJob) asks(n int) {
	j.mu.Lock()
	j.asked = n
	j.mu.Unlock()
}

func (j *browseJob) waiting(until time.Time) {
	j.mu.Lock()
	j.until = until
	j.mu.Unlock()
}

// arrive takes the releases of an indexer that is done.
func (j *browseJob) arrive(b TorrentBrowser, rs []indexer.Release, st indexer.Status) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.until = time.Time{}
	j.all = append(j.all, rs...)
	j.chips = append(j.chips, chipOf(st, len(rs)))
	merged := indexer.Unite(j.all) // with INDEXERS=both the two copies of a release are one, as in the automatic search
	rows := make([]requests.BrowseRow, len(merged))
	original, italian := "", []string(nil)
	if j.scope != nil {
		original, italian = j.scope.Original, j.scope.Italian
	}
	for i, r := range merged {
		rows[i] = b.Annotate(r, original, italian)
		rows[i].ReadHash = j.hashes[browseKey(r)]
	}
	sortBrowse(rows, browseSortDefault, true)
	if len(rows) > browseMaxRows {
		rows = rows[:browseMaxRows]
	}
	j.rows = rows
}

// row is the release a form says (browseKey).
func (j *browseJob) row(key string) (requests.BrowseRow, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if i := slices.IndexFunc(j.rows, func(b requests.BrowseRow) bool { return browseKey(b.Release) == key }); i >= 0 {
		return j.rows[i], true
	}
	return requests.BrowseRow{}, false
}

// learn keeps the hash of a release its indexer gave without one, read from
// its file or its magnet (message 610): the page puts it in one row with the
// others of the same torrent, and knows whether the client has it. Of a
// torrent with two hashes, the one another release is known by. joined: some
// other release has it.
func (j *browseJob) learn(key string, h indexer.Hashes) (joined bool) {
	hash := h.Primary()
	if hash == "" {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, r := range j.rows {
		if id := strings.ToLower(r.Hash()); browseKey(r.Release) != key && slices.Contains(h.All(), id) {
			hash, joined = id, true
			break
		}
	}
	if j.hashes == nil {
		j.hashes = map[string]string{}
	}
	j.hashes[key] = hash
	j.keep(key, hash)
	for i, r := range j.rows {
		if browseKey(r.Release) == key {
			j.rows[i].ReadHash = hash
		}
	}
	return joined
}

// learnFrom is learn for what «Scarica» or «Usa questa» fetched, when the
// indexer gave no hash.
func (j *browseJob) learnFrom(key string, p indexer.Payload) {
	if row, ok := j.row(key); !ok || row.Release.InfoHash != "" {
		return
	}
	if h, err := p.Hashes(); err == nil {
		j.learn(key, h)
	}
}

// prepareCompare makes ready the comparison of the copies of a search that
// is over, nil when there is none to make; stop ends it.
func (j *browseJob) prepareCompare(bc BrowseComparer, stop context.CancelFunc) func(context.Context) {
	j.mu.Lock()
	defer j.mu.Unlock()
	rows := slices.Clone(j.rows)
	total, run := bc.CompareBrowsed(j.text, rows, requests.BrowseCopies{
		Known: func(i int) bool {
			r, ok := j.row(browseKey(rows[i].Release))
			return ok && r.Hash() != ""
		},
		Read: func(i int, hash string) {
			if j.learn(browseKey(rows[i].Release), indexer.Hashes{V1: hash}) {
				j.mu.Lock()
				j.joined++
				j.mu.Unlock()
			}
		},
		Tell: func(done, total int) {
			j.mu.Lock()
			j.compared, j.toComp = done, total
			j.mu.Unlock()
		},
	})
	if total == 0 {
		return nil
	}
	j.comparing, j.toComp, j.stopCompare = true, total, stop
	return run
}

// finish ends the search; err is why it did not work, when it did not.
func (j *browseJob) finish(err error, log interface{ Warn(string, ...any) }) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.until, j.done = time.Time{}, true
	switch {
	case err == nil:
	case errors.Is(err, context.Canceled):
		j.failed = "La ricerca è stata interrotta."
	case errors.Is(err, requests.ErrNoIndexer):
		j.failed = err.Error()
	default:
		msg, _ := userMessage(err)
		j.failed = msg
		log.Warn("free torrent search failed", "text", j.text, "err", err)
	}
}

// chipOf says in a few words what an indexer did.
func chipOf(st indexer.Status, n int) browseChip {
	c := browseChip{Indexer: st.Indexer}
	switch {
	case st.Disabled != "":
		c.Text, c.Bad = st.Indexer+": disattivato da Prowlarr", true
	case st.SearchTimedOut && n > 0:
		c.Text, c.Bad = fmt.Sprintf("%s: %d %s, tempo di ricerca scaduto", st.Indexer, n, plural(n, "risultato", "risultati")), true
	case st.SearchTimedOut:
		c.Text, c.Bad = st.Indexer+": tempo di ricerca scaduto", true
	case st.Timeout > 0:
		c.Text, c.Bad = fmt.Sprintf("%s: nessuna risposta in %s", st.Indexer, view.Seconds(st.Timeout)), true
	case len(st.Errors) > 0 && n == 0:
		c.Text, c.Bad = st.Indexer+": errore (vedi il log)", true
	default:
		c.Text = fmt.Sprintf("%s: %d %s", st.Indexer, n, plural(n, "risultato", "risultati"))
		c.Bad = len(st.Errors) > 0
	}
	return c
}

// The sorts of the table: key, label, and whether the first click goes from
// the largest.
const browseSortDefault = "punti"

type browseSort struct {
	Key, Label string
	Desc       bool
}

var browseSorts = []browseSort{
	{"nome", "Nome", false},
	{"punti", "Punti", true},
	{"seeder", "Seeder", true},
	{"leecher", "Leecher", true},
	{"grabs", "Grabs", true},
	{"dim", "Dimensione", true},
	{"eta", "Età", false},
	{"indexer", "Indexer", false},
}

// sortValue is the number a row is sorted by for a key, and whether it has
// one: a row without goes last, whatever the direction.
func sortValue(r requests.BrowseRow, key string) (float64, bool) {
	rel := r.Release
	switch key {
	case "punti":
		return float64(r.Score), true
	case "seeder":
		return float64(rel.Seeders), !rel.NoSeeders
	case "leecher":
		if rel.Leechers == nil {
			return 0, false
		}
		return float64(*rel.Leechers), true
	case "grabs":
		if rel.Grabs == nil {
			return 0, false
		}
		return float64(*rel.Grabs), true
	case "dim":
		return float64(rel.Size), rel.Size > 0
	case "eta":
		// Ascending age is the newest first.
		return -float64(rel.Published.Unix()), !rel.Published.IsZero()
	}
	return 0, false
}

// sortBrowse sorts the rows by a key, then, for the rows alike, by points,
// seeders and age (the newest first), then by name.
func sortBrowse(rows []requests.BrowseRow, key string, desc bool) {
	slices.SortStableFunc(rows, browseCompare(key, desc))
}

// browseCompare is the order of sortBrowse.
func browseCompare(key string, desc bool) func(a, b requests.BrowseRow) int {
	byDefault := func(a, b requests.BrowseRow) int {
		for _, k := range []string{"punti", "seeder", "eta"} {
			x, _ := sortValue(a, k)
			y, _ := sortValue(b, k)
			if c := compareFloat(x, y); c != 0 {
				if k == "eta" {
					return c
				}
				return -c
			}
		}
		return strings.Compare(strings.ToLower(a.Release.Title), strings.ToLower(b.Release.Title))
	}
	return func(a, b requests.BrowseRow) int {
		var c int
		switch key {
		case "nome":
			c = strings.Compare(strings.ToLower(a.Release.Title), strings.ToLower(b.Release.Title))
		case "indexer":
			c = strings.Compare(strings.ToLower(a.Release.Indexer), strings.ToLower(b.Release.Indexer))
		default:
			x, okx := sortValue(a, key)
			y, oky := sortValue(b, key)
			switch {
			case okx && !oky:
				return -1
			case !okx && oky:
				return 1
			case okx:
				c = compareFloat(x, y)
			}
		}
		if c != 0 {
			if desc {
				c = -c
			}
			return c
		}
		return byDefault(a, b)
	}
}

// browseCopies is a row of the table: the best of the copies of a release
// (view.SameCopy, message 470), with the indexers of all of them, the most
// seeders and the most leechers (nil when none gives them), and the copies, the best first; one release alone has no
// copies.
type browseCopies struct {
	lead   requests.BrowseRow
	copies []requests.BrowseRow
}

// browseGroups puts the copies of a release in one row: the best of them in
// the order of the default sort leads it; the rows then sort by the values
// of their lead.
func browseGroups(rows []requests.BrowseRow, key string, desc bool) []browseCopies {
	rows = slices.Clone(rows)
	sortBrowse(rows, browseSortDefault, true)
	ids := view.GroupCopies(len(rows), func(i int) string { return rows[i].Release.Title }, func(i int) int64 { return rows[i].Release.Size }, func(i int) string { return rows[i].Hash() })
	out := make([]browseCopies, len(ids))
	for n, g := range ids {
		lead := rows[g[0]]
		if len(g) > 1 {
			var names []string
			for _, i := range g {
				out[n].copies = append(out[n].copies, rows[i])
				names = append(names, rows[i].Release.Indexers()...)
				lead.Release.Seeders = max(lead.Release.Seeders, rows[i].Release.Seeders)
				lead.Release.NoSeeders = lead.Release.NoSeeders && rows[i].Release.NoSeeders
				if l := rows[i].Release.Leechers; l != nil && (lead.Release.Leechers == nil || *l > *lead.Release.Leechers) {
					lead.Release.Leechers = l
				}
			}
			lead.Release.AlsoOn = slices.DeleteFunc(slices.Compact(names[1:]), func(n string) bool { return n == lead.Release.Indexer })
		}
		out[n].lead = lead
	}
	cmpRows := browseCompare(key, desc)
	slices.SortStableFunc(out, func(a, b browseCopies) int { return cmpRows(a.lead, b.lead) })
	return out
}

func compareFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// browseCat tells whether a release is a film (Torznab 2000-2999) or a show
// (5000-5999), by its categories. When they say nothing, only «Altro»
// (8000-8999) or none known, as for a site that has one category for
// everything, its name does: a season or an episode is a show, the rest a film
// (message 606, 1). Music, books and programs are neither.
func browseCat(rel indexer.Release) (film, show bool) {
	other := false
	for _, c := range rel.Categories {
		switch {
		case c >= 2000 && c <= 2999:
			film = true
		case c >= 5000 && c <= 5999:
			show = true
		case c >= 1000 && c <= 7999:
			other = true
		}
	}
	if film || show || other {
		return film, show
	}
	show = release.Parse(rel.Title).TV
	return !show, show
}

var catNames = map[int]string{1: "Console", 2: "Film", 3: "Audio", 4: "PC", 5: "Serie", 6: "XXX", 7: "Libri", 8: "Altro"}

// catLabel names the first standard category of a release; "" when it has none.
func catLabel(cats []int) string {
	for _, c := range cats {
		if n, ok := catNames[c/1000]; ok && c < 9000 {
			return n
		}
	}
	return ""
}

func catTitle(cats []int) string {
	parts := make([]string, len(cats))
	for i, c := range cats {
		parts[i] = strconv.Itoa(c)
	}
	return strings.Join(parts, ", ")
}

// ageText is how long ago a release was published, short.
func ageText(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", max(int(d.Minutes()), 1))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	case d < 60*24*time.Hour:
		n := int(d.Hours() / 24)
		return fmt.Sprintf("%d %s", n, plural(n, "giorno", "giorni"))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%d mesi", int(d.Hours()/24/30))
	}
	n := int(d.Hours() / 24 / 365)
	return fmt.Sprintf("%d %s", n, plural(n, "anno", "anni"))
}

// browsePage is the page «Cerca torrent».
type browsePage struct {
	base
	Q    string
	View *browseView // nil: no search yet
	// Tabs are the searches that are there; CurTab the token of the one the
	// page shows ("" when none), which the close of a tab says to the server.
	Tabs   []browseTab
	CurTab string
}

// browseTab is a search that is there, as the row of tabs shows it.
type browseTab struct {
	Href    string
	Close   string // the token a close of this tab sends
	Label   string
	Scope   string // «S00E03» for the search of a special
	N       int    // results, when the search is over
	HasN    bool
	Current bool
}

// browseTabLabel is the text of a search cut to fit a tab.
func browseTabLabel(text string) string {
	r := []rune(strings.Join(strings.Fields(text), " "))
	if len(r) > 28 {
		return string(r[:27]) + "…"
	}
	return string(r)
}

// browseTabs makes the tabs of the searches that are there; cur is the token
// of the one the page shows.
func (s *Server) browseTabs(cur string) []browseTab {
	var out []browseTab
	for _, j := range s.browse.tabs(s.opt.Now()) {
		t := browseTab{Href: browseParams{token: j.token}.href("cerca-torrent", nil), Close: j.token, Label: browseTabLabel(j.text), Current: j.token == cur}
		if j.scope != nil {
			t.Scope = fmt.Sprintf("S%02dE%02d", j.scope.Season, j.scope.Episode)
		}
		j.mu.Lock()
		if j.done && j.failed == "" {
			t.N, t.HasN = len(j.rows), true
		}
		j.mu.Unlock()
		out = append(out, t)
	}
	return out
}

// curTab is the token of the search a view shows, "" for none.
func curTab(v *browseView) string {
	if v == nil || v.Expired {
		return ""
	}
	return v.Token
}

// browseView is the part of the page that a search fills: the fragment the
// page asks again while the search goes on.
type browseView struct {
	Scope  *browseContext // what the search is for; nil for a free one
	Token  string
	Text   string
	Notice string // why «Scarica» did not work: the red notice above the results
	Action string // where the form of «Scarica» goes: the choices of the page, never the search
	CanGet bool   // there is a client to hand the torrent to: «Scarica» is there
	// CanUse: the search is for a special of a request and there is a service
	// that links torrents: «Usa questa» is there, and goes to UseAction (the
	// choices of the page; the special is the one of the search, never the form's).
	CanUse    bool
	UseAction string
	Expired   bool   // the search is not there any more
	Failed    string // why the search did not work
	Running   bool
	Poll      string
	Chips     []browseChip
	State     browseState
	ListHref  string // the page with these results and these choices, for app.js

	Filters []browseFilter
	Cols    []browseCol
	Rows    []browseRowView
	Shown   int
	Total   int // rows of the category, before the limit
	AllHref string
	Empty   bool
}

// browseState is the line that says how the search goes (message 616), always
// in the same place, over the indexers: one part or two, which on a phone are
// two lines. While the copies are compared it asks for itself, and never for
// the table.
type browseState struct {
	First, Then         string // First "": no line, the search did not work
	FirstBusy, ThenBusy bool
	Poll                string // "" when the copies are not being compared
	New                 string // where the page with the copies joined since is; "" for none
}

// state is that of a page made when had copies were joined.
func (j *browseJob) state(p browseParams, now time.Time, had int) (st browseState) {
	j.mu.Lock()
	defer j.mu.Unlock()
	// One in error or out of time did not answer, now as at the end.
	answered, total := 0, j.asked
	for _, c := range j.chips {
		if !c.Bad {
			answered++
		}
	}
	if total == 0 && j.done {
		total = len(j.chips)
	}
	if !j.done {
		st.First, st.FirstBusy = "Ricerca in corso…", true
		if d := j.until.Sub(now); !j.until.IsZero() && d > 0 {
			st.First = fmt.Sprintf("In coda: parte fra %d s", int(math.Ceil(d.Seconds())))
		} else if answered > 0 {
			st.Then, st.ThenBusy = answeredText(answered, total), true
		}
		return st
	}
	if j.failed != "" {
		return st
	}
	first := answeredText(answered, total)
	st.First = strings.ToUpper(first[:1]) + first[1:]
	switch {
	case j.toComp == 0:
	case j.comparing:
		st.Then, st.ThenBusy = fmt.Sprintf("Confronto le copie: %d di %d…", j.compared, j.toComp), true
		st.Poll = p.href("cerca-torrent/copie", map[string]string{"copie": strconv.Itoa(had)})
	default:
		st.Then = fmt.Sprintf("Copie confrontate: %d di %d.", j.compared, j.toComp)
		if j.joined > had {
			st.New = p.href("cerca-torrent", nil)
		}
	}
	return st
}

// answeredText is "hanno risposto 3 indexer su 6.", with no total when it is
// not known (0).
func answeredText(n, total int) string {
	text := plural(n, "ha", "hanno") + fmt.Sprintf(" risposto %d indexer", n)
	if total > 0 {
		text += fmt.Sprintf(" su %d", total)
	}
	return text + "."
}

type browseFilter struct {
	Key, Label string
	N          int
	Href       string
	Current    bool
}

// browseCol is a column that has at least one value on the page. Narrow:
// not on a phone (the only one is Categoria; the sortable ones stay as the
// links that sort).
type browseCol struct {
	Key, Label string
	Narrow     bool
	Sortable   bool
	Head       sortHead
}

type browseCell struct {
	Key, Text, Title string
	Narrow           bool
}

type browseRowView struct {
	Title    string
	Details  string // the page of the release on its indexer (indexer.DetailsURL); "" = no link
	Sub      string // «anche su …», quality
	Indexer  string
	Score    int
	Tag      string
	Passes   bool
	Key      string // what the form of «Scarica» says of the release (browseKey)
	From     string // the indexer its file is asked of, for the words of the wait (app.js)
	InClient bool   // its hash is in a torrent of the client already
	Line     string // the phone's second line
	More     string // category and grabs: with the line, in the compact view of a wide screen
	Cells    []browseCell
	// Copies are the copies of the release (message 470), the best first;
	// CopiesNote «3 copie» or «2 copie, 2 torrent diversi»; none for a
	// release alone.
	Copies     []browseCopy
	CopiesNote string
}

// browseParams are the choices of the page, taken from the address.
type browseParams struct {
	token, text, cat, sort string
	desc, all              bool
	// What the search is for, asked by the address that starts it (the
	// link of a special): checked by the page (browseScope) and then kept by
	// the search, so it is never part of href.
	reqID           int64
	titleID         int // «titolo=tv:ID»: a show that may have no request; 0 when absent or not valid
	season, episode int
}

func browseParamsOf(q url.Values) browseParams {
	p := browseParams{token: q.Get("lavoro"), text: strings.TrimSpace(q.Get("q")), all: q.Get("tutte") == "1"}
	p.reqID, _ = strconv.ParseInt(q.Get("richiesta"), 10, 64)
	if kind, id, ok := strings.Cut(q.Get("titolo"), ":"); ok && kind == string(tmdb.KindShow) {
		if n, err := strconv.Atoi(id); err == nil && n > 0 {
			p.titleID = n
		}
	}
	p.season, _ = strconv.Atoi(q.Get("stagione"))
	p.episode, _ = strconv.Atoi(q.Get("episodio"))
	switch c := q.Get("cat"); c {
	case "film", "serie":
		p.cat = c
	}
	p.sort, p.desc = browseSortDefault, true
	if i := slices.IndexFunc(browseSorts, func(s browseSort) bool { return s.Key == q.Get("ordina") }); i >= 0 {
		p.sort, p.desc = browseSorts[i].Key, browseSorts[i].Desc
		switch q.Get("verso") {
		case "su":
			p.desc = false
		case "giu":
			p.desc = true
		}
	}
	return p
}

// href is the address of the page of this search with some choices changed:
// set replaces the values, the other choices stay.
func (p browseParams) href(path string, set map[string]string) string {
	v := url.Values{}
	if p.token != "" {
		v.Set("lavoro", p.token)
	}
	if p.text != "" {
		v.Set("q", p.text)
	}
	if p.cat != "" {
		v.Set("cat", p.cat)
	}
	if p.sort != browseSortDefault || !p.desc {
		v.Set("ordina", p.sort)
		v.Set("verso", map[bool]string{true: "giu", false: "su"}[p.desc])
	}
	if p.all {
		v.Set("tutte", "1")
	}
	for k, val := range set {
		if val == "" {
			v.Del(k)
		} else {
			v.Set(k, val)
		}
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

func (s *Server) browseOn() bool { return s.opt.TorrentBrowser != nil }

// browseScope is what the address says the search is for, when it is true.
// With a request: the request exists, it is a show and the special (season 0,
// an episode saved for it) is one of its. With a title (titolo=tv:ID) and no
// request: TMDB has the special in its season 0. A title that has a request by
// now is the request's, if the special is one of its saved episodes. Anything
// else is nil: a free search, with no error, as if the address had no such part.
func (s *Server) browseScope(ctx context.Context, p browseParams) *browseContext {
	if p.season < 0 || p.episode <= 0 {
		return nil
	}
	switch {
	case p.reqID > 0:
		req, err := s.opt.Store.Request(ctx, p.reqID)
		if err != nil {
			return nil
		}
		return s.requestScope(ctx, req, p.season, p.episode)
	case p.titleID > 0:
		return s.titleScope(ctx, p.titleID, p.season, p.episode)
	}
	return nil
}

// requestScope is the context of an episode of a request, nil unless the
// request is a show and the episode is one of its saved episodes.
func (s *Server) requestScope(ctx context.Context, req store.Request, season, episode int) *browseContext {
	if req.Kind != string(tmdb.KindShow) || !s.savedEpisode(ctx, req.ID, season, episode) {
		return nil
	}
	label := fmt.Sprintf("%s — S%02dE%02d", req.Title, season, episode)
	if season == 0 {
		label += " (speciale)"
	}
	return &browseContext{RequestID: req.ID, Season: season, Episode: episode, Label: label, Original: req.OriginalLanguage, Italian: requests.ItalianTitles(req)}
}

// savedEpisode says whether the episode is one of the episodes saved for the request.
func (s *Server) savedEpisode(ctx context.Context, requestID int64, season, episode int) bool {
	eps, err := s.opt.Store.Episodes(ctx, requestID)
	return err == nil && slices.ContainsFunc(eps, func(e store.Episode) bool { return e.Season == season && e.Episode == episode })
}

// browseTMDBWait is how long the address of a title waits for TMDB to say the
// special is there: a search never waits longer for it.
const browseTMDBWait = 5 * time.Second

// titleScope is the context of an episode (a special, or one of a season) of a
// show asked by title. TMDB is read first, with no lock held; a title that has
// a request is the request's.
func (s *Server) titleScope(ctx context.Context, id, season, episode int) *browseContext {
	tctx, cancel := context.WithTimeout(ctx, browseTMDBWait)
	defer cancel()
	sd, err := s.opt.TMDB.Season(tctx, id, season)
	if err != nil || !slices.ContainsFunc(sd.Episodes, func(e tmdb.Episode) bool { return e.Number == episode }) {
		return nil
	}
	show, err := s.opt.TMDB.Show(tctx, id)
	if err != nil {
		return nil
	}
	req, err := s.opt.Store.RequestByTMDB(ctx, string(tmdb.KindShow), id)
	switch {
	case err == nil:
		return s.requestScope(ctx, req, season, episode)
	case errors.Is(err, store.ErrNotFound):
		label := fmt.Sprintf("%s — S%02dE%02d", show.Title, season, episode)
		if season == view.SpecialsNumber {
			label += " (speciale)"
		}
		return &browseContext{Kind: string(tmdb.KindShow), TMDBID: id, Season: season, Episode: episode, Label: label, Original: show.OriginalLanguage, Italian: []string{show.Title, show.OriginalTitle}}
	}
	return nil
}

// browseEpisodeHref is the same for an episode of any season of a request.
func browseEpisodeHref(requestID int64, season, episode int, text string) string {
	v := url.Values{}
	v.Set("q", text)
	v.Set("richiesta", strconv.FormatInt(requestID, 10))
	v.Set("stagione", strconv.Itoa(season))
	v.Set("episodio", strconv.Itoa(episode))
	return "cerca-torrent?" + v.Encode()
}

// browseTitleHref is the address of the search of an episode of a show that
// may have no request: the same page, with the show as «tv:ID».
func browseTitleHref(tmdbID, season, episode int, text string) string {
	v := url.Values{}
	v.Set("q", text)
	v.Set("titolo", fmt.Sprintf("%s:%d", tmdb.KindShow, tmdbID))
	v.Set("stagione", strconv.Itoa(season))
	v.Set("episodio", strconv.Itoa(episode))
	return "cerca-torrent?" + v.Encode()
}

// browsePageHandler is «Cerca torrent»: the page; with a text it starts the
// search and answers at once, the part with the results asks for itself.
func (s *Server) browsePageHandler(w http.ResponseWriter, r *http.Request) {
	if !s.browseOn() {
		s.notFound(w, r)
		return
	}
	p := browseParamsOf(r.URL.Query())
	page := browsePage{base: s.pageBase(r, "Cerca torrent", "cercatorrent"), Q: p.text}
	switch {
	case p.token != "":
		page.View = s.browseView(r.Context(), p)
		if !page.View.Expired {
			page.Q = page.View.Text
		}
	case p.text != "":
		j, err := s.startBrowse(p.text, s.browseScope(r.Context(), p))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p.token = j.token
		page.View = s.browseView(r.Context(), p)
	default:
		// From the menu: the last search as it was, not searched again.
		if lp, ok := s.browse.lastSearch(s.opt.Now()); ok {
			page.View = s.browseView(r.Context(), lp)
			page.Q = page.View.Text
		}
	}
	page.CurTab = curTab(page.View)
	page.Tabs = s.browseTabs(page.CurTab)
	s.render(w, http.StatusOK, "cercatorrent", "", page)
}

// browseClose is the × of a tab: the search is cancelled and forgotten at
// once. The page goes on with the search it was on (corrente), or, if that
// was the one closed, with the last one that is left, or the empty form.
func (s *Server) browseClose(w http.ResponseWriter, r *http.Request) {
	if !s.browseOn() {
		s.notFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	token, cur := r.PostForm.Get("lavoro"), r.PostForm.Get("corrente")
	if token == "" {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	s.browse.closeTab(token)
	to := "cerca-torrent"
	if cur != "" && cur != token {
		if _, ok := s.browse.get(cur, s.opt.Now()); ok {
			to = browseParams{token: cur}.href("cerca-torrent", nil)
		}
	}
	redirect(w, r, to)
}

// browseClear is «Pulisci»: the last search is cancelled and forgotten, and
// the page is the empty form again.
func (s *Server) browseClear(w http.ResponseWriter, r *http.Request) {
	if !s.browseOn() {
		s.notFound(w, r)
		return
	}
	s.browse.clear()
	redirect(w, r, "cerca-torrent")
}

// browseFragment is the part of the page with the results, asked again by
// the page while the search goes on.
func (s *Server) browseFragment(w http.ResponseWriter, r *http.Request) {
	if !s.browseOn() {
		s.notFound(w, r)
		return
	}
	p := browseParamsOf(r.URL.Query())
	if p.token == "" {
		s.failWith(w, r, http.StatusBadRequest, "Manca la ricerca.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, http.StatusOK, "cercatorrent", "trovati", s.browseView(r.Context(), p))
}

// browseCopiesFragment is how the comparison of the copies goes, asked again
// by the page while it goes on.
func (s *Server) browseCopiesFragment(w http.ResponseWriter, r *http.Request) {
	if !s.browseOn() {
		s.notFound(w, r)
		return
	}
	p := browseParamsOf(r.URL.Query())
	had, _ := strconv.Atoi(r.URL.Query().Get("copie"))
	var n browseState
	now := s.opt.Now()
	if j, ok := s.browse.get(p.token, now); ok {
		n = j.state(p, now, had)
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, http.StatusOK, "cercatorrent", "ctcopie", n)
}

// browseView builds what the page shows of a search with the choices p.
func (s *Server) browseView(ctx context.Context, p browseParams) *browseView {
	now := s.opt.Now()
	j, ok := s.browse.get(p.token, now)
	if !ok {
		return &browseView{Expired: true, Text: p.text}
	}
	j.mu.Lock()
	rows := slices.Clone(j.rows)
	chips := slices.Clone(j.chips)
	done, failed, joined := j.done, j.failed, j.joined
	j.mu.Unlock()

	p.text = j.text
	s.browse.remember(p)
	v := &browseView{Token: j.token, Text: j.text, Scope: j.scope, Failed: failed, Running: !done, Chips: chips}
	if !done {
		v.Poll = p.href("cerca-torrent/risultati", nil)
	}
	v.State, v.ListHref = j.state(p, now, joined), p.href("cerca-torrent", nil)

	var film, show []requests.BrowseRow
	for _, r := range rows {
		f, sh := browseCat(r.Release)
		if f {
			film = append(film, r)
		}
		if sh {
			show = append(show, r)
		}
	}
	v.Filters = []browseFilter{
		{"", "Tutto", len(rows), p.href("cerca-torrent", map[string]string{"cat": "", "tutte": ""}), p.cat == ""},
		{"film", "Film", len(film), p.href("cerca-torrent", map[string]string{"cat": "film", "tutte": ""}), p.cat == "film"},
		{"serie", "Serie", len(show), p.href("cerca-torrent", map[string]string{"cat": "serie", "tutte": ""}), p.cat == "serie"},
	}
	switch p.cat {
	case "film":
		rows = film
	case "serie":
		rows = show
	}
	groups := browseGroups(rows, p.sort, p.desc)
	v.Total = len(groups)
	if !p.all && len(groups) > browsePageRows {
		groups = groups[:browsePageRows]
		v.AllHref = p.href("cerca-torrent", map[string]string{"tutte": "1"})
	}
	rows = make([]requests.BrowseRow, len(groups))
	for i, g := range groups {
		rows[i] = g.lead
	}
	v.Shown = len(rows)
	v.Empty = len(rows) == 0
	var have func(r requests.BrowseRow) bool
	if c := s.opt.Downloads; c != nil {
		v.CanGet = true
		v.Action = p.href("cerca-torrent/scarica", map[string]string{"lavoro": "", "tutte": ""})
		if len(rows) > 0 {
			// One reading for the whole page, shared with the others (a
			// failed one: the button is there, and the client says the rest).
			if items, err := s.dlSnap.get(ctx, c.Items, false); err == nil {
				have = func(r requests.BrowseRow) bool { return hasHash(items, r.Hash()) }
			}
		}
	}
	if j.scope.usable() && s.opt.Adopter != nil {
		v.CanUse = true
		v.UseAction = p.href("cerca-torrent/usa", map[string]string{"lavoro": "", "tutte": ""})
	}
	v.Cols, v.Rows = browseTable(rows, p, now, have)
	for i, g := range groups {
		if len(g.copies) < 2 {
			continue
		}
		rv := &v.Rows[i]
		var hashes []string
		for _, c := range g.copies {
			rel := c.Release
			hashes = append(hashes, c.Hash())
			cv := browseCopy{Title: rel.Title, Details: indexer.DetailsURL(rel.Details, ""), Indexer: view.IndexerNames(rel.Indexers()), Seeders: seedersText(rel.Seeders, rel.NoSeeders),
				Key: browseKey(rel), From: view.IndexerNames([]string{rel.Indexer}), Passes: c.Passes, InClient: have != nil && have(c)}
			if rel.Size > 0 {
				cv.Size = view.BytesText(rel.Size)
			}
			rv.InClient = rv.InClient || cv.InClient
			rv.Copies = append(rv.Copies, cv)
		}
		rv.CopiesNote = view.CopiesNote(len(g.copies), view.CopyTorrents(hashes))
	}
	return v
}

// hasHash reports whether one of the torrents has a hash, "" for not known.
func hasHash(items []view.DownloadItem, hash string) bool {
	return hash != "" && slices.ContainsFunc(items, func(it view.DownloadItem) bool { return it.T.Has(hash) })
}

// browseCopy is one copy of a group of the table, with its own buttons.
type browseCopy struct {
	Title, Details, Indexer, Size, Seeders string
	Key, From                              string
	Passes, InClient                       bool
}

// browseKey is what the form of «Scarica» says of a release: its hash when
// it has one, otherwise a digest of its ID (the GUID of Prowlarr is a link
// with the key in it, and must not be written in the page).
func browseKey(rel indexer.Release) string {
	id := rel.ID()
	if download.ValidHash(id) {
		return strings.ToLower(id)
	}
	sum := sha256.Sum256([]byte(id))
	return "x" + hex.EncodeToString(sum[:16])
}

// browseTable makes the columns that have a value on the page and the rows
// with their cells.
func browseTable(rows []requests.BrowseRow, p browseParams, now time.Time, have func(requests.BrowseRow) bool) ([]browseCol, []browseRowView) {
	if len(rows) == 0 {
		return nil, nil
	}
	has := map[string]bool{"nome": true, "punti": true, "seeder": true}
	for _, r := range rows {
		rel := r.Release
		has["leecher"] = has["leecher"] || rel.Leechers != nil
		has["grabs"] = has["grabs"] || rel.Grabs != nil
		has["dim"] = has["dim"] || rel.Size > 0
		has["eta"] = has["eta"] || !rel.Published.IsZero()
		has["cat"] = has["cat"] || catLabel(rel.Categories) != ""
		has["indexer"] = has["indexer"] || rel.Indexer != ""
	}
	var cols []browseCol
	add := func(key string) {
		if !has[key] {
			return
		}
		c := browseCol{Key: key}
		if i := slices.IndexFunc(browseSorts, func(s browseSort) bool { return s.Key == key }); i >= 0 {
			bs := browseSorts[i]
			c.Label, c.Sortable = bs.Label, true
			c.Head = browseHead(bs, p)
		} else {
			c.Label, c.Narrow = "Categoria", true // the only column that is not sorted
		}
		cols = append(cols, c)
	}
	for _, k := range []string{"nome", "punti", "seeder", "leecher", "grabs", "dim", "eta", "cat", "indexer"} {
		add(k)
	}
	dash := "—"
	out := make([]browseRowView, len(rows))
	for i, r := range rows {
		rel := r.Release
		rv := browseRowView{Title: rel.Title, Details: indexer.DetailsURL(rel.Details, ""), Score: r.Score, Tag: r.Tag, Passes: r.Passes, Key: browseKey(rel), From: view.IndexerNames([]string{rel.Indexer})}
		rv.InClient = have != nil && have(r)
		var sub []string
		if g := view.IndexerGroups(rel.Indexers()); len(g) > 0 {
			rv.Indexer = g[0]
			if len(g) > 1 {
				sub = append(sub, "anche su "+strings.Join(g[1:], ", "))
			}
		}
		if r.Quality != "" {
			q := r.Quality
			if r.Codec != "" {
				q += " · " + r.Codec
			}
			sub = append(sub, q)
		}
		rv.Sub = strings.Join(sub, " · ")
		leech, grabs, size, age, ageTitle := dash, dash, dash, dash, ""
		if rel.Leechers != nil {
			leech = strconv.Itoa(*rel.Leechers)
		}
		if rel.Grabs != nil {
			grabs = strconv.Itoa(*rel.Grabs)
		}
		if rel.Size > 0 {
			size = view.BytesText(rel.Size)
		}
		if !rel.Published.IsZero() {
			age = ageText(max(now.Sub(rel.Published), 0))
			ageTitle = rel.Published.Local().Format("02/01/2006 15:04")
		}
		cat, catT := dash, catTitle(rel.Categories)
		if l := catLabel(rel.Categories); l != "" {
			cat = l
		}
		values := map[string]browseCell{
			"seeder":  {Text: seedersText(rel.Seeders, rel.NoSeeders)},
			"leecher": {Text: leech},
			"grabs":   {Text: grabs},
			"dim":     {Text: size},
			"eta":     {Text: age, Title: ageTitle},
			"cat":     {Text: cat, Title: catT},
			"indexer": {Text: orDash(rel.Indexer)},
		}
		for _, c := range cols {
			if cell, ok := values[c.Key]; ok {
				cell.Key, cell.Narrow = c.Key, c.Narrow
				rv.Cells = append(rv.Cells, cell)
			}
		}
		// The second line of a phone.
		line := []string{"S " + seedersText(rel.Seeders, rel.NoSeeders)}
		if rel.Leechers != nil {
			line = append(line, "L "+strconv.Itoa(*rel.Leechers))
		}
		if rel.Size > 0 {
			line = append(line, size)
		}
		if !rel.Published.IsZero() {
			line = append(line, age)
		}
		if rel.Indexer != "" {
			line = append(line, rel.Indexer)
		}
		rv.Line = strings.Join(line, " · ")
		// What the compact view of a wide screen shows besides the line of a phone: the columns it hides that the line has not (category, grabs).
		var more []string
		if cat != dash {
			more = append(more, cat)
		}
		if rel.Grabs != nil {
			more = append(more, strconv.Itoa(*rel.Grabs)+" grabs")
		}
		rv.More = strings.Join(more, " · ")
		out[i] = rv
	}
	return cols, out
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// browseHead is the heading of a column with the address of its sort.
func browseHead(bs browseSort, p browseParams) sortHead {
	h := sortHead{Key: bs.Key, Label: bs.Label, Desc: bs.Desc, AriaSort: "none"}
	verso := map[bool]string{true: "giu", false: "su"}[bs.Desc]
	if bs.Key == p.sort {
		h.Current, h.Desc = true, p.desc
		h.AriaSort = map[bool]string{true: "descending", false: "ascending"}[p.desc]
		verso = map[bool]string{true: "su", false: "giu"}[p.desc] // the click turns it round
	}
	h.Href = p.href("cerca-torrent", map[string]string{"ordina": bs.Key, "verso": verso, "tutte": ""})
	return h
}

// browseDownload is «Scarica»: the file of a release of the search goes to
// the client as «Aggiungi torrent» does it, with no request: the torrent
// stays among the orphans of the Download page. The form says only the search
// and the release (browseKey); the release is looked for in the search, so
// that no address of the indexers is ever asked of the browser.
func (s *Server) browseDownload(w http.ResponseWriter, r *http.Request) {
	c := s.opt.Downloads
	if c == nil || !s.browseOn() {
		s.notFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p := browseParamsOf(r.URL.Query())
	p.token = r.PostForm.Get("lavoro")
	key := r.PostForm.Get("release")
	if p.token == "" || key == "" {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	var row requests.BrowseRow
	j, found := s.browse.get(p.token, s.opt.Now())
	if found {
		row, found = j.row(key)
	}
	if !found {
		// The search is gone, or the release is not in it any more.
		s.browseAgain(w, r, p, "")
		return
	}
	rel := row.Release
	if row.ReadHash != "" {
		// Read already, by the click before or by the comparison of the
		// copies: a torrent that is there is not asked of the site again.
		ictx, icancel := context.WithTimeout(r.Context(), downloadsTimeout)
		items, err := s.dlSnap.get(ictx, c.Items, true)
		icancel()
		if err == nil && hasHash(items, row.ReadHash) {
			s.toDownloads(w, r)
			return
		}
	}

	_, limit := s.chooseLimit()
	fctx, cancel := context.WithTimeout(r.Context(), limit)
	asked := time.Now()
	payload, err := s.opt.TorrentBrowser.Fetch(fctx, rel)
	fetched := time.Since(asked).Round(time.Millisecond)
	cancel()
	if err == nil && len(payload.Torrent) == 0 && payload.Magnet == "" {
		err = &requests.FetchError{Indexer: rel.Indexer, Err: errors.New("empty answer")}
	}
	if err != nil {
		if r.Context().Err() != nil {
			return // the browser is gone
		}
		s.log.Warn("torrent not fetched for «Scarica»", "release", rel.Title, "indexer", rel.Indexer, "err", err)
		msg, ok := view.FetchMessage(err)
		if !ok {
			msg = err.Error()
			if !errors.Is(err, requests.ErrNoIndexer) {
				msg, _ = userMessage(err)
			}
		}
		s.browseAgain(w, r, p, "«"+rel.Title+"» non è stato scaricato: "+msg)
		return
	}
	// Known from now on, also if the client does not take it.
	j.learnFrom(key, payload)
	var opts download.AddOptions
	if len(payload.Torrent) > 0 {
		name := strings.NewReplacer("/", "_", "\\", "_").Replace(rel.Title)
		opts.Files = append(opts.Files, download.TorrentFile{Name: name + ".torrent", Data: payload.Torrent})
	} else {
		opts.URLs = append(opts.URLs, payload.Magnet)
	}
	actx, acancel := context.WithTimeout(r.Context(), 20*time.Second)
	err = c.AddManual(actx, opts)
	acancel()
	if err != nil {
		s.log.Warn("downloads: add from the free search", "release", rel.Title, "indexer", rel.Indexer, "err", err)
		s.browseAgain(w, r, p, "«"+rel.Title+"» non è stato aggiunto: "+actionError(err))
		return
	}
	s.log.Info("torrent added from the free search", "release", rel.Title, "indexer", rel.Indexer, "fetched_in", fetched.String())
	s.dlSnap.forget()
	s.forgetOrphans()
	s.toDownloads(w, r)
}

// toDownloads sends the browser to the Download page after «Scarica».
func (s *Server) toDownloads(w http.ResponseWriter, r *http.Request) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", root(r)+"download")
		return
	}
	redirect(w, r, "download")
}

// browseAgain answers a «Scarica» that did not end in a download with the
// page of the same search, as it was (its choices come with the form), and
// with the red notice when there is one; with no notice the search is gone.
func (s *Server) browseAgain(w http.ResponseWriter, r *http.Request, p browseParams, notice string) {
	s.browseAgainWith(w, r, p, notice, http.StatusBadGateway)
}

// browseAgainWith is browseAgain with the status of the answer when there is
// a notice (a refusal of the choice is not a failure of the gateway).
func (s *Server) browseAgainWith(w http.ResponseWriter, r *http.Request, p browseParams, notice string, status int) {
	v := s.browseView(r.Context(), p)
	if notice == "" {
		v.Expired = true
		status = http.StatusGone
	}
	v.Notice = notice
	q := p.text
	if v.Text != "" {
		q = v.Text
	}
	if isHTMX(r) {
		w.Header().Set("HX-Replace-Url", p.href("cerca-torrent", nil))
	}
	w.Header().Set("Cache-Control", "no-store")
	cur := curTab(v)
	s.render(w, status, "cercatorrent", "", browsePage{base: s.pageBase(r, "Cerca torrent", "cercatorrent"), Q: q, View: v, Tabs: s.browseTabs(cur), CurTab: cur})
}

// browseUse is «Usa questa» of «Cerca torrent» for a search made for a special
// of a request, or of a show that had no request (then planned as a title,
// PlanAdoptForTitle; if it has a request by now, the request's when the special
// is one of its saved episodes, else a 409): the file of the release goes to the plan of linking a torrent
// to that special, shown and confirmed as every other (showPlan, linkConfirm),
// and nothing is sent or changed until the confirmation. The form says only the
// search and the release (and «accetta» for a release below MIN_SCORE): the
// request and the special are the ones the search was made for, never what
// the browser sends back. A search that was for no special has no «Usa questa»
// (404). The name of a release that says another episode is refused, and the
// refusal has no «anyway» (requests.ChosenFromBrowse).
func (s *Server) browseUse(w http.ResponseWriter, r *http.Request) {
	if !s.browseOn() {
		s.notFound(w, r)
		return
	}
	ad, ok := s.adopter(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	p := browseParamsOf(r.URL.Query())
	p.token = r.PostForm.Get("lavoro")
	key := r.PostForm.Get("release")
	if p.token == "" || key == "" {
		s.failWith(w, r, http.StatusBadRequest, "Modulo non valido.")
		return
	}
	j, ok := s.browse.get(p.token, s.opt.Now())
	if !ok {
		s.browseAgain(w, r, p, "") // the search is gone
		return
	}
	scope := j.scope
	if !scope.usable() {
		s.notFound(w, r)
		return
	}
	row, found := j.row(key)
	if !found {
		s.browseAgain(w, r, p, "") // the release is not in the search any more
		return
	}

	target := requests.AdoptTarget{Season: scope.Season, Episodes: []int{scope.Episode}}
	if scope.Season == view.SpecialsNumber {
		target.Kind = requests.TargetSpecial
	}
	chosen, err := requests.ChosenFromBrowse(row, target, r.PostForm.Get("accetta") != "")
	if err != nil {
		s.browseAgainWith(w, r, p, "«"+row.Release.Title+"» non si può usare: "+view.AdoptErrorText(err), http.StatusConflict)
		return
	}
	// A search made for a title with no request: it may have one by now (made
	// from another page). The special is then the request's, if it is one of
	// its saved episodes; otherwise nothing is fetched or planned.
	reqID := scope.RequestID
	if scope.forTitle() {
		req, err := s.opt.Store.RequestByTMDB(r.Context(), scope.Kind, scope.TMDBID)
		switch {
		case err == nil:
			if !s.savedEpisode(r.Context(), req.ID, scope.Season, scope.Episode) {
				what := "questa puntata"
				if scope.Season == view.SpecialsNumber {
					what = "questo speciale"
				}
				s.browseAgainWith(w, r, p, "Il titolo ora ha una richiesta e "+what+" non ne fa parte: riparti dalla pagina del titolo.", http.StatusConflict)
				return
			}
			reqID = req.ID
		case !errors.Is(err, store.ErrNotFound):
			s.fail(w, r, err)
			return
		}
	}
	_, limit := s.chooseLimit()
	fctx, cancel := context.WithTimeout(r.Context(), limit)
	payload, err := s.opt.TorrentBrowser.Fetch(fctx, row.Release)
	cancel()
	if err == nil && len(payload.Torrent) == 0 && payload.Magnet == "" {
		err = &requests.FetchError{Indexer: row.Release.Indexer, Err: errors.New("empty answer")}
	}
	if err != nil {
		if r.Context().Err() != nil {
			return // the browser is gone
		}
		s.log.Warn("torrent not fetched for «Usa questa» of the free search", "release", row.Release.Title, "indexer", row.Release.Indexer, "err", err)
		msg, ok := view.FetchMessage(err)
		if !ok {
			msg = err.Error()
			if !errors.Is(err, requests.ErrNoIndexer) {
				msg, _ = userMessage(err)
			}
		}
		s.browseAgain(w, r, p, "«"+row.Release.Title+"» non è stato scaricato: "+msg)
		return
	}
	j.learnFrom(key, payload) // also if the plan is refused, or not confirmed
	pctx, pcancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer pcancel()
	var plan requests.AdoptPlan
	if reqID > 0 {
		plan, err = ad.PlanAdopt(pctx, requests.AdoptRequest{By: requests.ByPerson, RequestID: reqID, Payload: &payload, Target: &target, Chosen: chosen})
	} else {
		// A show with no request: planned as it would be made (a request of
		// specials only); the confirmation makes it, with the grab.
		plan, err = ad.PlanAdoptForTitle(pctx, requests.AdoptTitleRequest{By: requests.ByPerson, Title: requests.TitleRef{Kind: tmdb.KindShow, TMDBID: scope.TMDBID}, Payload: &payload, Target: &target, Chosen: chosen})
	}
	if err == nil || errors.Is(err, requests.ErrAdoptCovered) {
		// The title of the indexer said nothing wrong; the torrent itself
		// may. The plan is dropped, never kept for a confirmation.
		if werr := requests.CheckBrowsedPlan(plan, target); werr != nil {
			s.browseAgainWith(w, r, p, "«"+row.Release.Title+"» non si può usare: "+view.AdoptErrorText(werr), http.StatusConflict)
			return
		}
	}
	if isHTMX(r) && (err == nil || errors.Is(err, requests.ErrAdoptCovered)) {
		// The plan is a new page of the history, under the address of the
		// search it was chosen from (not of a list of releases): Back shows
		// the search again.
		w.Header().Set("HX-Push-Url", p.href("cerca-torrent", map[string]string{"tutte": ""}))
	}
	s.showPlan(w, r, plan, err)
}
