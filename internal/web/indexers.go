package web

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/cardigann"
	"github.com/manuwazhere/eminenza/internal/catalog"
	"github.com/manuwazhere/eminenza/internal/integrated"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// IndexerAdmin is what the Indexer page asks of the embedded indexers
// (*integrated.Admin is the real one).
type IndexerAdmin interface {
	DefaultTimeout() time.Duration
	Catalog() ([]catalog.Item, error)
	FetchCatalog(ctx context.Context) (catalog.FetchResult, error)
	Indexers(ctx context.Context) ([]store.Indexer, error)
	Add(ctx context.Context, id string, opts integrated.AddOptions) (store.Indexer, integrated.Probe, error)
	Test(ctx context.Context, id int64) (integrated.Probe, error)
	SetEnabled(ctx context.Context, id int64, on bool) error
	SetTimeout(ctx context.Context, id int64, d time.Duration) error
	SetSolver(ctx context.Context, id int64, mode string) error
	SetSettings(ctx context.Context, id int64, values map[string]string) error
	Delete(ctx context.Context, id int64) error
	// The updates of the definitions (message 463).
	Updates(ctx context.Context) ([]integrated.Update, error)
	Update(ctx context.Context, id int64) (integrated.Update, error)
	Apply(ctx context.Context, id int64, fromSHA, toSHA string) error
	Ignore(ctx context.Context, id int64, fromSHA, toSHA string) error
	CheckCatalog(ctx context.Context) (integrated.CheckResult, error)
	State() (integrated.CatalogState, error)
	// Took is how long the last search of each indexer took (message 466).
	Took() (map[int64]time.Duration, error)
	// Rows are the rows not whole of the last search of each (message 518).
	Rows() (map[int64]cardigann.RowCount, error)
	// The own definitions («Definizioni tue»).
	LocalFiles(ctx context.Context) ([]integrated.LocalFile, error)
	LocalDefinition(id string) ([]byte, error)
	Upload(ctx context.Context, data []byte) (integrated.Uploaded, error)
	PendingUpload(ctx context.Context, id string) (integrated.Update, error)
	ConfirmUpload(ctx context.Context, id, fromSHA, toSHA string) error
	DeleteLocal(ctx context.Context, id string) error
}

var _ IndexerAdmin = (*integrated.Admin)(nil)

func (s *Server) indexersOn() bool { return s.opt.Indexers != nil }

func (s *Server) indexerRoutes(mux *http.ServeMux) {
	if !s.indexersOn() {
		return
	}
	// The old address of the page (before message 463) and its subpages.
	mux.HandleFunc("/indexer", s.indexerMoved)
	mux.HandleFunc("/indexer/", s.indexerMoved)
	mux.HandleFunc("GET /indexers", s.indexerPage)
	mux.HandleFunc("GET /indexers/stato", s.indexerPoll)
	mux.HandleFunc("GET /indexers/punto", s.indexerDot)
	mux.HandleFunc("POST /indexers/catalogo", s.indexerFetch)
	mux.HandleFunc("GET /indexers/aggiungi", s.indexerAddForm)
	mux.HandleFunc("POST /indexers/aggiungi", s.indexerAdd)
	mux.HandleFunc("POST /indexers/{id}/prova", s.indexerTest)
	mux.HandleFunc("POST /indexers/{id}/attiva", s.indexerEnable)
	mux.HandleFunc("POST /indexers/{id}/imposta", s.indexerSet)
	mux.HandleFunc("POST /indexers/{id}/credenziali", s.indexerSettings)
	mux.HandleFunc("GET /indexers/{id}/elimina", s.indexerDeletePage)
	mux.HandleFunc("POST /indexers/{id}/elimina", s.indexerDelete)
	mux.HandleFunc("POST /indexers/controlla", s.indexerCheck)
	mux.HandleFunc("GET /indexers/{id}/aggiornamento", s.indexerUpdatePage)
	mux.HandleFunc("POST /indexers/{id}/aggiornamento", s.indexerUpdate)
	mux.HandleFunc("POST /indexers/tue", s.ownUpload)
	mux.HandleFunc("GET /indexers/tue/{def}/scarica", s.ownDownload)
	mux.HandleFunc("GET /indexers/tue/{def}/elimina", s.ownDeletePage)
	mux.HandleFunc("POST /indexers/tue/{def}/elimina", s.ownDelete)
	mux.HandleFunc("GET /indexers/tue/{def}/aggiornamento", s.ownUpdatePage)
	mux.HandleFunc("POST /indexers/tue/{def}/aggiornamento", s.ownUpdate)
}

