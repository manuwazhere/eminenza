package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The real scheduler, the real service and the real import together, with a
// site, a TMDB and a downloader in memory.

type fileSim struct {
	name string
	eps  []int // of the season 1, really
	gib  float64
}

type relSim struct {
	title  string
	hash   string
	files  []fileSim
	size   int64
	seeds  int
	data   []byte
	magnet bool
	noHash bool // the site does not tell the hash
	dead   bool // it never gets data
	noMeta bool // its metadata never come
	noFile int  // how many times the site does not give its file
	gone   bool // not on the site any more
}

type torSim struct {
	download.Torrent
	files []download.File
	rel   *relSim
	known bool
}

type clientSim struct {
	w     *worldSim
	ts    []*torSim
	added []string       // titles, in order
	fail  map[string]int // the next n calls of a kind fail
	del   []string
}

var errDownSim = errors.New("the service does not answer")

func (c *clientSim) failing(kind string) bool {
	if c.w.hook(kind) {
		return true
	}
	if c.fail[kind] > 0 {
		c.fail[kind]--
		return true
	}
	return false
}

func (c *clientSim) find(ids ...string) *torSim {
	for _, t := range c.ts {
		if t.Has(ids...) {
			return t
		}
	}
	return nil
}

func (c *clientSim) Add(cx context.Context, o download.AddOptions) error {
	if cx.Err() != nil {
		return cx.Err()
	}
	if c.failing("add") {
		return errDownSim
	}
	hash, magnet := "", false
	if len(o.Files) > 0 {
		h, err := indexer.TorrentInfoHash(o.Files[0].Data)
		if err != nil {
			return err
		}
		hash = h
	} else {
		h, err := indexer.MagnetInfoHash(o.URLs[0])
		if err != nil {
			return err
		}
		hash, magnet = h, true
	}
	r := c.w.byHash(hash)
	if r == nil {
		return fmt.Errorf("no release with the hash %s", hash)
	}
	if c.find(hash) != nil {
		return download.ErrRejected
	}
	t := &torSim{Torrent: download.Torrent{Hash: hash, Name: r.title, State: download.StateMeta, SavePath: c.w.downloads(), Size: r.size}, rel: r}
	c.ts = append(c.ts, t)
	c.added = append(c.added, r.title)
	if !magnet {
		c.metadata(t)
	}
	c.w.hook("add done")
	return nil
}

func (c *clientSim) metadata(t *torSim) {
	if t.known {
		return
	}
	t.known, t.State, t.Availability = true, download.StateActive, 2
	t.ContentPath = filepath.Join(c.w.downloads(), t.rel.title)
	for _, f := range t.rel.files {
		t.files = append(t.files, download.File{Name: t.rel.title + "/" + f.name, Size: int64(f.gib * (1 << 30)), Wanted: true})
	}
	if t.rel.dead {
		t.State, t.Availability = download.StateStalled, 0.3
	}
}

func (c *clientSim) complete(t *torSim) {
	c.metadata(t)
	for i, f := range t.rel.files {
		p := filepath.Join(c.w.downloads(), t.rel.title, filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			c.w.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(fmt.Sprintf("%v %s", f.eps, t.rel.title)), 0o644); err != nil {
			c.w.t.Fatal(err)
		}
		t.files[i].Progress = 1
	}
	t.Progress, t.State = 1, download.StateActive
}

func (c *clientSim) List(cx context.Context) ([]download.Torrent, error) {
	if cx.Err() != nil {
		return nil, cx.Err()
	}
	if c.failing("list") {
		return nil, errDownSim
	}
	var out []download.Torrent
	for _, t := range c.ts {
		out = append(out, t.Torrent)
	}
	return out, nil
}

func (c *clientSim) Get(cx context.Context, hash string) (download.Torrent, error) {
	if cx.Err() != nil {
		return download.Torrent{}, cx.Err()
	}
	if c.failing("get") {
		return download.Torrent{}, errDownSim
	}
	if t := c.find(hash); t != nil {
		return t.Torrent, nil
	}
	return download.Torrent{}, download.ErrNoTorrent
}

