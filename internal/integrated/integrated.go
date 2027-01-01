// Package integrated is the Indexer of the embedded engine of definitions
// (M7): the indexers of the table indexers, each searched with its
// definition (def_yaml) by internal/cardigann, behind a challenge solver
// when the site needs one.
//
// The table is read at every search: an indexer added, enabled, disabled or
// changed by a command while serve runs counts from the next search.
package integrated

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/solver"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Options configure a Set.
type Options struct {
	Store         *store.Store
	SolverURL     string        // FLARESOLVERR_URL of the environment, under the one of the settings (solverNow); "" is no solver (a challenge is an error)
	Timeout       time.Duration // INDEXER_TIMEOUT: each request, unless the indexer has its own
	SearchTimeout time.Duration // SEARCH_TIMEOUT: a whole search on every indexer
	Trackers      []string      // MAGNET_TRACKERS
	Suffix        string        // added to the names of the indexers: indexer.EmbeddedSuffix with INDEXERS=both
	Prefer        indexer.Prefer
	Log           *slog.Logger
	// Sealer seals the download links of the releases (indexer.Clean) and
	// opens them in Download; nil leaves them in clear (tests).
	Sealer *indexer.Sealer
	// LocalDir is the folder of the own definitions (DATA_DIR/indexer): an
	// indexer of one whose file is not the one confirmed does not search.
	LocalDir string
	// TookFile is where the duration of the last search of each indexer is
	// kept (TookFile of the data folder); "" keeps nothing. The rows not
	// whole of that search go beside it (rowsFile).
	TookFile string
	// LoginFile is where the state of the logins is kept (LoginFile of the
	// data folder); "" keeps it in the Set.
	LoginFile string
	// Sweep removes from the table what other solvers than the one in force
	// got (forgetOthers): serve only. A command, whose environment can have
	// another solver than the one of serve, does not use them and leaves them.
	Sweep bool
	// Only, when set, searches that indexer alone, enabled or not (a test
	// search of the command line).
	Only int64
}

// Set is the Indexer of the indexers of the table. It is safe for
// concurrent use.
type Set struct {
	opts Options

	logins *loginStates
	// secured has the definitions the log already told of, for a link in http
	// asked in https: once in the life of the Set.
	secured sync.Map

	mu    sync.Mutex // held also while an engine is built: one for each indexer, so one login
	built map[int64]*built

	sweepMu  sync.Mutex // of the two below (forgetOthers)
	swept    bool
	sweptFor string
}

type built struct {
	key string
	eng *cardigann.Engine
}

// localSites is AllowLocalSites.
var localSites atomic.Bool

// AllowLocalSites lets the definitions of the catalog reach the local
// network until the end of the test t: the sites of the tests are on
// loopback. Nothing of the program calls it.
func AllowLocalSites(t interface{ Cleanup(func()) }) {
	localSites.Store(true)
	t.Cleanup(func() { localSites.Store(false) })
}