// indexerMoved sends the old address of the page, /indexer and its
// subpages, to /indexers: permanent, with the method kept (308), so a form
// of a page opened before the rename still lands.
func (s *Server) indexerMoved(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/indexer")
	u := root(r) + "indexers" + rest
	if r.URL.RawQuery != "" {
		u += "?" + r.URL.RawQuery
	}
	// Set by hand: http.Redirect would make the relative address absolute.
	w.Header().Set("Location", u)
	w.WriteHeader(http.StatusPermanentRedirect)
}

// ixJob is something the page started that takes a while (the download of
// the catalog, a test search), kept in memory: the page says it is running
// and then how it went.
type ixJob struct {
	key     string
	running bool
	ok      bool
	text    string
	lines   []string
	done    time.Time
}

// ixJobs are the jobs of the page; one per key at a time.
type ixJobs struct {
	mu sync.Mutex
	m  map[string]*ixJob
}

const ixNoticeTTL = 10 * time.Minute // how long an outcome stays on the page

// start runs fn for key in the background, unless one for key is running;
// it reports whether it started.
func (s *Server) ixStart(key, running string, fn func(ctx context.Context) (ok bool, text string, lines []string)) bool {
	j := &s.ixJobs
	j.mu.Lock()
	if j.m == nil {
		j.m = map[string]*ixJob{}
	}
	if old := j.m[key]; old != nil && old.running {
		j.mu.Unlock()
		return false
	}
	job := &ixJob{key: key, running: true, text: running}
	j.m[key] = job
	j.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ok, text, lines := fn(s.ctx)
		j.mu.Lock()
		job.running, job.ok, job.text, job.lines, job.done = false, ok, text, lines, s.opt.Now()
		j.mu.Unlock()
	}()
	return true
}

// ixTry is ixStart for a try the person asked for (what), and says so when it
// did not start: the outcome that comes is of the one before, which may have had
// other values.
func (s *Server) ixTry(key, what, running string, fn func(ctx context.Context) (ok bool, text string, lines []string)) {
	const busy = ":occupato"
	if s.ixStart(key, running, fn) {
		s.ixForget(key + busy)
		return
	}
	s.ixNote(key+busy, false, what+" non è partita: quella di prima è ancora in corso, e il suo esito è di quella. Ripetila quando finisce.")
}

// ixForget drops the outcome of key, one running left alone.
func (s *Server) ixForget(key string) {
	j := &s.ixJobs
	j.mu.Lock()
	defer j.mu.Unlock()
	if job := j.m[key]; job != nil && !job.running {
		delete(j.m, key)
	}
}

// ixNote keeps the outcome of an action done at once.
func (s *Server) ixNote(key string, ok bool, text string) {
	j := &s.ixJobs
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.m == nil {
		j.m = map[string]*ixJob{}
	}
	j.m[key] = &ixJob{key: key, ok: ok, text: text, done: s.opt.Now()}
}

// ixNotice is a job as the page shows it.
type ixNotice struct {
	Key     string
	Running bool
	OK      bool
	Text    string
	Lines   []string
}

