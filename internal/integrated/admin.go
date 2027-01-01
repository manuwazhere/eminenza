package integrated

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// ProbeText is what a test search looks for: one word that every general
// site has many releases of (esito 441 §B2).
const ProbeText = "2024"

// ProbeShown is how many titles of a test search are kept to be shown.
const ProbeShown = 3

// Probe is how a test search went.
type Probe struct {
	Count   int      // releases with a title and a link
	Titles  []string // the first ProbeShown of them
	Elapsed time.Duration
}

// ErrProbeEmpty is a test search that worked and found nothing: the
// indexer is not added, since nothing says it searches.
var ErrProbeEmpty = errors.New("la ricerca di prova non ha trovato niente")

// AddOptions are the choices of an indexer being added.
type AddOptions struct {
	BaseURL string        // one of the links of the definition; "" is the first
	Timeout time.Duration // each request; 0 is INDEXER_TIMEOUT
	Solver  string        // store.SolverAuto when empty
	// Origin is where the definition comes from: "catalog" (when empty) or
	// "local", an own definition (LocalDir).
	Origin string
	// Settings are the values of the settings of the definition (the
	// credentials of a login among them); the missing ones take the default.
	Settings map[string]string
	// DefSHA is the version of the definition the person saw, with its domain
	// and its hosts: another one gets nothing (ErrOtherDefinition). "" is any.
	DefSHA string
}

// ErrOtherDefinition: the definition is not the one of the form any more, so
// what was typed in it goes nowhere.
var ErrOtherDefinition = errors.New("la definizione è cambiata da quando hai aperto la pagina: guarda di nuovo dominio, host e impostazioni")

// Admin is what the Indexer page does with the catalog and the table of
// the indexers. It holds no lock while it waits for a site or the source of
// the catalog: two actions on the same indexer at once end as the store
// orders them, the last write wins.
type Admin struct {
	Set     *Set
	DataDir string
	Fetch   catalog.FetchOptions // the source of the catalog (INDEXER_CATALOG_URL, INDEXER_CATALOG_TIMEOUT)
	Now     func() time.Time     // time.Now when nil

	adminLocks
}

func (a *Admin) store() *store.Store { return a.Set.opts.Store }

// DefaultTimeout is INDEXER_TIMEOUT, the timeout of an indexer without its own.
func (a *Admin) DefaultTimeout() time.Duration { return a.Set.opts.Timeout }

// Catalog reads the catalog of the data folder (catalog.ErrNoCatalog when
// it was never downloaded).
func (a *Admin) Catalog() ([]catalog.Item, error) { return catalog.Load(a.DataDir) }

// FetchCatalog downloads the catalog into the data folder. The caller holds
// serve.lock (serve does).
func (a *Admin) FetchCatalog(ctx context.Context) (catalog.FetchResult, error) {
	return catalog.Fetch(ctx, a.Fetch, a.DataDir)
}

// Indexers lists the table.
func (a *Admin) Indexers(ctx context.Context) ([]store.Indexer, error) {
	return a.store().Indexers(ctx)
}