func (c *clientSim) Files(cx context.Context, hash string) ([]download.File, error) {
	if cx.Err() != nil {
		return nil, cx.Err()
	}
	if c.failing("files") {
		return nil, errDownSim
	}
	if t := c.find(hash); t != nil {
		return slices.Clone(t.files), nil
	}
	return nil, download.ErrNoTorrent
}

func (c *clientSim) Delete(cx context.Context, hash string, files bool) error {
	if cx.Err() != nil {
		return cx.Err()
	}
	if c.failing("delete") {
		return errDownSim
	}
	t := c.find(hash)
	if t == nil {
		return download.ErrNoTorrent
	}
	c.ts = slices.DeleteFunc(c.ts, func(o *torSim) bool { return o == t })
	c.del = append(c.del, t.rel.title)
	if files && t.ContentPath != "" {
		os.RemoveAll(t.ContentPath)
	}
	c.w.hook("delete done")
	return nil
}

type siteSim struct{ w *worldSim }

func (s *siteSim) Name() string { return "sito" }

func (s *siteSim) Search(cx context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	if cx.Err() != nil {
		return nil, nil, cx.Err()
	}
	s.w.searches = append(s.w.searches, fmt.Sprintf("S%02dE%02d", q.Season, q.Episode))
	if s.w.cl.failing("search") {
		return nil, nil, errDownSim
	}
	var out []indexer.Release
	for _, r := range s.w.site {
		if r.gone {
			continue
		}
		x := indexer.Release{Indexer: "sito", Title: r.title, GUID: "http://sito/" + r.hash[:12], InfoHash: r.hash, Size: r.size, Seeders: r.seeds, DownloadURL: "http://sito/dl/" + r.hash}
		if r.noHash {
			x.InfoHash = ""
		}
		out = append(out, x)
	}
	return out, []indexer.Status{{Indexer: "sito", Planned: 1, Done: 1}}, nil
}

func (s *siteSim) Download(cx context.Context, x indexer.Release) (indexer.Payload, error) {
	if cx.Err() != nil {
		return indexer.Payload{}, cx.Err()
	}
	for _, r := range s.w.site {
		if "http://sito/dl/"+r.hash != x.DownloadURL {
			continue
		}
		if r.noFile > 0 {
			r.noFile--
			return indexer.Payload{}, errDownSim
		}
		if s.w.cl.failing("file") {
			return indexer.Payload{}, errDownSim
		}
		if r.magnet {
			return indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.hash}, nil
		}
		return indexer.Payload{Torrent: r.data}, nil
	}
	return indexer.Payload{}, errors.New("no such release")
}

type tmdbSim struct {
	w       *worldSim
	show    tmdb.Show
	seasons map[int]tmdb.Season
}

func (m *tmdbSim) err() error {
	if m.w.cl.failing("tmdb") {
		return errDownSim
	}
	return nil
}
func (m *tmdbSim) Movie(context.Context, int) (tmdb.Movie, error) {
	return tmdb.Movie{}, tmdb.ErrNotFound
}
func (m *tmdbSim) Show(context.Context, int) (tmdb.Show, error) { return m.show, m.err() }
func (m *tmdbSim) Season(cx context.Context, _, n int) (tmdb.Season, error) {
	if err := cmp.Or(cx.Err(), m.err()); err != nil {
		return tmdb.Season{}, err
	}
	sd := m.seasons[n]
	sd.Episodes = slices.Clone(sd.Episodes)
	return sd, nil
}
func (m *tmdbSim) SeasonIn(ctx context.Context, id, n int, _ string) (tmdb.Season, error) {
	return m.Season(ctx, id, n)
}
func (m *tmdbSim) EpisodeGroups(context.Context, int) ([]tmdb.GroupSummary, error) {
	return nil, m.err()
}
func (m *tmdbSim) EpisodeGroup(context.Context, string) (tmdb.EpisodeGroup, error) {
	return tmdb.EpisodeGroup{}, tmdb.ErrNotFound
}