// ixNotices are the jobs running and the outcomes of the last minutes,
// the newest first; the old ones are forgotten.
func (s *Server) ixNotices() (out []ixNotice, running bool) {
	j := &s.ixJobs
	j.mu.Lock()
	defer j.mu.Unlock()
	now := s.opt.Now()
	var jobs []*ixJob
	for k, job := range j.m {
		if !job.running && now.Sub(job.done) > ixNoticeTTL {
			delete(j.m, k)
			continue
		}
		jobs = append(jobs, job)
	}
	slices.SortFunc(jobs, func(a, b *ixJob) int {
		if a.running != b.running {
			if a.running {
				return -1
			}
			return 1
		}
		if c := b.done.Compare(a.done); c != 0 {
			return c
		}
		return strings.Compare(a.key, b.key)
	})
	for _, job := range jobs {
		running = running || job.running
		out = append(out, ixNotice{Key: job.key, Running: job.running, OK: job.ok, Text: job.text, Lines: slices.Clone(job.lines)})
	}
	return out, running
}

func (s *Server) ixRunning(key string) bool {
	j := &s.ixJobs
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.m[key] != nil && j.m[key].running
}

type indexerData struct {
	base
	Mode      string
	ModeOff   bool
	Notices   []ixNotice
	Running   bool
	Rows      []view.IndexerRow
	Fetching  bool
	NoCatalog bool
	Catalog   []view.CatalogRow
	Count     string
	Filter    view.CatalogFilter
	Filtered  bool
	// CatalogSort is the sort of the catalog in the address ("" its own
	// order), CatalogDesc its direction, CatalogHeads the headings with
	// the address of their sort (message 470).
	CatalogSort  string
	CatalogDesc  bool
	CatalogHeads map[string]sortHead
	Error        string
	Default      string
	// Full is the page with the table and the catalog; the form of an
	// add, the confirmation of a delete and an error show only themselves,
	// with a link back.
	Full bool
	// the form of «Aggiungi» (GET indexer/aggiungi)
	Add *indexerAddData
	// the confirmation of «Elimina»
	Delete *view.IndexerRow
	// the differences of an update
	Update *view.UpdatePage
	// Updates are the notes of the rows by indexer; Checked the line of
	// the last check of the catalog, Applied what it updated on its own.
	Updates       map[int64]*view.UpdateNote
	Checked       string
	CheckedFailed bool
	Applied       []string
	// Own are the own definitions; OwnDelete the confirmation of the
	// deletion of one.
	Own       []view.OwnRow
	OwnDelete *view.OwnRow
}

type indexerAddData struct {
	// Own: the definition is an own one; Also: the other origin has the
	// same id too (the form links to it).
	Own, Also                bool
	ID, Name, Type, Language string
	SHA                      string // the version of the definition shown
	Links                    []string
	Settings                 []view.IndexerSetting // the settings of the definition, with its defaults
	Login                    bool                  // the definition has a login
	Hosts                    []string              // where the credentials can go (view.CredentialHosts)
	Solver                   bool
}

func (s *Server) indexerBase(r *http.Request) indexerData {
	text, off := view.IndexerModeText(s.opt.Config.IndexerMode)
	d := indexerData{base: base{Title: "Indexers", Root: root(r), Nav: "indexers", Class: "ixmain"}, Mode: text, ModeOff: off,
		Default: view.TimeoutSeconds(s.opt.Indexers.DefaultTimeout())}
	d.Notices, d.Running = s.ixNotices()
	d.Fetching = s.ixRunning("catalogo")
	return d
}

