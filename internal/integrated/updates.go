package integrated

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/store"
)

// CheckEvery is how often serve checks the catalog for new definitions
// (message 463: once a day).
const CheckEvery = 24 * time.Hour

// stateName is the file, in the folder of the catalogs, that keeps the
// last check of the catalog and the versions left as they are.
const stateName = "stato.json"

// maxApplied is how many updates applied on their own the state keeps.
const maxApplied = 20

// CatalogState is what the checks of the catalog leave: when the last one
// ran and how it went, the new versions «Lascia com'è» set aside (by id of
// the definition, until another comes out) and the last updates applied on
// their own.
type CatalogState struct {
	CheckedAt time.Time         `json:"checked_at"`
	Error     string            `json:"error,omitempty"`
	Ignored   map[string]string `json:"ignored,omitempty"`
	Applied   []Applied         `json:"applied,omitempty"`

	// Broken: the file was there and did not read; this is the empty state,
	// and the next check writes the file again.
	Broken error `json:"-"`
}

// Applied is an update of a definition applied without a confirmation.
type Applied struct {
	At   time.Time `json:"at"`
	Name string    `json:"name"`
}

// ReadCatalogState reads the state of the checks of the catalog of a data
// folder; none yet is the zero state, and so is a file that is not JSON
// (Broken).
func ReadCatalogState(dataDir string) (CatalogState, error) {
	var st CatalogState
	b, err := os.ReadFile(filepath.Join(dataDir, catalog.Dir, stateName))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("read state of the catalog: %w", err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return CatalogState{Broken: err}, nil
	}
	return st, nil
}