type worldSim struct {
	t        *testing.T
	root     string
	st       *store.Store
	clock    time.Time
	site     []*relSim
	cl       *clientSim
	tm       *tmdbSim
	svc      *requests.Service
	sc       *Scheduler
	req      store.Request
	im       *library.Importer
	searches []string
	log      io.Writer

	// What goes wrong, and when: at the call n of a step (hook).
	mode   string // "", "crash" (the process dies), "stop" (its context is canceled), "error" (that call of a service fails)
	at, n  int
	ctx    context.Context
	cancel context.CancelFunc
	last   string // the kind of the call it went wrong at
}

// hook is called before every call of a service, after those that do
// something, and whenever the database dates what it writes.
func (w *worldSim) hook(kind string) (fails bool) {
	service := kind != "clock"
	if w.mode == "" || w.mode == "error" && !service {
		return false
	}
	w.n++
	if w.n != w.at {
		return false
	}
	w.last = kind
	switch w.mode {
	case "crash":
		runtime.Goexit()
	case "stop":
		w.cancel()
	case "error":
		return !strings.HasSuffix(kind, " done")
	}
	return false
}

// goesWrong does a step in which something goes wrong at the call at, and
// starts the process again when it died or was stopped. It returns how many
// calls there were.
func (w *worldSim) goesWrong(mode string, at int, step func()) (calls int) {
	w.mode, w.at, w.n, w.last = mode, at, 0, ""
	w.ctx, w.cancel = context.WithCancel(context.Background())
	end := make(chan struct{})
	go func() {
		defer close(end)
		step()
	}()
	<-end
	calls, w.mode = w.n, ""
	w.cancel()
	w.ctx = context.Background()
	if mode == "crash" || mode == "stop" {
		w.restart()
	}
	return calls
}