func (s *Server) indexerPage(w http.ResponseWriter, r *http.Request) {
	d := s.indexerBase(r)
	d.Full = true
	q := r.URL.Query()
	d.Filter = view.CatalogFilter{Q: q.Get("q"), Italian: q.Get("italiano") != "", Public: q.Get("pubblico") != "", Private: q.Get("privato") != ""}
	d.Filtered = d.Filter != view.CatalogFilter{}
	if slices.ContainsFunc(view.CatalogSorts, func(c struct{ Key, Label string }) bool { return c.Key == q.Get("ordina") }) {
		d.CatalogSort, d.CatalogDesc = q.Get("ordina"), q.Get("verso") == "giu"
	}
	d.CatalogHeads = catalogHeads(d.Filter, d.CatalogSort, d.CatalogDesc)
	rows, err := s.opt.Indexers.Indexers(r.Context())
	if err != nil {
		d.Error = "La tabella degli indexer non si legge: " + err.Error()
	}
	items, err := s.opt.Indexers.Catalog()
	switch {
	case errors.Is(err, catalog.ErrNoCatalog):
		d.NoCatalog = true
	case err != nil:
		d.Error = "Il catalogo non si legge: " + err.Error()
	}
	if d.Error != "" && r.Header.Get("HX-Target") == "catalogo" {
		// Asked by a filter or a heading: an error, so that the list on the
		// screen stays (app.js).
		s.failWith(w, r, http.StatusInternalServerError, d.Error)
		return
	}
	links := map[string]string{}
	for _, it := range items {
		if len(it.Links) > 0 {
			links[it.ID] = it.Links[0]
		}
	}
	// The domain of a row without its own is the first link of the
	// definition it has (def_yaml), not of the catalog: a new version
	// waiting may have another one.
	added := map[string]bool{}
	for _, ix := range rows {
		added[ix.DefID] = true
		if def, err := cardigann.Parse(ix.DefYAML); err == nil && len(def.Links) > 0 {
			links[ix.DefID] = def.Links[0]
		}
	}
	d.Rows = view.IndexerRows(rows, s.opt.Indexers.DefaultTimeout(), func(id string) string { return links[id] }, s.indexerStats(r.Context()))
	us, err := s.opt.Indexers.Updates(r.Context())
	if err != nil {
		s.log.Warn("updates of the definitions not read", "err", err)
	}
	waiting := 0
	d.Updates = map[int64]*view.UpdateNote{}
	for _, u := range us {
		note := view.IndexerUpdateNote(u)
		d.Updates[u.Indexer.ID] = &note
		if u.Waiting() {
			waiting++
		}
	}
	if st, err := s.opt.Indexers.State(); err == nil {
		d.Checked, d.CheckedFailed = view.CatalogCheckText(st, waiting)
		d.Applied = view.AppliedText(st, 7*24*time.Hour, s.opt.Now())
	}
	if own, err := s.opt.Indexers.LocalFiles(r.Context()); err != nil {
		d.Error = "Le definizioni tue non si leggono: " + err.Error()
	} else {
		d.Own = view.OwnRows(own)
	}
	if items != nil {
		d.Count = view.CatalogCount(items)
		d.Catalog = view.CatalogRows(items, d.Filter, added)
		view.SortCatalog(d.Catalog, d.CatalogSort, d.CatalogDesc)
	}
	s.render(w, http.StatusOK, "indexers", "", d)
}

// catalogHeads are the headings of the catalog with the address of their
// sort: the filters stay, a second click turns the direction round.
func catalogHeads(f view.CatalogFilter, key string, desc bool) map[string]sortHead {
	base := url.Values{}
	if f.Q != "" {
		base.Set("q", f.Q)
	}
	for name, on := range map[string]bool{"italiano": f.Italian, "pubblico": f.Public, "privato": f.Private} {
		if on {
			base.Set(name, "1")
		}
	}
	out := map[string]sortHead{}
	for _, c := range view.CatalogSorts {
		h := sortHead{Key: c.Key, Label: c.Label, AriaSort: "none"}
		d := false
		if c.Key == key {
			h.Current, h.Desc = true, desc
			h.AriaSort = map[bool]string{true: "descending", false: "ascending"}[desc]
			d = !desc
		}
		v := maps.Clone(base)
		v.Set("ordina", c.Key)
		v.Set("verso", map[bool]string{true: "giu", false: "su"}[d])
		h.Href = "indexers?" + v.Encode() + "#catalogo"
		out[c.Key] = h
	}
	return out
}