// Add adds the definition id of the catalog after a test search that found
// something: an unsupported definition, a domain that is not one of its
// links, a search that fails or finds nothing leave the table as it was. The
// cookies the solver got in the test are kept for the indexer.
func (a *Admin) Add(ctx context.Context, id string, opts AddOptions) (store.Indexer, Probe, error) {
	origin := opts.Origin
	if origin == "" {
		origin = "catalog"
	}
	var data []byte
	var sha string
	switch origin {
	case "catalog":
		d, entry, err := catalog.Definition(a.DataDir, id)
		if err != nil {
			return store.Indexer{}, Probe{}, err
		}
		data, sha = d, entry.SHA
	case "local":
		d, err := a.LocalDefinition(id)
		if err != nil {
			return store.Indexer{}, Probe{}, err
		}
		data, sha = d, catalog.BlobSHA(d)
	default:
		return store.Indexer{}, Probe{}, fmt.Errorf("origine %q: want catalog or local", origin)
	}
	if opts.DefSHA != "" && !strings.EqualFold(opts.DefSHA, sha) {
		return store.Indexer{}, Probe{}, ErrOtherDefinition
	}
	if v := catalog.Classify(data); !v.Supported() {
		return store.Indexer{}, Probe{}, fmt.Errorf("definizione %s non supportata (%s): %s", id, v.Tier, v.Reason)
	}
	def, err := cardigann.Parse(data)
	if err != nil {
		return store.Indexer{}, Probe{}, err
	}
	if opts.BaseURL != "" && !slices.Contains(def.Links, opts.BaseURL) {
		return store.Indexer{}, Probe{}, fmt.Errorf("dominio %q: non è uno di quelli della definizione", opts.BaseURL)
	}
	if opts.Solver == "" {
		opts.Solver = store.SolverAuto
	}
	switch opts.Solver {
	case store.SolverAuto, store.SolverAlways, store.SolverNever:
	default:
		return store.Indexer{}, Probe{}, fmt.Errorf("solver %q: want auto, always or never", opts.Solver)
	}
	if opts.Timeout < 0 {
		return store.Indexer{}, Probe{}, errors.New("timeout sotto zero")
	}
	settings, err := MergeSettings(def, nil, opts.Settings)
	if err != nil {
		return store.Indexer{}, Probe{}, err
	}
	if def.ID != id {
		return store.Indexer{}, Probe{}, fmt.Errorf("la definizione è di %s, non di %s", def.ID, id)
	}
	ix := store.Indexer{DefID: def.ID, Origin: origin, Schema: catalog.Schema, DefSHA: sha, DefYAML: data, Name: def.Name,
		BaseURL: opts.BaseURL, Settings: settings, Enabled: true, Solver: opts.Solver, Timeout: opts.Timeout}
	if _, err := a.store().FindIndexer(ctx, def.ID); err == nil {
		return store.Indexer{}, Probe{}, fmt.Errorf("add indexer %s: %w", def.ID, store.ErrIndexerExists)
	}
	if def.Login != nil {
		if err := a.Set.loginByHand(ix.DefID); err != nil {
			return store.Indexer{}, Probe{}, err
		}
	}
	// What an indexer of this definition left, or a try before this one, says
	// nothing of these settings; only the count of the logins stays.
	epoch := 0
	a.Set.logins.change(ix.DefID, func(r *loginRecord) { r.again(); epoch = r.Epoch })
	keep := &solved{}
	addr, err := a.Set.solverNow(ctx, a.store())
	if err != nil {
		return store.Indexer{}, Probe{}, err
	}
	eng, err := a.Set.build(ctx, ix, epoch, addr, keep)
	if err != nil {
		a.Set.logNotBuilt(ix)
		return store.Indexer{}, Probe{}, err
	}
	pr, err := a.Set.probe(ctx, eng, ix)
	if err != nil {
		a.Set.logins.change(ix.DefID, func(r *loginRecord) {
			if r.Epoch == epoch { // no other try since
				r.again()
			}
		})
		return store.Indexer{}, pr, err
	}
	ix.ID, err = a.store().AddIndexer(ctx, ix)
	if err != nil {
		return store.Indexer{}, pr, err
	}
	ix.AddedAt = time.Now()
	for host, c := range keep.all() {
		var err error
		if isSession(host) {
			err = a.store().SaveIndexerCookies(ctx, ix.ID, host, c)
		} else {
			err = a.Set.saveSolved(ctx, ix.ID, addr, host, c)
		}
		if err != nil {
			a.Set.opts.Log.Warn("cookies of the test not saved", "indexer", ix.Name, "host", host, "err", err)
		}
	}
	return ix, pr, nil
}