// restart is another process on the same database, the first one gone.
func (w *worldSim) restart() {
	w.st.Close()
	st, err := store.OpenExisting(filepath.Join(w.root, "eminenza.db"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.st = st
	w.st.SetClock(w.dbClock)
	w.start()
}

func (w *worldSim) dbClock() time.Time {
	w.hook("clock")
	return w.clock
}

// newWorldSim is a followed show whose season 1 has n episodes, one a week, the
// first aired of which came out; the request is made through the service.
func newWorldSim(t *testing.T, n, aired int, follow bool) *worldSim {
	t.Helper()
	w := &worldSim{t: t, root: t.TempDir(), clock: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), log: io.Discard}
	if os.Getenv("LOGSim") != "" {
		w.log = os.Stderr
	}
	w.ctx = context.Background()
	w.st = storetest.OpenAt(t, filepath.Join(w.root, "eminenza.db"))
	t.Cleanup(func() { w.st.Close() })
	w.st.SetClock(w.dbClock)
	w.cl = &clientSim{w: w, fail: map[string]int{}}
	first := w.clock.AddDate(0, 0, -7*(aired-1)-2)
	sd := tmdb.Season{Number: 1, AirDate: first}
	for i := 1; i <= n; i++ {
		sd.Episodes = append(sd.Episodes, tmdb.Episode{Number: i, AirDate: first.AddDate(0, 0, 7*(i-1)), Runtime: 50, Name: titlesSim[i-1]})
	}
	w.tm = &tmdbSim{w: w, seasons: map[int]tmdb.Season{1: sd}, show: tmdb.Show{Details: tmdb.Details{ID: 8, Title: "Serie Finta", OriginalTitle: "Serie Finta", OriginalLanguage: "it", Year: first.Year()},
		EpisodeRuntime: 50, NumberOfSeasons: 1, Status: "Returning Series", Seasons: []tmdb.SeasonSummary{{Number: 1, EpisodeCount: n, AirDate: first}}}}
	naming, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	w.im = &library.Importer{MoviesDir: filepath.Join(w.root, "movies"), TVDir: filepath.Join(w.root, "series"), Naming: naming, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w.start()
	var opts []requests.CreateOption
	if follow {
		opts = append(opts, requests.Follow())
	}
	if w.req, _, err = w.svc.Create(ctx, tmdb.KindShow, 8, []int{1}, opts...); err != nil {
		t.Fatal(err)
	}
	return w
}

var titlesSim = []string{"Il pilota", "La fuga", "Il ritorno", "La resa", "Il segreto", "Il finale", "La tempesta", "Il viaggio", "La promessa", "Il confine"}

// start is a process on the database: the first, or the one after a restart.
func (w *worldSim) start() {
	profile, err := scoring.Load("", 1)
	if err != nil {
		w.t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(w.log, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}))
	now := func() time.Time { return w.clock }
	w.svc = &requests.Service{Store: w.st, TMDB: w.tm, Indexer: &siteSim{w}, Torrents: w.cl, Profile: profile, StallAfter: 6 * time.Hour, CheckEvery: 5 * time.Minute, SeekRetry: 30 * time.Minute,
		SendMaxAge: 6 * time.Hour, Library: w.im, SavePath: w.downloads(), AddedWait: []time.Duration{time.Microsecond}, Now: now, Log: log}
	pol := schedule.Policy{Delay: 0, Fast: 6 * time.Hour, FastFor: 72 * time.Hour, DailyFor: 14 * 24 * time.Hour, GiveUp: 90 * 24 * time.Hour, Retry: 30 * time.Minute}
	w.sc = &Scheduler{Store: w.st, TMDB: w.tm, Items: w.svc, Absolute: w.svc, Episode: pol, Movie: pol, MaxPerTick: 3, MetadataTTL: 24 * time.Hour, RefreshStalled: 24 * time.Hour, Now: now, Log: log}
	w.sc.Seeking = w.svc.Seeking
	w.svc.SendFailed, w.svc.PackNotFetched = w.sc.SendFailed, w.sc.PackNotFetched
}

func (w *worldSim) downloads() string { return filepath.Join(w.root, "downloads") }

func (w *worldSim) byHash(h string) *relSim {
	for _, r := range w.site {
		if strings.EqualFold(r.hash, h) {
			return r
		}
	}
	return nil
}

func torrentSim(name string, files []fileSim) []byte {
	var b strings.Builder
	b.WriteString("d8:announce3:foo4:infod5:filesl")
	for _, f := range files {
		fmt.Fprintf(&b, "d6:lengthi%de4:pathl", int64(f.gib*(1<<30)))
		for _, part := range strings.Split(f.name, "/") {
			fmt.Fprintf(&b, "%d:%s", len(part), part)
		}
		b.WriteString("ee")
	}
	fmt.Fprintf(&b, "e4:name%d:%see", len(name), name)
	return []byte(b.String())
}

// offer puts a release on the site.
func (w *worldSim) offer(title string, files []fileSim) *relSim {
	r := &relSim{title: title, files: files, seeds: 10, data: torrentSim(title, files)}
	for _, f := range files {
		r.size += int64(f.gib * (1 << 30))
	}
	h, err := indexer.TorrentInfoHash(r.data)
	if err != nil {
		w.t.Fatal(err)
	}
	r.hash = h
	w.site = append(w.site, r)
	return r
}

// named are files S01Exx with the episodes first to last, one each.
func namedSim(first, last int) (out []fileSim) {
	for e := first; e <= last; e++ {
		out = append(out, fileSim{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, 1})
	}
	return out
}

func (w *worldSim) check() requests.CheckReport {
	rep, err := w.svc.Check(w.ctx, false)
	if err != nil && !errors.Is(err, errDownSim) && w.ctx.Err() == nil {
		w.t.Fatalf("Check: %v", err)
	}
	return rep
}

func (w *worldSim) tick() Report {
	rep, err := w.sc.Tick(w.ctx, false)
	if err != nil && !errors.Is(err, errDownSim) && w.ctx.Err() == nil {
		w.t.Fatalf("Tick: %v", err)
	}
	return rep
}

// pass lets n periods of 5 minutes pass: a look at the downloads, a round of
// the searches and a look again, as serve does.
func (w *worldSim) pass(n int) {
	for range n {
		w.clock = w.clock.Add(5 * time.Minute)
		w.check()
		w.tick()
		w.check()
	}
}

// hours lets some hours pass, a round each half.
func (w *worldSim) hours(n int) {
	for range 2 * n {
		w.clock = w.clock.Add(25 * time.Minute)
		w.pass(1)
	}
}

// meta gives the metadata to the magnets that have them.
func (w *worldSim) meta() {
	for _, t := range w.cl.ts {
		if !t.known && !t.rel.noMeta {
			w.cl.metadata(t)
		}
	}
}

// arrive completes every download that gets data; a magnet says its files first,
// and a round looks at them.
func (w *worldSim) arrive() {
	w.meta()
	w.check()
	for _, t := range slices.Clone(w.cl.ts) {
		if t.Progress < 1 && !t.rel.dead && !t.rel.noMeta {
			w.cl.complete(t)
		}
	}
	w.check()
	w.check()
}

func (w *worldSim) grabs() []store.Grab {
	gs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	return gs
}

func (w *worldSim) grab(group string) store.Grab {
	w.t.Helper()
	for _, g := range w.grabs() {
		if strings.HasSuffix(g.Title, "-"+group) {
			return g
		}
	}
	w.t.Fatalf("no download of %s", group)
	return store.Grab{}
}

func (w *worldSim) states() map[int]store.State {
	items, err := w.st.Items(ctx, w.req.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[int]store.State{}
	for _, it := range items {
		if it.Season == 1 {
			out[it.Episode] = it.State
		}
	}
	return out
}

// library is the group each episode of the library comes from, by what is
// really in its file: "1A 2A 4B"; an episode whose file is another is "3A!4".
func (w *worldSim) library() string {
	var out []string
	err := filepath.WalkDir(w.im.TVDir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		real, title, _ := strings.Cut(string(b), "] ")
		group := title[strings.LastIndex(title, "-")+1:]
		for _, e := range requests.ImportedEpisodes(store.Import{Season: 1, Dest: p}) {
			s := fmt.Sprintf("%d%s", e, group)
			if !slices.Contains(strings.Fields(strings.TrimPrefix(real, "[")), fmt.Sprint(e)) {
				s += "!" + strings.TrimPrefix(real, "[")
			}
			out = append(out, s)
		}
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// groups are the groups sent, in order.
func (w *worldSim) groups() string {
	var out []string
	for _, t := range w.cl.added {
		out = append(out, t[strings.LastIndex(t, "-")+1:])
	}
	return strings.Join(out, " ")
}

func (w *worldSim) dump() string {
	var b strings.Builder
	for _, g := range w.grabs() {
		fmt.Fprintf(&b, "\n  %d %s E%d %s %s gives %v pending %v note %q", g.ID, g.Title, g.Episode, g.Method, g.State, g.Gives, g.RemovePending, g.Note)
	}
	rows, _ := w.st.Schedules(ctx, w.req.ID)
	for _, r := range rows {
		fmt.Fprintf(&b, "\n  row E%d %s next in %s attempts %d last %q %q", r.Episode, r.State, r.NextAt.Sub(w.clock).Round(time.Minute), r.Attempts, r.LastResult, r.LastNote)
	}
	items, _ := w.st.Items(ctx, w.req.ID)
	for _, it := range items {
		fmt.Fprintf(&b, "\n  item E%d %s %q", it.Episode, it.State, it.Note)
	}
	return b.String()
}