func writeCatalogState(dataDir string, st CatalogState) error {
	dir := filepath.Join(dataDir, catalog.Dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("write state of the catalog: %w", err)
	}
	b, err := json.MarshalIndent(st, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".stato-")
	if err != nil {
		return fmt.Errorf("write state of the catalog: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return fmt.Errorf("write state of the catalog: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("write state of the catalog: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, stateName)); err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("write state of the catalog: %w", err)
	}
	return nil
}

// Update kinds (UpdateUpload is an upload waiting, PendingUpload).
const (
	UpdateCatalog = "catalog" // a new version in the catalog
	UpdateDisk    = "disk"    // an own definition changed on the disk from outside
	UpdateUpload  = "upload"  // an own definition uploaded again with the same id
)

// Update is a definition newer than the one an indexer has.
type Update struct {
	Kind    string
	Indexer store.Indexer // the row as it is (for an upload of a file no indexer uses, only DefID, DefSHA and DefYAML)
	// From is what the update starts from, as the confirmation must find it: the
	// sha of the definition of the row, and, for an upload over a file changed
	// on the disk meanwhile, that of the file too.
	From    string
	NewSHA  string
	NewYAML []byte
	NewName string
	// OldLinks and NewLinks are the domains of the two definitions; OldBase
	// and NewBase the domain searched before and after (never "").
	OldLinks, NewLinks []string
	OldBase, NewBase   string
	// NewBaseURL is the base_url the row gets: the one chosen when it is
	// still among the links, otherwise "" (the first of them).
	NewBaseURL string
	Login      bool // the new definition logs in
	// Credentials: one of the two definitions gets something of the user, a
	// login or a secret setting. NewHosts are the hosts the new one sends
	// requests to and the old one did not (cardigann.Definition.Hosts), and,
	// with «http://» before, those that go from https to http.
	Credentials bool
	NewHosts    []string
	NeedValues  []string // settings of the new one that need a value the row has not
	// Unsupported, when set, is why the new definition cannot be used: the
	// indexer keeps the one it has and the update is never applied.
	Unsupported string
	Verdict     catalog.Verdict // what the engine can do with the new definition
	Ignored     bool            // «Lascia com'è» on this version
}

// DomainChanged reports whether the domain searched changes.
func (u Update) DomainChanged() bool { return u.OldBase != u.NewBase }

// RemovedLinks and AddedLinks are the domains the new definition drops and adds.
func (u Update) RemovedLinks() []string { return minus(u.OldLinks, u.NewLinks) }
func (u Update) AddedLinks() []string   { return minus(u.NewLinks, u.OldLinks) }

func minus(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

// Auto reports whether the update is applied without asking (message 463,
// decision 3; message 516): a new version of the catalog, same domain, no
// host it did not send requests to before, nothing of the user in it (a
// login, a secret setting), no setting that needs a new value, supported, not one «Lascia com'è» set aside.
func (u Update) Auto() bool {
	return u.Kind == UpdateCatalog && u.Unsupported == "" && !u.DomainChanged() && !u.Ignored && !u.Credentials && len(u.NewHosts) == 0 && len(u.NeedValues) == 0
}

// Waiting reports whether the update waits for a confirmation: the dot on
// the menu and the count of Stato. An unsupported one is not waiting (it
// is never applied); one left as it is waits no more; an own definition
// changed on the disk stops its indexer, so it is waiting either way.
func (u Update) Waiting() bool {
	if u.Kind == UpdateDisk {
		return true
	}
	return u.Unsupported == "" && !u.Ignored && !u.Auto()
}

// ErrUpdateChanged is a confirmation of an update that is not the one
// shown any more: nothing is applied, the page shows the new plan.
var ErrUpdateChanged = errors.New("l'aggiornamento è cambiato da quando è stato mostrato: guarda di nuovo le differenze")

// compare makes the update of ix to data (sha sha).
func compare(kind string, ix store.Indexer, data []byte, sha string) Update {
	u := Update{Kind: kind, Indexer: ix, From: ix.DefSHA, NewSHA: sha, NewYAML: data}
	old, oerr := cardigann.Parse(ix.DefYAML)
	if oerr == nil {
		u.OldLinks = old.Links
	}
	u.OldBase = ix.BaseURL
	if u.OldBase == "" && len(u.OldLinks) > 0 {
		u.OldBase = u.OldLinks[0]
	}
	u.Verdict = catalog.Classify(data)
	def, err := cardigann.Parse(data)
	switch {
	case err != nil:
		u.Unsupported = "definizione illeggibile: " + err.Error()
		return u
	case def.ID != ix.DefID:
		u.Unsupported = fmt.Sprintf("la definizione è di %s, non di %s", def.ID, ix.DefID)
		return u
	case len(def.Links) == 0:
		u.Unsupported = "la definizione non ha domini"
		return u
	}
	u.NewName, u.NewLinks, u.Login = def.Name, def.Links, def.Login != nil
	u.Credentials = def.Credentials() || old != nil && old.Credentials()
	if ix.BaseURL != "" && slices.Contains(def.Links, ix.BaseURL) {
		u.NewBaseURL, u.NewBase = ix.BaseURL, ix.BaseURL
	} else {
		u.NewBase = def.Links[0]
	}
	var oldHosts []string
	if old != nil {
		oldHosts = old.Hosts(ix.BaseURL, ix.Settings)
	}
	u.NewHosts = minus(def.Hosts(u.NewBaseURL, ix.Settings), oldHosts)
	if old != nil {
		// A host that goes from https to http is told as a new one, with the
		// scheme: the session or the key would go in clear.
		for _, h := range old.HTTPSHosts(ix.BaseURL, ix.Settings) {
			inHTTP := slices.Contains(def.Hosts(u.NewBaseURL, ix.Settings), h) && !slices.Contains(def.HTTPSHosts(u.NewBaseURL, ix.Settings), h)
			if b, err := url.Parse(u.NewBase); err == nil && b.Scheme == "http" && strings.EqualFold(b.Host, h) {
				inHTTP = true // the domain it would use, were another in https
			}
			if inHTTP {
				u.NewHosts = append(u.NewHosts, "http://"+h)
			}
		}
	}
	if !u.Verdict.Supported() {
		u.Unsupported = string(u.Verdict.Tier) + ": " + u.Verdict.Reason
		if u.Verdict.Reason == "" {
			u.Unsupported = string(u.Verdict.Tier)
		}
	}
	u.NeedValues = needValues(old, def, ix.Settings)
	return u
}

// needValues are the labels of the settings of def that need a value the
// row has not: new ones without a default (old nil: every one), or a saved
// choice that is no longer among the choices.
func needValues(old, def *cardigann.Definition, saved map[string]string) []string {
	var out []string
	for _, s := range def.Settings {
		if strings.HasPrefix(s.Type, "info") || s.Type == "checkbox" {
			continue
		}
		had := old != nil && slices.ContainsFunc(old.Settings, func(o cardigann.Setting) bool { return o.Name == s.Name && o.Type == s.Type })
		v, set := saved[s.Name]
		switch {
		case s.Type == "select" && set && len(s.Options) > 0:
			if _, ok := s.Options[v]; !ok {
				out = append(out, s.Label)
			}
		case !had && !set && string(s.Default) == "":
			out = append(out, s.Label)
		}
	}
	return out
}

// Updates are the updates of the indexers of the table, the auto ones
// too (those the next check applies). An indexer of an own definition
// never takes the ones of the catalog.
func (a *Admin) Updates(ctx context.Context) ([]Update, error) {
	rows, err := a.store().Indexers(ctx)
	if err != nil {
		return nil, err
	}
	state, err := ReadCatalogState(a.DataDir)
	if err != nil {
		return nil, err
	}
	var out []Update
	for _, ix := range rows {
		if ix.Origin == "local" {
			if u, ok := a.localUpdate(ix); ok {
				out = append(out, u)
			}
			continue
		}
		data, entry, err := catalog.Definition(a.DataDir, ix.DefID)
		if err != nil || strings.EqualFold(entry.SHA, ix.DefSHA) {
			// Not in the catalog any more, or a file that does not read:
			// the indexer keeps what it has, and the catalog page says why.
			continue
		}
		u := compare(UpdateCatalog, ix, data, strings.ToLower(entry.SHA))
		u.Ignored = state.Ignored[ix.DefID] == u.NewSHA
		out = append(out, u)
	}
	return out, nil
}

// Update is the update waiting for the indexer id, ErrUpdateChanged when
// there is none.
func (a *Admin) Update(ctx context.Context, id int64) (Update, error) {
	us, err := a.Updates(ctx)
	if err != nil {
		return Update{}, err
	}
	for _, u := range us {
		if u.Indexer.ID == id {
			return u, nil
		}
	}
	return Update{}, ErrUpdateChanged
}

// Apply applies the update of the indexer id from the definition fromSHA
// to toSHA, the plan shown: when the update is another one now, or the row
// changed meanwhile, nothing is applied (ErrUpdateChanged). An unsupported
// definition is never applied. The saved session of the login goes only
// when the domain changes.
func (a *Admin) Apply(ctx context.Context, id int64, fromSHA, toSHA string) error {
	u, err := a.Update(ctx, id)
	if err != nil {
		return err
	}
	return a.apply(ctx, u, fromSHA, toSHA)
}

func (a *Admin) apply(ctx context.Context, u Update, fromSHA, toSHA string) error {
	if u.Indexer.DefSHA != fromSHA || u.NewSHA != toSHA {
		return ErrUpdateChanged
	}
	if u.Unsupported != "" {
		return fmt.Errorf("la nuova definizione non si può usare (%s): l'indexer tiene quella che ha", u.Unsupported)
	}
	ix := u.Indexer
	if err := a.store().ReplaceIndexerDefinition(ctx, ix.ID, fromSHA, toSHA, u.NewYAML, u.NewName, u.NewBaseURL); err != nil {
		if errors.Is(err, store.ErrDefinitionChanged) {
			return ErrUpdateChanged
		}
		return err
	}
	if u.DomainChanged() {
		if err := a.forgetSession(ctx, ix.ID); err != nil {
			a.Set.opts.Log.Warn("session of the old domain not forgotten", "indexer", ix.Name, "err", err)
		}
	}
	if err := a.editState(func(st *CatalogState) { delete(st.Ignored, ix.DefID) }); err != nil {
		a.Set.opts.Log.Warn("state of the catalog not written", "err", err)
	}
	a.Set.opts.Log.Info("definition of the indexer updated", "indexer", ix.Name, "def", ix.DefID, "from", fromSHA, "to", toSHA,
		"domain_changed", u.DomainChanged(), "kind", u.Kind)
	return nil
}

// forgetSession removes the saved sessions of the login of an indexer.
func (a *Admin) forgetSession(ctx context.Context, id int64) error {
	cookies, err := a.store().IndexerCookies(ctx, id)
	if err != nil {
		return err
	}
	for host := range cookies {
		if strings.HasPrefix(host, cardigann.SessionHost("")) {
			if err := a.store().DeleteIndexerCookies(ctx, id, host); err != nil {
				return err
			}
		}
	}
	return nil
}

// Ignore is «Lascia com'è»: the version toSHA of the update of the indexer
// id is set aside until another comes out.
func (a *Admin) Ignore(ctx context.Context, id int64, fromSHA, toSHA string) error {
	u, err := a.Update(ctx, id)
	if err != nil {
		return err
	}
	if u.Indexer.DefSHA != fromSHA || u.NewSHA != toSHA || u.Kind != UpdateCatalog {
		return ErrUpdateChanged
	}
	return a.editState(func(st *CatalogState) {
		if st.Ignored == nil {
			st.Ignored = map[string]string{}
		}
		st.Ignored[u.Indexer.DefID] = toSHA
	})
}

// editState changes the state of the catalog under its lock.
func (a *Admin) editState(fn func(*CatalogState)) error {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	st, err := ReadCatalogState(a.DataDir)
	if err != nil {
		return err
	}
	if st.Broken != nil {
		a.Set.opts.Log.Warn("state of the catalog not readable, written again from nothing: the versions left as they are are asked again", "err", st.Broken)
	}
	fn(&st)
	return writeCatalogState(a.DataDir, st)
}

// CheckResult is how a check of the catalog went.
type CheckResult struct {
	Skipped bool     // no catalog downloaded: nothing done
	Applied []string // names of the indexers updated on their own
	Waiting int      // updates waiting for a confirmation
}

// ErrCheckRunning is a check asked while another runs.
var ErrCheckRunning = errors.New("un controllo del catalogo è già in corso")

// CheckCatalog downloads the catalog again, when there is one, and applies
// the updates that need no confirmation. A failed download changes
// nothing and is kept in the state (the next check tries again). Only one
// check runs at a time: a second one is refused at once, never waits.
// The caller holds serve.lock.
func (a *Admin) CheckCatalog(ctx context.Context) (CheckResult, error) {
	if !a.checking.TryLock() {
		return CheckResult{}, ErrCheckRunning
	}
	defer a.checking.Unlock()
	var res CheckResult
	if !catalog.Exists(a.DataDir) {
		res.Skipped = true
		return res, nil
	}
	now := a.now()
	a.stateMu.Lock()
	a.lastCheck = now
	a.stateMu.Unlock()
	if _, err := catalog.Fetch(ctx, a.Fetch, a.DataDir); err != nil {
		if serr := a.editState(func(st *CatalogState) { st.CheckedAt, st.Error = now, err.Error() }); serr != nil {
			a.Set.opts.Log.Warn("state of the catalog not written", "err", serr)
		}
		return res, err
	}
	us, err := a.Updates(ctx)
	if err != nil {
		return res, err
	}
	var applied []Applied
	for _, u := range us {
		switch {
		case u.Auto():
			if err := a.apply(ctx, u, u.Indexer.DefSHA, u.NewSHA); err != nil {
				a.Set.opts.Log.Warn("definition of the indexer not updated", "indexer", u.Indexer.Name, "err", err)
				res.Waiting++
				continue
			}
			res.Applied = append(res.Applied, u.Indexer.Name)
			applied = append(applied, Applied{At: now, Name: u.Indexer.Name})
		case u.Waiting():
			res.Waiting++
		}
	}
	err = a.editState(func(st *CatalogState) {
		st.CheckedAt, st.Error = now, ""
		st.Applied = append(applied, st.Applied...)
		if len(st.Applied) > maxApplied {
			st.Applied = st.Applied[:maxApplied]
		}
	})
	return res, err
}

// RetryAfter is when a check that failed (the source down, no network)
// is tried again by itself.
const RetryAfter = time.Hour

// CheckDue reports whether the daily check is due: never done, done
// CheckEvery ago, or failed RetryAfter ago («Controlla ora» tries at once).
func (a *Admin) CheckDue() bool {
	a.stateMu.Lock()
	last := a.lastCheck
	a.stateMu.Unlock()
	if !last.IsZero() && a.now().Sub(last) < RetryAfter {
		// Whatever the file says, or does not: no download at every round.
		return false
	}
	st, err := ReadCatalogState(a.DataDir)
	if err != nil || st.CheckedAt.IsZero() {
		return true
	}
	wait := CheckEvery
	if st.Error != "" {
		wait = RetryAfter
	}
	return a.now().Sub(st.CheckedAt) >= wait
}

// State is the state of the checks of the catalog.
func (a *Admin) State() (CatalogState, error) { return ReadCatalogState(a.DataDir) }

func (a *Admin) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// adminLocks are the locks of an Admin: the state file and the check.
type adminLocks struct {
	stateMu   sync.Mutex
	lastCheck time.Time // the start of the last check of this process, under stateMu
	checking  sync.Mutex

	pendingMu sync.Mutex
	pending   map[string][]byte // uploads of own definitions waiting for a confirmation, by id
}