// New returns a Set. It reads nothing yet.
func New(opts Options) *Set {
	if opts.Timeout <= 0 {
		opts.Timeout = indexer.DefaultRequestTimeout
	}
	if opts.SearchTimeout <= 0 {
		opts.SearchTimeout = indexer.DefaultSearchTimeout
	}
	if opts.Prefer == "" {
		opts.Prefer = indexer.PreferMagnet
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	log := opts.Log
	return &Set{opts: opts, built: map[int64]*built{}, logins: openLoginStates(opts.LoginFile, func(msg string, err error) { log.Warn(msg, "err", err) })}
}

// Name implements indexer.Indexer.
func (s *Set) Name() string { return "integrato" }

// timeout is the limit of each request of ix.
func (s *Set) timeout(ix store.Indexer) time.Duration {
	if ix.Timeout > 0 {
		return ix.Timeout
	}
	return s.opts.Timeout
}

// engine gives the engine of ix, made again when the row changed or the
// user started again (restartLogin). Searches at once share one: building
// it asks nothing to the network.
func (s *Set) engine(ctx context.Context, ix store.Indexer) (*cardigann.Engine, error) {
	// The row again, after the epoch: with credentials saved since it was read,
	// the old ones would be tried as of now, and their refusal would stop the
	// new ones. Saved after this, they come with an epoch of their own.
	epoch := s.logins.get(ix.DefID).Epoch
	ix, err := s.opts.Store.FindIndexer(ctx, strconv.FormatInt(ix.ID, 10))
	if err != nil {
		return nil, err
	}
	if why := LocalChanged(s.opts.LocalDir, ix); why != "" {
		return nil, errors.New(why)
	}
	addr, err := s.solverNow(ctx, s.opts.Store)
	if err != nil {
		return nil, err
	}
	if s.opts.Sweep {
		s.forgetOthers(ctx, addr)
	}
	settings, _ := json.Marshal(ix.Settings)
	key := strings.Join([]string{ix.DefSHA, ix.BaseURL, string(settings), ix.Solver, s.timeout(ix).String(),
		strconv.Itoa(epoch), addr}, "|")
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.built[ix.ID]; b != nil && b.key == key {
		return b.eng, nil
	}
	eng, err := s.build(ctx, ix, epoch, addr, nil)
	if err != nil {
		return nil, err // not kept: it can be of the database, or of who gave up
	}
	s.built[ix.ID] = &built{key: key, eng: eng}
	return eng, nil
}

// build makes the engine of ix; epoch is the one of its logins now
// (loginState), addr the solver in force (solverNow). The cookies of its solver are those of the
// table; for a row not saved yet (a test before it is added, ix.ID 0) the
// table is not read nor written, and what the solver gets goes to keep.
func (s *Set) build(ctx context.Context, ix store.Indexer, epoch int, addr string, keep *solved) (*cardigann.Engine, error) {
	def, err := cardigann.Parse(ix.DefYAML)
	if err != nil {
		return nil, fmt.Errorf("definizione salvata non più leggibile: %w", err)
	}
	if def.ID != ix.DefID {
		return nil, fmt.Errorf("definizione salvata di %s, non di %s", def.ID, ix.DefID)
	}
	timeout := s.timeout(ix)
	cl := &solver.Client{Always: ix.Solver == store.SolverAlways}
	if ix.Solver != store.SolverNever && addr != "" {
		cl.Solver = &solver.FlareSolverr{URL: addr, MaxTimeout: timeout}
	}
	var private []string
	if ix.Origin == "local" {
		private = def.Links // an own definition reaches the local network at its links
	}
	publicOnly := !localSites.Load()
	if publicOnly {
		cl.Check = func(ctx context.Context, u *url.URL) error { return cardigann.CheckPublic(ctx, u, private) }
	}
	opts := cardigann.Options{
		PublicOnly: publicOnly, PrivateLinks: private,
		BaseURL: ix.BaseURL, Settings: ix.Settings, Trackers: s.opts.Trackers, Timeout: timeout, LoginState: s.loginState(ix, epoch),
		OnSecured: func() {
			if _, told := s.secured.LoadOrStore(ix.DefID, true); !told {
				// The name, never the link: a key can be in it.
				s.opts.Log.Info("a link in http of a site in https is asked in https", "indexer", ix.Name)
			}
		},
		Wrap: func(d cardigann.Doer) cardigann.Doer { cl.Base = d; return cl },
	}
	if ix.ID == 0 {
		if keep != nil {
			cl.OnSolved = keep.add
			opts.OnSession = keep.session
		}
	} else {
		session, err := s.hooks(ctx, ix, addr, cl)
		if err != nil {
			return nil, err
		}
		opts.Session, opts.OnSession = session, s.saveSession(ix, epoch)
	}
	eng, err := cardigann.New(def, opts)
	if err != nil {
		return nil, err
	}
	return eng, nil
}

// hooks gives cl the cookies the solver addr got for ix, from the table, and keeps there what it
// gets or forgets; it returns the cookies of the session of the login, kept
// apart (cardigann.SessionHost).
func (s *Set) hooks(ctx context.Context, ix store.Indexer, addr string, cl *solver.Client) (map[string][]*http.Cookie, error) {
	cookies, err := s.opts.Store.IndexerCookies(ctx, ix.ID)
	if err != nil {
		return nil, err
	}
	session := map[string][]*http.Cookie{}
	for host, c := range cookies {
		if h, ok := strings.CutPrefix(host, cardigann.SessionHost("")); ok {
			session[h] = c.Cookies
			continue
		}
		if !s.ofSolver(c, addr) {
			continue
		}
		cl.Seed(host, c.Cookies, c.UserAgent)
	}
	cl.OnSolved, cl.OnCleared = s.solverHooks(ix.ID, ix.Name, addr)
	return session, nil
}

// saveSession keeps in the table the cookies of a login of ix that worked,
// unless the user started again since the epoch of the engine: they are of
// the credentials of before.
func (s *Set) saveSession(ix store.Indexer, epoch int) func(map[string][]*http.Cookie) {
	id, log := ix.ID, s.opts.Log.With("indexer", ix.Name)
	return func(m map[string][]*http.Cookie) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.logins.change(ix.DefID, func(r *loginRecord) {
			if r.Epoch != epoch {
				return
			}
			for host, cs := range m {
				if err := s.opts.Store.SaveIndexerCookies(ctx, id, cardigann.SessionHost(host), store.SolverCookies{Cookies: cs, SolvedAt: time.Now()}); err != nil {
					log.Warn("cookies of the login not saved", "host", host, "err", err)
				}
			}
		})
	}
}