// Test searches ProbeText on the indexer id, enabled or not, and keeps how
// it went as its last search. It starts from nothing: a new engine, a new
// login, no wait left from before; with too many logins in the last hour it
// refuses at once, and session and last search stay as they were.
func (a *Admin) Test(ctx context.Context, id int64) (Probe, error) {
	ix, err := a.store().FindIndexer(ctx, fmt.Sprint(id))
	if err != nil {
		return Probe{}, err
	}
	if def, err := cardigann.Parse(ix.DefYAML); err == nil && def.Login != nil {
		if err := a.Set.loginByHand(ix.DefID); err != nil {
			return Probe{}, err
		}
	}
	if err := a.Set.restartLogin(ctx, ix); err != nil {
		return Probe{}, err
	}
	eng, err := a.Set.engine(ctx, ix)
	var pr Probe
	if err == nil {
		pr, err = a.Set.probe(ctx, eng, ix)
	} else {
		a.Set.logNotBuilt(ix)
	}
	msg := ""
	if err != nil {
		msg = indexer.HideSecrets(err.Error(), secretValues(ix))
	}
	rctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if rerr := a.store().RecordIndexerSearch(rctx, ix.ID, time.Now(), err == nil, pr.Count, msg); rerr != nil {
		a.Set.opts.Log.Warn("result of the test of the indexer not saved", "indexer", ix.Name, "err", rerr)
	}
	if pr.Elapsed > 0 {
		if rerr := recordTook(a.Set.opts.TookFile, ix.ID, pr.Elapsed); rerr != nil {
			a.Set.opts.Log.Warn("duration of the test of the indexer not saved", "indexer", ix.Name, "err", rerr)
		}
	}
	return pr, err
}

// SetSettings changes the values of the settings of an indexer: a
// password left empty keeps the one saved, any other value replaces the
// one saved. The session of the login is forgotten, since it may be of
// other credentials, with every refusal and wait, also when the values are
// the ones of before; the next search logs in again.
func (a *Admin) SetSettings(ctx context.Context, id int64, values map[string]string) error {
	ix, err := a.store().FindIndexer(ctx, fmt.Sprint(id))
	if err != nil {
		return err
	}
	def, err := cardigann.Parse(ix.DefYAML)
	if err != nil {
		return fmt.Errorf("definizione salvata non più leggibile: %w", err)
	}
	settings, err := MergeSettings(def, ix.Settings, values)
	if err != nil {
		return err
	}
	if err := a.store().SetIndexerSettings(ctx, ix.ID, settings); err != nil {
		return err
	}
	return a.Set.restartLogin(ctx, ix)
}

// Secret says whether a setting is a secret (cardigann.Setting.Secret). A
// secret is never shown back, and left empty it keeps the one saved.
func Secret(s cardigann.Setting) bool { return s.Secret() }

// MergeSettings gives the settings of an indexer after values: only the
// settings of the definition a user fills (no info_*), a secret (Secret)
// empty keeps the one in old.
func MergeSettings(def *cardigann.Definition, old, values map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range old {
		out[k] = v
	}
	for k, v := range values {
		i := slices.IndexFunc(def.Settings, func(s cardigann.Setting) bool { return s.Name == k })
		if i < 0 || strings.HasPrefix(def.Settings[i].Type, "info") {
			return nil, fmt.Errorf("impostazione %q: non è della definizione", k)
		}
		s := def.Settings[i]
		if Secret(s) && v == "" {
			continue
		}
		switch s.Type {
		case "checkbox":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, fmt.Errorf("impostazione %s: %q non è vero o falso", s.Label, v)
			}
			v = strconv.FormatBool(b)
		case "select":
			if _, ok := s.Options[v]; !ok && len(s.Options) > 0 {
				return nil, fmt.Errorf("impostazione %s: %q non è fra le scelte", s.Label, v)
			}
		}
		out[k] = v
	}
	return out, nil
}

// SetEnabled enables or disables an indexer.
func (a *Admin) SetEnabled(ctx context.Context, id int64, on bool) error {
	return a.store().SetIndexerEnabled(ctx, id, on)
}

// SetTimeout sets the timeout of each request of an indexer; 0 goes back to
// INDEXER_TIMEOUT.
func (a *Admin) SetTimeout(ctx context.Context, id int64, d time.Duration) error {
	if d < 0 {
		return errors.New("timeout sotto zero")
	}
	return a.store().SetIndexerTimeout(ctx, id, d)
}

// SetSolver sets the solver mode of an indexer.
func (a *Admin) SetSolver(ctx context.Context, id int64, mode string) error {
	return a.store().SetIndexerSolver(ctx, id, mode)
}