// indexerDot is the dot on «Indexers» of the menu: empty (204) while no
// update of a definition waits for a confirmation.
func (s *Server) indexerDot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	n := s.indexerUpdatesWaiting(r.Context())
	if n == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<span class="navdot" aria-hidden="true"></span><span class="sr">%d %s in attesa</span>`, n, view.Plural(n, "aggiornamento", "aggiornamenti"))
}

// indexerUpdatesWaiting counts the updates of the catalog waiting for a
// confirmation; with no embedded indexers, or on an error, none.
func (s *Server) indexerUpdatesWaiting(ctx context.Context) int {
	if !s.indexersOn() {
		return 0
	}
	us, err := s.opt.Indexers.Updates(ctx)
	if err != nil {
		return 0
	}
	n := 0
	for _, u := range us {
		if u.Waiting() {
			n++
		}
	}
	return n
}

// indexerCheck is «Controlla ora»: the check of the catalog of every day,
// at once.
func (s *Server) indexerCheck(w http.ResponseWriter, r *http.Request) {
	ix := s.opt.Indexers
	s.ixStart("catalogo", "Controllo del catalogo in corso…", func(ctx context.Context) (bool, string, []string) {
		res, err := ix.CheckCatalog(ctx)
		switch {
		case err != nil:
			s.log.Warn("check of the catalog of the indexers failed", "err", err)
			return false, "Catalogo non controllato: vedi il log.", nil // the error can carry the address, a user or a token
		case res.Skipped:
			return true, "Nessun catalogo da controllare: scaricalo prima.", nil
		}
		var lines []string
		for _, n := range res.Applied {
			lines = append(lines, "aggiornata la definizione di "+n)
		}
		return true, fmt.Sprintf("Catalogo controllato: %d %s da sole, %d in attesa di conferma.", len(res.Applied),
			view.Plural(len(res.Applied), "definizione aggiornata", "definizioni aggiornate"), res.Waiting), lines
	})
	redirect(w, r, "indexers")
}

// indexerUpdatePage shows the differences of an update with «Applica» and
// «Lascia com'è».
func (s *Server) indexerUpdatePage(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	u, err := s.opt.Indexers.Update(r.Context(), row.ID)
	if err != nil {
		s.indexerError(w, r, http.StatusNotFound, fmt.Sprintf("«%s»: nessun aggiornamento in attesa.", row.Name))
		return
	}
	d := s.indexerBase(r)
	p := view.IndexerUpdatePage(u)
	d.Update = &p
	s.render(w, http.StatusOK, "indexers", "", d)
}

// indexerUpdate is «Applica» or «Lascia com'è» on the plan shown (da, a):
// a plan that is not the one of now any more applies nothing, and the
// page of the new one opens.
func (s *Server) indexerUpdate(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	from, to := r.PostFormValue("da"), r.PostFormValue("a")
	key := "aggiorna:" + strconv.FormatInt(row.ID, 10)
	var err error
	leave := r.PostFormValue("azione") == "lascia"
	if leave {
		err = s.opt.Indexers.Ignore(r.Context(), row.ID, from, to)
	} else {
		err = s.opt.Indexers.Apply(r.Context(), row.ID, from, to)
	}
	switch {
	case errors.Is(err, integrated.ErrUpdateChanged) && !leave && s.hasDefinition(r.Context(), row.ID, to):
		// Pressed twice: the first did it, and said so.
	case errors.Is(err, integrated.ErrUpdateChanged):
		s.ixNote(key, false, fmt.Sprintf("«%s»: %s.", row.Name, err))
		if _, uerr := s.opt.Indexers.Update(r.Context(), row.ID); uerr == nil {
			redirect(w, r, fmt.Sprintf("indexers/%d/aggiornamento", row.ID))
			return
		}
	case err != nil:
		s.ixNote(key, false, fmt.Sprintf("«%s»: %s", row.Name, err))
	case leave:
		s.ixNote(key, true, fmt.Sprintf("«%s»: definizione lasciata com'è, fino alla prossima versione.", row.Name))
	default:
		s.ixNote(key, true, fmt.Sprintf("«%s»: definizione aggiornata.", row.Name))
	}
	redirect(w, r, "indexers")
}

// hasDefinition reports whether the indexer id has the definition sha.
func (s *Server) hasDefinition(ctx context.Context, id int64, sha string) bool {
	rows, err := s.opt.Indexers.Indexers(ctx)
	return err == nil && slices.ContainsFunc(rows, func(ix store.Indexer) bool { return ix.ID == id && ix.DefSHA == sha })
}

// indexerPoll answers the page while something runs: 204 until it is over,
// then a reload of the page.
func (s *Server) indexerPoll(w http.ResponseWriter, r *http.Request) {
	if _, running := s.ixNotices(); running {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("HX-Refresh", "true")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) indexerFetch(w http.ResponseWriter, r *http.Request) {
	ix := s.opt.Indexers
	s.ixStart("catalogo", "Scaricamento del catalogo in corso…", func(ctx context.Context) (bool, string, []string) {
		res, err := ix.FetchCatalog(ctx)
		if err != nil {
			s.log.Warn("download of the catalog of the indexers failed", "err", err)
			return false, "Catalogo non scaricato: vedi il log.", nil
		}
		var lines []string
		for id, why := range res.Rejected {
			lines = append(lines, id+": "+why)
		}
		slices.Sort(lines)
		return true, fmt.Sprintf("Catalogo scaricato: %d definizioni nell'elenco, %d scritte.", res.Entries, res.Written), lines
	})
	redirect(w, r, "indexers")
}

func (s *Server) indexerAddForm(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("def")
	if r.URL.Query().Get("origine") == "tue" {
		s.ownAddForm(w, r, id)
		return
	}
	items, err := s.opt.Indexers.Catalog()
	if err != nil {
		s.indexerError(w, r, http.StatusNotFound, "Il catalogo non si legge: "+err.Error())
		return
	}
	i := slices.IndexFunc(items, func(it catalog.Item) bool { return it.ID == id })
	if i < 0 {
		s.indexerError(w, r, http.StatusNotFound, "Definizione non presente nel catalogo.")
		return
	}
	it := items[i]
	if !it.Usable() {
		s.indexerError(w, r, http.StatusConflict, "Questa definizione non si può aggiungere: "+view.CatalogAccess(it)+".")
		return
	}
	d := s.indexerBase(r)
	add := &indexerAddData{ID: it.ID, Name: it.Name, Type: view.CatalogTypeText(it.Type), Language: it.Language, Solver: it.Solver}
	if data, entry, err := catalog.Definition(s.opt.Config.DataDir, it.ID); err == nil {
		add.SHA = entry.SHA
		if def, err := cardigann.Parse(data); err == nil {
			add.Links = def.Links
			add.Settings, add.Login = view.IndexerSettings(def, nil), def.Login != nil
			add.Hosts = view.CredentialHosts(def, "", nil)
		}
	}
	if len(add.Links) == 0 {
		add.Links = it.Links
	}
	if _, err := s.opt.Indexers.LocalDefinition(it.ID); err == nil {
		add.Also = true
	}
	d.Add = add
	s.render(w, http.StatusOK, "indexers", "", d)
}

func (s *Server) indexerAdd(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PostFormValue("def"))
	timeout, err := formSeconds(r.PostFormValue("timeout"))
	if id == "" || err != nil {
		s.indexerError(w, r, http.StatusBadRequest, "Definizione o timeout non validi.")
		return
	}
	opts := integrated.AddOptions{BaseURL: r.PostFormValue("base"), Timeout: timeout, Solver: r.PostFormValue("solver")}
	data, entry, derr := catalog.Definition(s.opt.Config.DataDir, id)
	again := "indexers/aggiungi?def=" + url.QueryEscape(id)
	if r.PostFormValue("origine") == "tue" {
		opts.Origin = "local"
		data, derr = s.opt.Indexers.LocalDefinition(id)
		entry.SHA = catalog.BlobSHA(data)
		again += "&origine=tue"
	}
	if derr == nil {
		// The page said where the credentials can go for one version of the
		// definition: another one is shown first.
		opts.DefSHA = entry.SHA
		if r.PostFormValue("versione") != entry.SHA {
			s.ixNote("aggiungi:"+id, false, fmt.Sprintf("«%s» non aggiunto: %s.", id, integrated.ErrOtherDefinition))
			redirect(w, r, again)
			return
		}
		if def, err := cardigann.Parse(data); err == nil {
			opts.Settings = formSettings(r, view.IndexerSettings(def, nil))
		}
	}
	ix := s.opt.Indexers
	s.ixTry("aggiungi:"+id, "La prova di «"+id+"»", "Ricerca di prova di «"+id+"» in corso: si aggiunge solo se trova qualcosa…", func(ctx context.Context) (bool, string, []string) {
		row, pr, err := ix.Add(ctx, id, opts)
		if err != nil {
			return false, fmt.Sprintf("«%s» non aggiunto: %s", id, err), nil
		}
		return true, fmt.Sprintf("Aggiunto «%s»: la ricerca di prova («%s») ha trovato %d %s in %s.", row.Name, integrated.ProbeText, pr.Count,
			view.Plural(pr.Count, "release", "release"), pr.Elapsed.Round(100*time.Millisecond)), pr.Titles
	})
	redirect(w, r, "indexers")
}

// indexerID is the indexer of the path, or a page that says it is not there.
func (s *Server) indexerID(w http.ResponseWriter, r *http.Request) (view.IndexerRow, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		rows, lerr := s.opt.Indexers.Indexers(r.Context())
		if lerr != nil {
			s.indexerError(w, r, http.StatusInternalServerError, "La tabella degli indexer non si legge: "+lerr.Error())
			return view.IndexerRow{}, false
		}
		for _, row := range view.IndexerRows(rows, s.opt.Indexers.DefaultTimeout(), nil, view.IndexerStats{}) {
			if row.ID == id {
				return row, true
			}
		}
	}
	s.indexerError(w, r, http.StatusNotFound, "Indexer non trovato.")
	return view.IndexerRow{}, false
}

func (s *Server) indexerTest(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	ix := s.opt.Indexers
	s.ixTry("prova:"+strconv.FormatInt(row.ID, 10), "La prova di «"+row.Name+"»", "Ricerca di prova di «"+row.Name+"» in corso…", func(ctx context.Context) (bool, string, []string) {
		pr, err := ix.Test(ctx, row.ID)
		if err != nil {
			return false, fmt.Sprintf("Prova di «%s» non riuscita: %s", row.Name, err), nil
		}
		return true, fmt.Sprintf("Prova di «%s»: %d %s per «%s» in %s.", row.Name, pr.Count, view.Plural(pr.Count, "release", "release"),
			integrated.ProbeText, pr.Elapsed.Round(100*time.Millisecond)), pr.Titles
	})
	redirect(w, r, "indexers")
}

func (s *Server) indexerEnable(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	on := r.PostFormValue("attivo") == "1"
	// The switch of the row says how it went (message 518): a notice at the
	// top of the page would move the row under the finger.
	if err := s.opt.Indexers.SetEnabled(r.Context(), row.ID, on); err != nil {
		s.log.Warn("indexer not switched", "indexer", row.ID, "on", on, "err", err)
		s.indexerError(w, r, http.StatusInternalServerError, fmt.Sprintf("«%s» resta com'era: %s", row.Name, err))
		return
	}
	redirect(w, r, fmt.Sprintf("indexers#ix-%d", row.ID)) // the row, for a browser without the script
}

func (s *Server) indexerSet(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	timeout, err := formSeconds(r.PostFormValue("timeout"))
	key := "imposta:" + strconv.FormatInt(row.ID, 10)
	if err != nil {
		s.ixNote(key, false, fmt.Sprintf("«%s»: timeout non valido (secondi, vuoto per %s s).", row.Name, view.TimeoutSeconds(s.opt.Indexers.DefaultTimeout())))
		redirect(w, r, "indexers")
		return
	}
	if err := s.opt.Indexers.SetTimeout(r.Context(), row.ID, timeout); err == nil {
		err = s.opt.Indexers.SetSolver(r.Context(), row.ID, r.PostFormValue("solver"))
		if err != nil {
			s.ixNote(key, false, fmt.Sprintf("«%s»: %s", row.Name, err))
		} else {
			s.ixNote(key, true, fmt.Sprintf("«%s»: impostazioni salvate.", row.Name))
		}
	} else {
		s.ixNote(key, false, fmt.Sprintf("«%s»: %s", row.Name, err))
	}
	redirect(w, r, "indexers")
}

// indexerSettings saves the settings of the definition of an indexer; a
// password left empty keeps the one saved.
func (s *Server) indexerSettings(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	key := "imposta:" + strconv.FormatInt(row.ID, 10)
	if r.PostFormValue("versione") != row.DefSHA {
		s.ixNote(key, false, fmt.Sprintf("«%s»: impostazioni non salvate: %s.", row.Name, integrated.ErrOtherDefinition))
		redirect(w, r, "indexers")
		return
	}
	if err := s.opt.Indexers.SetSettings(r.Context(), row.ID, formSettings(r, row.Settings)); err != nil {
		s.ixNote(key, false, fmt.Sprintf("«%s»: %s", row.Name, err))
	} else {
		msg := fmt.Sprintf("«%s»: impostazioni della definizione salvate.", row.Name)
		if row.LoginHost != "" {
			msg += " La prossima ricerca rifà il login."
		}
		s.ixNote(key, true, msg)
	}
	redirect(w, r, "indexers")
}

// formSettings are the values of the settings fields of the form: a
// checkbox not sent is false; nil when there are none.
func formSettings(r *http.Request, fields []view.IndexerSetting) map[string]string {
	if len(fields) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, f := range fields {
		if f.Type == "info" {
			continue
		}
		v := r.PostFormValue("set-" + f.Name)
		if f.Type == "checkbox" {
			v = strconv.FormatBool(v != "")
		}
		out[f.Name] = v
	}
	return out
}

func (s *Server) indexerDeletePage(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	d := s.indexerBase(r)
	d.Delete = &row
	s.render(w, http.StatusOK, "indexers", "", d)
}

func (s *Server) indexerDelete(w http.ResponseWriter, r *http.Request) {
	row, ok := s.indexerID(w, r)
	if !ok {
		return
	}
	key := "elimina:" + strconv.FormatInt(row.ID, 10)
	if r.PostFormValue("versione") != row.DefSHA {
		// Its number may be of another indexer, added after it was deleted.
		s.ixNote(key, false, fmt.Sprintf("«%s» non eliminato: l'indexer è cambiato da quando hai aperto la pagina.", row.Name))
		redirect(w, r, "indexers")
		return
	}
	if err := s.opt.Indexers.Delete(r.Context(), row.ID); err != nil {
		s.ixNote(key, false, fmt.Sprintf("«%s» non eliminato: %s", row.Name, err))
	} else {
		s.ixNote(key, true, fmt.Sprintf("«%s» eliminato, con i cookie del suo solver.", row.Name))
	}
	redirect(w, r, "indexers")
}

func (s *Server) indexerError(w http.ResponseWriter, r *http.Request, code int, msg string) {
	d := s.indexerBase(r)
	d.Error = msg
	s.render(w, code, "indexers", "", d)
}

// formSeconds reads a timeout in seconds of a form: empty or 0 is
// INDEXER_TIMEOUT.
func formSeconds(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 600 {
		return 0, fmt.Errorf("timeout %q", v)
	}
	return time.Duration(n) * time.Second, nil
}

// sentDays is how far back the table counts the torrents sent from each
// indexer (message 466).
const sentDays = 30

// indexerStats reads what the table says besides the rows: the duration of
// the last searches and the torrents sent in the last sentDays days. What
// is not read is left out, with a line in the log.
func (s *Server) indexerStats(ctx context.Context) view.IndexerStats {
	st := view.IndexerStats{Both: s.opt.Config.IndexerMode == "both"}
	var err error
	if st.Took, err = s.opt.Indexers.Took(); err != nil {
		s.log.Warn("durations of the searches not read", "err", err)
	}
	if st.Rows, err = s.opt.Indexers.Rows(); err != nil {
		s.log.Warn("rows not whole of the searches not read", "err", err)
	}
	if st.Sent, err = s.opt.Store.SentByIndexer(ctx, time.Now().AddDate(0, 0, -sentDays)); err != nil {
		s.log.Warn("torrents sent by indexer not read", "err", err)
	}
	return st
}