// Search implements indexer.Indexer.
func (s *Set) Search(ctx context.Context, q indexer.Query) ([]indexer.Release, []indexer.Status, error) {
	return s.SearchEach(ctx, q, nil)
}

// ErrNoIndexers is a search with no indexer of the table enabled.
var ErrNoIndexers = indexer.ErrNoneActive

// SearchEach implements indexer.Each: every enabled indexer at once, the
// text searches of q one after the other on each.
func (s *Set) SearchEach(ctx context.Context, q indexer.Query, each func(rs []indexer.Release, st indexer.Status)) ([]indexer.Release, []indexer.Status, error) {
	rows, err := s.opts.Store.Indexers(ctx)
	if err != nil {
		return nil, nil, err
	}
	var on []store.Indexer
	for _, ix := range rows {
		if (s.opts.Only == 0 && ix.Enabled) || ix.ID == s.opts.Only {
			on = append(on, ix)
		}
	}
	if len(on) == 0 {
		return nil, nil, ErrNoIndexers
	}
	ctx, cancel := context.WithTimeout(ctx, s.opts.SearchTimeout)
	defer cancel()
	indexer.TellAsked(ctx, len(on))
	results := make([][]indexer.Release, len(on))
	statuses := make([]indexer.Status, len(on))
	var eachMu sync.Mutex
	var wg sync.WaitGroup
	for i, ix := range on {
		wg.Go(func() {
			start := time.Now()
			results[i], statuses[i] = s.searchOne(ctx, ix, q)
			statuses[i].Elapsed = time.Since(start)
			ids := map[string]bool{}
			for _, r := range results[i] {
				ids[r.ID()] = true
			}
			statuses[i].Distinct = len(ids)
			s.record(ix, statuses[i])
			if each != nil {
				eachMu.Lock()
				defer eachMu.Unlock()
				each(results[i], statuses[i])
			}
		})
	}
	wg.Wait()
	var all []indexer.Release
	for _, rs := range results {
		all = append(all, rs...)
	}
	return indexer.Merge(all, statuses), statuses, nil
}

// record keeps how the search of ix went.
func (s *Set) record(ix store.Indexer, st indexer.Status) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg := ""
	switch {
	case st.Timeout > 0:
		msg = st.TimeoutText()
	case len(st.Errors) > 0:
		msg = indexer.HideSecrets(st.Errors[0].Error(), secretValues(ix))
	}
	if err := s.opts.Store.RecordIndexerSearch(ctx, ix.ID, time.Now(), st.OK(), st.Distinct, msg); err != nil {
		s.opts.Log.Warn("result of the search of the indexer not saved", "indexer", ix.Name, "err", err)
	}
	if err := recordTook(s.opts.TookFile, ix.ID, st.Elapsed); err != nil {
		s.opts.Log.Warn("duration of the search of the indexer not saved", "indexer", ix.Name, "err", err)
	}
}

// fullPage is how many rows make a full answer when the definition does not say
// how many it asks for.
const fullPage = 50

// idSearch is the search by ID of q, made before the texts (message 593, 3):
// one ID, the first the definition takes, and no text, which would narrow it;
// for a show with no season and no episode, so that the packs of several
// seasons are there too. One ID alone: a site joins those it gets, and a
// release that lacks one of them would be left out. ok is false for a search
// typed by hand, a special, and a definition that takes none or needs a text.
func idSearch(eng *cardigann.Engine, q indexer.Query, cats []int) (by cardigann.Query, label string, ok bool) {
	if strings.TrimSpace(q.Text) != "" || q.TV && q.Season <= 0 {
		return by, "", false
	}
	base := cardigann.Query{TV: q.TV, Categories: cats}
	tmdb, imdb, tvdb := base, base, base
	tmdb.TMDBID, imdb.IMDbID, tvdb.TVDBID = q.TMDBID, q.IMDbID, q.TVDBID
	for _, c := range []struct {
		q     cardigann.Query
		label string
	}{{tmdb, fmt.Sprintf("tmdbid=%d", q.TMDBID)}, {imdb, "imdbid=" + q.IMDbID}, {tvdb, fmt.Sprintf("tvdbid=%d", q.TVDBID)}} {
		if eng.CanSearchByID(c.q) {
			return c.q, c.label, true
		}
	}
	return by, "", false
}