// Delete removes an indexer with the cookies of its solver.
func (a *Admin) Delete(ctx context.Context, id int64) error {
	if err := a.store().DeleteIndexer(ctx, id); err != nil {
		return err
	}
	a.Set.mu.Lock()
	delete(a.Set.built, id)
	a.Set.mu.Unlock()
	return nil
}

// probe is the test search of eng, within SEARCH_TIMEOUT.
func (s *Set) probe(ctx context.Context, eng *cardigann.Engine, ix store.Indexer) (pr Probe, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.opts.SearchTimeout)
	defer cancel()
	start := time.Now()
	tr := &cardigann.Trace{}
	defer func() {
		s.logProbe(ix, pr, err, ctx.Err() != nil, tr)
		if ix.ID != 0 {
			s.recordRows(ix, tr.RowCount())
		}
	}()
	rs, err := eng.Search(cardigann.ByHand(cardigann.WithTrace(ctx, tr)), cardigann.Query{Keywords: ProbeText})
	err = hideErr(err, secretValues(ix))
	pr = Probe{Elapsed: time.Since(start)}
	for _, r := range rs {
		if strings.TrimSpace(r.Title) == "" || (r.DownloadURL == "" && r.MagnetURL == "") {
			continue
		}
		pr.Count++
		if len(pr.Titles) < ProbeShown {
			pr.Titles = append(pr.Titles, r.Title)
		}
	}
	switch {
	case ctx.Err() != nil && err != nil && pr.Count > 0:
		return pr, fmt.Errorf("tempo scaduto dopo %s: lette solo %d release", s.opts.SearchTimeout, pr.Count)
	case ctx.Err() != nil && err != nil:
		return pr, fmt.Errorf("nessuna risposta entro %s", s.opts.SearchTimeout)
	case err != nil:
		return pr, err
	case pr.Count == 0:
		return pr, ErrProbeEmpty
	}
	return pr, nil
}

// logProbe writes how a test search went: the requests (method, host,
// status, size), the rows read, kept and dropped by field. Never the
// addresses, the headers or the text of the error, which can hold a key.
func (s *Set) logProbe(ix store.Indexer, pr Probe, err error, late bool, tr *cardigann.Trace) {
	outcome := "found"
	var se *cardigann.SearchError
	var st *cardigann.StatusError
	switch {
	case err == nil:
	case late:
		outcome = "timeout"
	case errors.Is(err, ErrProbeEmpty):
		outcome = "empty"
	case errors.As(err, &se):
		outcome = "site error"
	case errors.As(err, &st):
		outcome = "status " + strconv.Itoa(st.Code)
	default:
		outcome = "failed"
	}
	s.opts.Log.Info("indexer test search", "definition", ix.DefID, "outcome", outcome, "count", pr.Count,
		"took", pr.Elapsed.Round(time.Millisecond), "trace", tr.String())
}

// logNotBuilt writes the line of a test search that did not start because
// the engine of the indexer was not built (proposal (c) of outcome 481: a
// local file changed, a definition no longer readable, the cookies of the
// solver not read): the reason is saved in the row and shown in the page,
// never in the log, as for logProbe.
func (s *Set) logNotBuilt(ix store.Indexer) {
	s.opts.Log.Info("indexer test search", "definition", ix.DefID, "outcome", "not built")
}

// solved keeps what the solver and the login got in a test before the
// indexer has a row.
type solved struct {
	mu sync.Mutex
	m  map[string]store.SolverCookies
}

func (k *solved) session(m map[string][]*http.Cookie) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]store.SolverCookies{}
	}
	for host, cs := range m {
		k.m[cardigann.SessionHost(host)] = store.SolverCookies{Cookies: cs, SolvedAt: time.Now()}
	}
}

func (k *solved) add(host string, cs []*http.Cookie, ua string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[string]store.SolverCookies{}
	}
	k.m[host] = store.SolverCookies{Cookies: cs, UserAgent: ua, SolvedAt: time.Now()}
}

func (k *solved) all() map[string]store.SolverCookies {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make(map[string]store.SolverCookies, len(k.m))
	for h, c := range k.m {
		out[h] = c
	}
	return out
}