func (s *Set) searchOne(ctx context.Context, ix store.Indexer, q indexer.Query) ([]indexer.Release, indexer.Status) {
	name := ix.Name + s.opts.Suffix
	st := indexer.Status{Indexer: name}
	eng, err := s.engine(ctx, ix)
	if err != nil {
		st.Errors = append(st.Errors, err)
		return nil, st
	}
	cats := []int{2000}
	if q.TV {
		cats = []int{5000}
	}
	type ask struct {
		q     cardigann.Query
		label string
		byID  bool
	}
	var plan []ask
	marker := indexer.Marker(q)
	for _, text := range indexer.TextQueries(q) {
		plan = append(plan, ask{cardigann.Query{Keywords: text, Marker: marker, TV: q.TV, Categories: cats}, fmt.Sprintf("q=%q", text), false})
	}
	byID, idLabel, hasID := idSearch(eng, q, cats)
	if hasID {
		plan = slices.Insert(plan, 0, ask{byID, idLabel, true})
	}
	st.Planned = len(plan)
	secrets := secretValues(ix)
	tr := &cardigann.Trace{}
	ctx = cardigann.WithTrace(ctx, tr)
	defer func() { s.recordRows(ix, tr.RowCount()) }()
	var out []indexer.Release
	idAnswered, fromID, fromText := false, map[string]bool{}, map[string]bool{}
	for i := 0; i < len(plan); i++ {
		start, had := time.Now(), tr.RowsRead()
		rs, err := eng.Search(ctx, plan[i].q)
		err = hideErr(err, secrets)
		valid := 0
		for _, r := range rs {
			if r.Title == "" || (r.DownloadURL == "" && r.MagnetURL == "") {
				st.Dropped = append(st.Dropped, indexer.Dropped{Title: r.Title, Reason: indexer.DropInvalid})
				continue
			}
			r.Indexer = name
			r = indexer.Clean(r, secrets, s.seal())
			out = append(out, r)
			valid++
			if plan[i].byID {
				fromID[r.ID()] = true
			} else {
				fromText[r.ID()] = true
			}
		}
		st.Queries = append(st.Queries, indexer.QueryStatus{Params: plan[i].label, Items: len(rs), Elapsed: time.Since(start), Err: err})
		st.Items += len(rs)
		st.Releases += valid
		if err == nil {
			st.Done++
			idAnswered = idAnswered || plan[i].byID
			// A full answer to the ID of a show may have left the season out:
			// it is asked for too, in the place of the last text, so that a
			// search never costs more than one request more (message 593, 3).
			if hasID && i == 0 && len(plan) > 2 && tr.RowsRead()-had >= cmp.Or(eng.PageRows(), fullPage) && q.TV && eng.Declares(byID, "season") {
				one := byID
				one.Season = q.Season
				if !eng.SameSearch(byID, one) {
					plan = slices.Insert(plan[:len(plan)-1], 1, ask{one, fmt.Sprintf("%s season=%d", idLabel, q.Season), true})
				}
			}
			continue
		}
		var ne net.Error
		switch {
		case ctx.Err() != nil:
			st.Timeout, st.SearchTimedOut = s.opts.SearchTimeout, true
		case errors.As(err, &ne) && ne.Timeout():
			st.Timeout = s.timeout(ix)
		default:
			st.Errors = append(st.Errors, err)
			var le *cardigann.LoginError
			var we *cardigann.LoginWaitError
			if !errors.Is(err, solver.ErrChallenge) && !errors.As(err, &le) && !errors.As(err, &we) {
				continue
			}
		}
		break // timed out, a challenge not passed, a login refused: the next would go the same way
	}
	if idAnswered {
		only := 0
		for id := range fromID {
			if !fromText[id] {
				only++
			}
		}
		st.OnlyByID = &only
	}
	return out, st
}

// seal is the function of Clean: nil without a Sealer.
func (s *Set) seal() func(string) string {
	if s.opts.Sealer == nil {
		return nil
	}
	return s.opts.Sealer.Seal
}

// secretValues are the values of the secret settings of ix (Secret), for
// Clean; none when the definition is not readable (it does not search).
func secretValues(ix store.Indexer) []string {
	def, err := cardigann.Parse(ix.DefYAML)
	if err != nil {
		return nil
	}
	var out []string
	for _, st := range def.Settings {
		if v := ix.Settings[st.Name]; v != "" && Secret(st) {
			out = append(out, v)
		}
	}
	return out
}

// hiddenError is an error whose text went through indexer.HideSecrets: the
// error itself is still there for errors.Is and errors.As.
type hiddenError struct {
	text string
	err  error
}

func (e *hiddenError) Error() string { return e.text }
func (e *hiddenError) Unwrap() error { return e.err }

// hideErr is err with its text cleaned of addresses and of the values of
// secrets; err itself when there is nothing to hide.
func hideErr(err error, secrets []string) error {
	if err == nil {
		return nil
	}
	if text := indexer.HideSecrets(err.Error(), secrets); text != err.Error() {
		return &hiddenError{text: text, err: err}
	}
	return err
}

// Download implements indexer.Indexer. The links of r are opened here
// (Sealer), and only here: the link in clear goes to the engine and nowhere
// else, and an error says neither an address nor a secret of the row
// (hideErr, in fetch).
func (s *Set) Download(ctx context.Context, r indexer.Release) (indexer.Payload, error) {
	var err error
	sealed := indexer.Sealed(r.DownloadURL)
	if r.DownloadURL, err = s.opts.Sealer.Open(r.DownloadURL); err != nil {
		return indexer.Payload{}, fmt.Errorf("download %q: %w", r.Title, err)
	}
	if r.MagnetURL, err = s.opts.Sealer.Open(r.MagnetURL); err != nil {
		return indexer.Payload{}, fmt.Errorf("download %q: %w", r.Title, err)
	}
	if r.MagnetURL != "" && !strings.HasPrefix(r.MagnetURL, "magnet:") {
		// Never one of ours: an address of Prowlarr that gives the magnet.
		if r.MagnetURL = ""; r.DownloadURL == "" {
			return indexer.Payload{}, fmt.Errorf("download %q: %w", r.Title, indexer.ErrOtherSource)
		}
	}
	if s.opts.Prefer == indexer.PreferMagnet && r.MagnetURL != "" {
		if _, err := indexer.MagnetInfoHash(r.MagnetURL); err == nil {
			return indexer.Payload{Magnet: r.MagnetURL}, nil
		}
	}
	fetchErr := errors.New("no download link")
	if r.DownloadURL != "" {
		pl, err := s.fetch(ctx, r, sealed)
		if err == nil {
			return pl, nil
		}
		fetchErr = err
	}
	if r.MagnetURL != "" {
		return indexer.Payload{Magnet: r.MagnetURL, TorrentErr: fetchErr}, nil
	}
	return indexer.Payload{}, fmt.Errorf("download %q: %w", r.Title, fetchErr)
}

// fetch reads the download link of r with the engine of its indexer: a
// magnet, or the .torrent. sealed: the link was, so it is one of ours.
func (s *Set) fetch(ctx context.Context, r indexer.Release, sealed bool) (indexer.Payload, error) {
	name := strings.TrimSuffix(r.Indexer, indexer.EmbeddedSuffix)
	rows, err := s.opts.Store.Indexers(ctx)
	if err != nil {
		return indexer.Payload{}, err
	}
	for _, ix := range rows {
		if ix.Name != name {
			continue
		}
		pl, err := s.fetchFrom(ctx, ix, r, sealed)
		return pl, hideErr(err, secretValues(ix))
	}
	if !sealed {
		return indexer.Payload{}, indexer.ErrOtherSource // an indexer only Prowlarr has
	}
	return indexer.Payload{}, fmt.Errorf("indexer %s: %w", name, store.ErrNoIndexer)
}

// fetchFrom is fetch once the row of the indexer is found. A link that is not
// of the site is one saved from Prowlarr, whose indexers can have the same
// names: nothing is asked for it, not even a login.
func (s *Set) fetchFrom(ctx context.Context, ix store.Indexer, r indexer.Release, sealed bool) (indexer.Payload, error) {
	eng, err := s.engine(ctx, ix)
	if err != nil {
		return indexer.Payload{}, err
	}
	if !sealed && !eng.Owns(r.DownloadURL) {
		return indexer.Payload{}, indexer.ErrOtherSource
	}
	magnet, torrent, err := eng.Get(ctx, r.DownloadURL)
	if err != nil {
		return indexer.Payload{}, err
	}
	if magnet != "" {
		if _, err := indexer.MagnetInfoHash(magnet); err != nil {
			return indexer.Payload{}, err
		}
		return indexer.Payload{Magnet: magnet}, nil
	}
	return indexer.Payload{Torrent: torrent}, nil
}
