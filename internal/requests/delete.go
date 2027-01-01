package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// TorrentRemover is the part of the qBittorrent client a delete uses. Both
// methods refuse torrents outside the app's category (download.ErrNotOurs).
type TorrentRemover interface {
	Get(ctx context.Context, hash string) (download.Torrent, error)
	Delete(ctx context.Context, hash string, deleteFiles bool) error
}

// ErrDeleteChanged is returned by Execute when the request has downloads or
// imported files that its plan does not list (a search sent a torrent, the
// monitor imported a file): nothing is deleted, the plan is to be made and
// confirmed again.
var ErrDeleteChanged = &UserError{errors.New("la richiesta è cambiata dopo il piano (un nuovo download o un file importato): rifai il piano e conferma di nuovo")}

// ErrTorrentChecking is returned by Execute, with nothing done, when a
// torrent of the request is being checked by the embedded engine: whether
// it is complete, and so whether it seeds on to the minimum or goes now,
// is decided when the check is over. The same for a replacement.
var ErrTorrentChecking = &UserError{errors.New("un torrent della richiesta è in controllo: non si sa ancora se è completo, quindi niente è stato tolto; riprova a controllo finito")}

// checkingNote is what the plan says of a torrent being checked.
const checkingNote = "in controllo: si decide a controllo finito (completo o no, a seminare o via subito); riprova allora"

// ErrFollowNotChosen is returned by Execute for the delete of the last
// season asked for of a followed show, when the plan has no choice for the
// following (AfterSeason). Nothing is deleted.
var ErrFollowNotChosen = &UserError{errors.New("la serie è seguita e questa è l'ultima stagione richiesta: scegli se continuare a seguirla o smettere di seguirla")}

// AfterSeason is what the delete of the last season asked for of a followed
// show does with the following. The season is not taken on again either way
// (the show has seen it), the seasons to come are.
type AfterSeason int

const (
	AfterNotChosen AfterSeason = iota // asked, not chosen yet: Execute refuses
	AfterContinue                     // stays followed: the seasons to come arrive
	AfterStop                         // not followed any more
)

// ErrLastSeason is returned by PlanSeason for the only season of a request:
// deleting it is deleting the request (Plan).
var ErrLastSeason = &UserError{errors.New("è l'unica stagione della richiesta: usa «Elimina tutto»")}

// ErrNoSuchSeason is returned by PlanSeason for a season the request did not
// ask for.
var ErrNoSuchSeason = &UserError{errors.New("la richiesta non ha questa stagione")}

// ErrSeasonZero is returned by PlanSeason for season 0 of a show: the
// specials are not a season to delete as a whole; one special is deleted
// with PlanSpecial, all of them with the request (Plan).
var ErrSeasonZero = &UserError{errors.New("le puntate speciali (stagione 0) non si eliminano come una stagione: vanno via insieme alla richiesta, con «Elimina tutto»")}

// Retirer is what a delete needs from a downloader that seeds to a minimum
// ratio (the embedded engine, a download.Controller): the thresholds in
// force, and Retire for a complete torrent below the minimum.
type Retirer interface {
	SeedRatios() (minimum, maximum float64)
	Retire(ctx context.Context, hash string) error
}

// incompleteDeleter is a downloader that removes a torrent planned as not
// complete only if it is still not complete, looked at when it removes
// (the embedded engine): download.ErrBecameComplete otherwise.
type incompleteDeleter interface {
	DeleteIncomplete(ctx context.Context, hash string, deleteFiles bool) error
}

// BelowMinimum is what «delete everything» does with a complete torrent
// below the minimum ratio, with a downloader that seeds to it (Retirer).
// With qBittorrent, and for the other modes, it does not count.
type BelowMinimum int

const (
	// RetireInBackground leaves the torrent to seed to the minimum ratio;
	// then the engine removes it with its files (Retire).
	RetireInBackground BelowMinimum = iota
	// RemoveNow removes it at once, as at the minimum: a forced removal,
	// only ever on an explicit choice.
	RemoveNow
)

// DeleteMode says how much a delete removes besides the request.
type DeleteMode int

const (
	DeleteAll DeleteMode = iota // request, torrents, downloaded files and library files
	KeepFiles                   // request and torrents; downloads and library files stay on disk
	DBOnly                      // only the request; torrents and files stay
)

// Deleter removes a request together with its torrents, their files and the
// files imported into the library. Downloads are only ever deleted inside
// SavePath (the downloader's SaveRoot), library files only inside MoviesDir or TVDir and
// only the ones recorded as imported.
type Deleter struct {
	Store     *store.Store
	Torrents  TorrentRemover // unused with DBOnly
	SavePath  string
	MoviesDir string
	TVDir     string
	Log       *slog.Logger // slog.Default() when nil
	// StopWait is how long Execute waits for the searches of the request
	// it stops; DefaultStopWait when 0.
	StopWait time.Duration
	Now      func() time.Time // time.Now when nil
	// BelowMinimum is the choice for the complete torrents below the
	// minimum ratio (DeleteAll with a Retirer); the zero value retires.
	BelowMinimum BelowMinimum
	// After is the choice for the following of a show when its last season
	// asked for is deleted (PlanSeason); the zero value is no choice yet.
	After AfterSeason

	afterStop func() // tests: runs in Execute between the stop and the lock
}

// DefaultStopWait is the StopWait of a Deleter that gives none. A search on
// the indexers ends as soon as it is canceled; a send to qBittorrent that
// lasts longer is waited for through the lock of the request.
const DefaultStopWait = 10 * time.Second

func (d *Deleter) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Deleter) log() *slog.Logger {
	if d.Log != nil {
		return d.Log
	}
	return slog.Default()
}

// TorrentPlan is what a delete does with one torrent of the request.
type TorrentPlan struct {
	Season      int // of the grab: a plan of a show is shown by season (R21d)
	Hash        string
	IDs         []string // every hash the grab knows the torrent by
	Title       string   // release title, from the grab
	Adopted     bool     // linked by hand (request adopt, add-torrent)
	Gone        bool     // no longer in qBittorrent: removed earlier, nothing is left to remove or keep
	Name        string   // name in qBittorrent, when found there
	ContentPath string   // as qBittorrent sees it
	Remove      bool     // remove the torrent from qBittorrent
	DeleteFiles bool     // and its files (with Retire: once at the minimum ratio)
	Note        string   // in Italian: why the torrent or its files stay

	// Seeding is set with a downloader that seeds to a minimum ratio
	// (Retirer), for a torrent found there and not kept.
	Seeding  bool
	Complete bool
	// Ratio is the ratio when the plan was made: shown, never part of what
	// is confirmed (it changes all the time); the decision is (Retire).
	Ratio    float64
	MinRatio float64
	// Retire: complete and below the minimum, left to seed to it (Remove
	// is false); the engine then removes it with its files.
	Retire bool
	// Checking: the engine is checking its pieces, so whether it is
	// complete is not known: nothing is decided for it, and the delete is
	// refused (ErrTorrentChecking) until the check is over.
	Checking bool
}

// LibraryPlan is what a delete does with one imported file.
type LibraryPlan struct {
	Season int // of the import: a plan of a show is shown by season (R21d)
	Path   string
	Remove bool
	Note   string // in Italian: why it stays
}

// DeletePlan is what a delete will remove. Plan builds it without changing
// anything, so it can be shown and confirmed first.
type DeletePlan struct {
	Request store.Request
	// Season is the season a plan of PlanSeason deletes; 0 for the whole
	// request (Plan).
	Season int
	// Special is the episode N (> 0) of season 0 that a plan of PlanSpecial
	// deletes; 0 when the plan is not of a special. Season stays 0 for it,
	// so nothing that is about a season (the following, DeleteSeason) runs.
	Special int
	// AskFollow: the season deleted is the last one asked for of a followed
	// show, so the plan asks what to do with the following (After): stay
	// followed (the seasons to come arrive, this one does not come back) or
	// stop. For another season it is false: the following is not about it.
	AskFollow    bool
	After        AfterSeason
	Mode         DeleteMode
	BelowMinimum BelowMinimum
	Library      []LibraryPlan
	Torrents     []TorrentPlan
	// Leftovers are the library folders that stay after the files go, with
	// what keeps them: files the app did not create are never deleted.
	Leftovers []library.Leftover
	// Junk is system litter (.DS_Store...) removed with the folders that go.
	Junk []string

	// seen is what the plan was made from: the grabs and the imports of the
	// request. Execute refuses when they are no longer the same.
	seen snapshot
	// dropGrabs and dropImports are the rows of a special that go with it
	// (PlanSpecial): not the ones whose torrent or file another special
	// keeps.
	dropGrabs, dropImports []int64
}

// snapshot is the grabs and the imports of a request, by ID, and the grabs
// still reserved: a send halfway when the plan was read. When it ends, the
// grab is no longer reserved and the plan, which could not see its torrent,
// is to be made again.
type snapshot struct{ grabs, imports, reserved []int64 }

// takeSnapshot reads the snapshot of a request.
//
// For a season (season > 0) it is what the delete of the season is made
// from: the grabs of the season and those of other seasons that share a
// torrent with them (they keep it), and the imports of the season. Anything
// else of the request may change meanwhile.
func takeSnapshot(ctx context.Context, st *store.Store, requestID int64, season int) (snapshot, error) {
	var sn snapshot
	grabs, err := st.Grabs(ctx, requestID)
	if err != nil {
		return sn, err
	}
	if season > 0 {
		grabs = seasonGrabs(grabs, season)
	}
	for _, g := range grabs {
		sn.grabs = append(sn.grabs, g.ID)
		if g.State == store.GrabReserved {
			sn.reserved = append(sn.reserved, g.ID)
		}
	}
	imports, err := st.Imports(ctx, requestID)
	if err != nil {
		return sn, err
	}
	for _, im := range imports {
		if season > 0 && im.Season != season {
			continue
		}
		sn.imports = append(sn.imports, im.ID)
	}
	slices.Sort(sn.grabs)
	slices.Sort(sn.imports)
	slices.Sort(sn.reserved)
	return sn, nil
}

// snapshot reads again what the plan was made from: for a plan of a special
// that is takeSpecialSnapshot, otherwise takeSnapshot.
func (p DeletePlan) snapshot(ctx context.Context, st *store.Store) (snapshot, error) {
	if p.Special > 0 {
		return takeSpecialSnapshot(ctx, st, p.Request.ID, p.Special)
	}
	return takeSnapshot(ctx, st, p.Request.ID, p.Season)
}

func (a snapshot) equal(b snapshot) bool {
	return slices.Equal(a.grabs, b.grabs) && slices.Equal(a.imports, b.imports) && slices.Equal(a.reserved, b.reserved)
}

// libraryRoot is the library folder of the request's kind.
func (d *Deleter) libraryRoot(req store.Request) (root, key string) {
	if req.Kind == string(tmdb.KindShow) {
		return d.TVDir, "TV_DIR"
	}
	return d.MoviesDir, "MOVIES_DIR"
}

// seasonGrabs is the grabs of a season and those of other seasons that
// share a torrent with them.
func seasonGrabs(grabs []store.Grab, season int) []store.Grab {
	ids := map[string]bool{}
	for _, g := range grabs {
		if g.Season == season {
			for _, id := range g.IDs() {
				ids[id] = true
			}
		}
	}
	var out []store.Grab
	for _, g := range grabs {
		if g.Season == season || slices.ContainsFunc(g.IDs(), func(id string) bool { return ids[id] }) {
			out = append(out, g)
		}
	}
	return out
}

// Plan reads the request and its torrents and decides what to remove.
func (d *Deleter) Plan(ctx context.Context, requestID int64, mode DeleteMode) (DeletePlan, error) {
	req, err := d.Store.Request(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	return d.plan(ctx, req, 0, mode)
}

// PlanSeason is Plan for one season of a show: its torrents (but not one
// that another season of the request has too: it stays), its files in the
// library and its rows. The rest of the request stays as it is. It refuses
// the only season of a request (ErrLastSeason), a season not asked for
// (ErrNoSuchSeason), season 0 of a show (ErrSeasonZero: the specials are
// deleted with the request). A delete of a season never touches the
// specials: their grabs, imports, items and saved rows are season 0, and
// season > 0 filters them out everywhere. For a show followed from the season or from one before
// it the plan asks what to do with the following (AskFollow, with the
// choice of the Deleter, After).
func (d *Deleter) PlanSeason(ctx context.Context, requestID int64, season int, mode DeleteMode) (DeletePlan, error) {
	req, err := d.Store.Request(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	if req.Kind == string(tmdb.KindShow) && season == 0 {
		return DeletePlan{}, ErrSeasonZero
	}
	if req.Kind != string(tmdb.KindShow) || season <= 0 {
		return DeletePlan{}, ErrNoSuchSeason
	}
	items, err := d.Store.Items(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	asked := map[int]bool{}
	for _, it := range items {
		if it.Season > 0 {
			asked[it.Season] = true
		}
	}
	switch {
	case !asked[season]:
		return DeletePlan{}, ErrNoSuchSeason
	case len(asked) == 1:
		return DeletePlan{}, ErrLastSeason
	}
	plan, err := d.plan(ctx, req, season, mode)
	if err != nil {
		return DeletePlan{}, err
	}
	if req.Followed && season == slices.Max(askedSeasons(asked)) {
		plan.AskFollow, plan.After = true, d.After
	}
	return plan, nil
}

// plan is Plan (season 0) and PlanSeason.
func (d *Deleter) plan(ctx context.Context, req store.Request, season int, mode DeleteMode) (DeletePlan, error) {
	requestID := req.ID
	all, err := d.Store.Grabs(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	grabs, shared := all, map[string][]int{} // shared: the other seasons that have a torrent too
	if season > 0 {
		grabs = nil
		for _, g := range all {
			if g.Season == season {
				grabs = append(grabs, g)
			}
		}
		for _, g := range seasonGrabs(all, season) {
			if g.Season != season {
				for _, id := range g.IDs() {
					shared[id] = append(shared[id], g.Season)
				}
			}
		}
	}
	plan := DeletePlan{Request: req, Season: season, Mode: mode, BelowMinimum: d.BelowMinimum}
	if plan.seen, err = takeSnapshot(ctx, d.Store, requestID, season); err != nil {
		return DeletePlan{}, err
	}
	imports, err := d.Store.Imports(ctx, requestID)
	if err != nil {
		return DeletePlan{}, err
	}
	root, key := d.libraryRoot(req)
	var removing []string
	for _, im := range imports {
		if season > 0 && im.Season != season {
			continue
		}
		lp := LibraryPlan{Path: im.Dest, Season: im.Season}
		switch {
		case mode == DBOnly:
			lp.Note = "tenuto (-db-only)"
		case mode == KeepFiles:
			lp.Note = "tenuto (-keep-files)"
		case root == "":
			lp.Note = "tenuto: " + key + " non impostata"
		case !library.Inside(root, im.Dest):
			lp.Note = fmt.Sprintf("tenuto: non è dentro %s (%s)", key, root)
		default:
			lp.Remove = true
			removing = append(removing, im.Dest)
		}
		plan.Library = append(plan.Library, lp)
	}
	plan.Leftovers = library.Leftovers(root, removing)
	plan.Junk = library.Junk(root, removing)
	seen := map[string]bool{}
	for _, g := range grabs {
		if slices.ContainsFunc(g.IDs(), func(id string) bool { return seen[id] }) {
			continue // the same torrent as an earlier grab
		}
		for _, id := range g.IDs() {
			seen[id] = true
		}
		if others := sharedSeasons(g, shared); len(others) > 0 {
			plan.Torrents = append(plan.Torrents, TorrentPlan{Season: g.Season, Hash: strings.ToLower(g.InfoHash), IDs: g.IDs(), Title: g.Title, Adopted: g.Method == MethodAdopted,
				Note: "tenuto: serve anche alla stagione " + others + sharedPackSpace})
			continue
		}
		tp, err := d.planTorrent(ctx, requestID, mode, g)
		if err != nil {
			return DeletePlan{}, err
		}
		plan.Torrents = append(plan.Torrents, tp)
	}
	return plan, nil
}

// sharedPackSpace follows the note of a torrent kept for the other seasons
// of its pack (G2-7): its room in the downloads is not freed by this season.
const sharedPackSpace = "; lo spazio nei download si libera quando togli tutte le stagioni del pacchetto"

// sharedSeasons lists, in a sentence, the other seasons of the request that
// have the torrent of g too ("2", "2, 3"); empty when none.
func sharedSeasons(g store.Grab, shared map[string][]int) string {
	var seasons []int
	for _, id := range g.IDs() {
		seasons = append(seasons, shared[id]...)
	}
	slices.Sort(seasons)
	seasons = slices.Compact(seasons)
	out := make([]string, len(seasons))
	for i, s := range seasons {
		out[i] = fmt.Sprint(s)
	}
	return strings.Join(out, ", ")
}

func (d *Deleter) planTorrent(ctx context.Context, requestID int64, mode DeleteMode, g store.Grab) (TorrentPlan, error) {
	tp := TorrentPlan{Season: g.Season, Hash: strings.ToLower(g.InfoHash), IDs: g.IDs(), Title: g.Title, Adopted: g.Method == MethodAdopted}
	if mode == DBOnly {
		tp.Note = "tenuto con i file (-db-only)"
		return tp, nil
	}
	ids, err := d.Store.RequestsWithHashes(ctx, tp.IDs...)
	if err != nil {
		return tp, err
	}
	var others []string
	for _, id := range ids {
		if id != requestID {
			others = append(others, fmt.Sprint(id))
		}
	}
	if len(others) > 0 {
		tp.Note = "tenuto: serve anche alla richiesta " + strings.Join(others, ", ")
		return tp, nil
	}
	t, err := getTorrent(ctx, d.Torrents, tp.IDs...)
	switch {
	case errors.Is(err, download.ErrNoTorrent) && g.State == store.GrabReserved:
		// Not there yet: a send is halfway, or a process died in the
		// middle of one and the monitor did not settle it yet
		// (settleReserved, after reservedGrace). Either way nothing to
		// remove now; a send that ends changes the plan (snapshot).
		tp.Note = "invio del torrent in corso: conferma dopo l'invio per toglierlo"
		if d.now().Sub(g.SentAt) >= reservedGrace {
			tp.Note = "invio rimasto a metà: il torrent potrebbe non esserci"
		}
		return tp, nil
	case errors.Is(err, download.ErrNoTorrent):
		tp.Gone, tp.Note = true, "non è più fra i download"
		if g.State == store.GrabReplaced {
			how := "sostituito"
			if strings.HasPrefix(g.Note, "sostituito a mano") {
				how = "sostituito a mano"
			}
			tp.Note = how + " e già tolto"
		}
		return tp, nil
	case errors.Is(err, download.ErrNotOurs):
		tp.Note = download.Elsewhere(d.Torrents) + ", non toccato"
		return tp, nil
	case err != nil:
		return tp, fmt.Errorf("check torrent %s: %w", tp.Hash, err)
	}
	tp.Name, tp.ContentPath, tp.Remove = t.Name, t.ContentPath, true
	tp.DeleteFiles, tp.Note = d.pathVerdict(mode, t.ContentPath)
	if tp.DeleteFiles {
		tp.DeleteFiles, tp.Note = d.sharedVerdict(ctx, t)
	}
	if s := seedDecision(d.Torrents, t, mode == DeleteAll, d.BelowMinimum); s.Seeding {
		tp.Seeding, tp.Complete, tp.Ratio, tp.MinRatio, tp.Retire = true, s.Complete, s.Ratio, s.MinRatio, s.Retire
		tp.Remove = !tp.Retire
		if s.Checking {
			tp.Checking, tp.Remove, tp.Retire, tp.DeleteFiles, tp.Note = true, false, false, false, checkingNote
		}
	}
	return tp, nil
}

// retires is the decision for a torrent of a downloader that seeds to a
// minimum ratio (disposal.go): only a removal with its files (for a delete,
// «delete everything»), with the retiring choice, leaves a complete torrent
// below the minimum to seed to it. One not complete goes at once with its
// files (a download stopped halfway, decided on 11 November), one at the
// minimum or over it too; with -keep-files the torrent goes at once and its
// files stay (decided on 13 November).
func retires(withFiles bool, below BelowMinimum, complete bool, ratio, minimum float64) bool {
	return withFiles && below == RetireInBackground && complete && ratio < minimum
}

// sameSeedDecisions reads again the torrents of a plan that seed to a
// minimum ratio and reports whether each one would still be decided the same
// way (retired or removed at once): the ratio grows, a download completes,
// the minimum changes. Nothing is changed by it.
func (d *Deleter) sameSeedDecisions(ctx context.Context, plan DeletePlan) (bool, error) {
	r, ok := d.Torrents.(Retirer)
	if !ok {
		return true, nil
	}
	minimum, _ := r.SeedRatios()
	for _, tp := range plan.Torrents {
		if !tp.Seeding || (!tp.Remove && !tp.Retire) {
			continue
		}
		t, err := getTorrent(ctx, d.Torrents, tp.IDs...)
		switch {
		case errors.Is(err, download.ErrNoTorrent), errors.Is(err, download.ErrNotOurs):
			continue // gone meanwhile: Execute says so for the torrent
		case err != nil:
			return false, fmt.Errorf("check torrent %s: %w", tp.Hash, err)
		}
		if t.Checking {
			d.log().Warn("a torrent of the request started a check since the delete plan: nothing deleted", "request", plan.Request.ID, "hash", tp.Hash)
			return false, ErrTorrentChecking
		}
		if retires(plan.Mode == DeleteAll, plan.BelowMinimum, t.Progress >= 1, t.Ratio, minimum) != tp.Retire {
			d.log().Warn("seeding decision changed since the delete plan: nothing deleted", "request", plan.Request.ID, "hash", tp.Hash,
				"retire_in_plan", tp.Retire, "progress", t.Progress, "ratio", t.Ratio, "minimum", minimum)
			return false, nil
		}
	}
	return true, nil
}

// filesRemovable reports whether the files of a torrent of ours may be
// deleted with it: only when they are strictly inside QBT_SAVE_PATH, never
// with the setting empty or before the torrent has its metadata. It is the
// one rule of every removal that deletes files: a deletion, an adoption that
// replaces (which also keeps the files the new torrent uses), the
// replacement of a blocked download. The rollback of an adoption (takeBack)
// never deletes files.
func filesRemovable(savePath, contentPath string) bool {
	return download.FilesRemovable(savePath, contentPath)
}

// pathVerdict says whether the files at contentPath may be deleted, as to
// the mode and their path, and why not; filesVerdict decides after it.
func (d *Deleter) pathVerdict(mode DeleteMode, contentPath string) (bool, string) {
	switch {
	case mode == KeepFiles:
		return false, "file tenuti (-keep-files)"
	case strings.TrimSpace(contentPath) == "":
		return false, "il torrent non ha ancora ricevuto i metadati: non c'è nessun file da togliere"
	case d.SavePath == "":
		return false, "file tenuti: QBT_SAVE_PATH non impostata"
	case filepath.Clean(contentPath) == filepath.Clean(d.SavePath):
		return false, fmt.Sprintf("i file NON vengono toccati: il percorso è la cartella dei download stessa (%s)", d.SavePath)
	case !filesRemovable(d.SavePath, contentPath):
		return false, fmt.Sprintf("i file NON vengono toccati: si trovano in %s, fuori da %s", contentPath, d.SavePath)
	}
	return true, ""
}

// TorrentOutcome is what a delete did with one torrent.
type TorrentOutcome struct {
	TorrentPlan
	Removed      bool
	FilesDeleted bool
	// Retired: left to seed to the minimum ratio (TorrentPlan.Retire).
	Retired bool
	Err     error
}

// LibraryOutcome is what a delete did with one imported file.
type LibraryOutcome struct {
	LibraryPlan
	Removed bool
	Err     error
}

// DeleteOutcome is what a delete did.
type DeleteOutcome struct {
	Library   []LibraryOutcome
	Torrents  []TorrentOutcome
	Leftovers []library.Leftover // library folders left because of files that are not ours
	Junk      []string           // system junk removed with the folders
}

// Execute carries out a plan: library files first (then the folders left
// empty, up to the library folder excluded), then the torrents, each checked
// again right before it is removed (category and path of its files). The
// request leaves the database only if everything that had to go went;
// otherwise it stays, so the delete can be tried again.
//
// First it stops the searches of the request in this process and waits for
// them to end, at most StopWait and without any lock: a search on the
// indexers is canceled, a send to qBittorrent already started is not. Then
// it runs under the lock of the request, so that the monitor and the
// searches of this process are not halfway through it (a send still going
// is waited for here; a search that started between the stop and the lock
// is stopped then, without waiting), and it checks first that the request
// has the grabs
// and imports the plan was made from (ErrDeleteChanged otherwise, with
// nothing removed: a torrent sent meanwhile is in the next plan). The
// transaction that deletes the request checks it once more, for another
// process.
func (d *Deleter) Execute(ctx context.Context, plan DeletePlan) (DeleteOutcome, error) {
	wait := cmp.Or(d.StopWait, DefaultStopWait)
	if n, ended := d.Store.RequestSearches().Stop(ctx, plan.Request.ID, wait); n > 0 {
		if ended {
			d.log().Info("searches of the request stopped for the delete", "request", plan.Request.ID, "runs", n)
		} else {
			d.log().Warn("searches of the request not ended in time: the delete waits for the lock of the request", "request", plan.Request.ID, "runs", n, "waited", wait)
		}
	}
	if d.afterStop != nil {
		d.afterStop()
	}
	unlock, err := d.Store.RequestLocks().Lock(ctx, plan.Request.ID)
	if err != nil {
		return DeleteOutcome{}, err
	}
	defer unlock()
	// A run that took the lock between the stop and here was not seen by
	// it: stop it now, without waiting (it waits for this lock to end).
	if n, _ := d.Store.RequestSearches().Stop(ctx, plan.Request.ID, 0); n > 0 {
		d.log().Info("searches of the request started before the delete took the lock stopped", "request", plan.Request.ID, "runs", n)
	}
	if now, err := plan.snapshot(ctx, d.Store); err != nil {
		return DeleteOutcome{}, err
	} else if !now.equal(plan.seen) {
		d.log().Warn("request changed since the delete plan: nothing deleted", "request", plan.Request.ID)
		return DeleteOutcome{}, ErrDeleteChanged
	}
	if plan.AskFollow && plan.After == AfterNotChosen {
		return DeleteOutcome{}, ErrFollowNotChosen
	}
	if plan.Season > 0 {
		// Whether the plan asks about the following, and what its answer
		// does, depend on how the show is followed.
		req, err := d.Store.Request(ctx, plan.Request.ID)
		if err != nil {
			return DeleteOutcome{}, err
		}
		if req.Followed != plan.Request.Followed || req.SeenSeason != plan.Request.SeenSeason {
			d.log().Warn("following of the request changed since the delete plan: nothing deleted", "request", plan.Request.ID)
			return DeleteOutcome{}, ErrDeleteChanged
		}
	}
	if slices.ContainsFunc(plan.Torrents, func(tp TorrentPlan) bool { return tp.Checking }) {
		d.log().Warn("a torrent of the request is being checked: nothing deleted", "request", plan.Request.ID)
		return DeleteOutcome{}, ErrTorrentChecking
	}
	if same, err := d.sameSeedDecisions(ctx, plan); err != nil {
		return DeleteOutcome{}, err
	} else if !same {
		return DeleteOutcome{}, ErrDeleteChanged
	}
	var res DeleteOutcome
	var failed int
	root, _ := d.libraryRoot(plan.Request)
	dirs := map[string]bool{}
	for _, lp := range plan.Library {
		o := LibraryOutcome{LibraryPlan: lp}
		if lp.Remove {
			if err := library.Remove(root, lp.Path); err != nil {
				o.Err = err
				failed++
			} else {
				o.Removed = true
				dirs[filepath.Dir(lp.Path)] = true
				d.log().Info("library file removed", "request", plan.Request.ID, "path", lp.Path)
			}
		}
		res.Library = append(res.Library, o)
	}
	var removedFiles []string
	for _, o := range res.Library {
		if o.Removed {
			removedFiles = append(removedFiles, o.Path)
		}
	}
	// Junk goes only from folders that end up empty, and only inside the library.
	for _, p := range library.Junk(root, removedFiles) {
		if err := library.Remove(root, p); err != nil {
			d.log().Warn("system junk not removed", "path", p, "err", err)
			continue
		}
		res.Junk = append(res.Junk, p)
	}
	for dir := range dirs {
		library.PruneDirs(root, dir)
	}
	res.Leftovers = library.Leftovers(root, removedFiles)

	out := make([]TorrentOutcome, 0, len(plan.Torrents))
	for _, tp := range plan.Torrents {
		o := TorrentOutcome{TorrentPlan: tp}
		switch {
		case tp.Remove:
			d.remove(ctx, plan, &o)
		case tp.Retire:
			d.retire(ctx, plan, &o)
		}
		if o.Err != nil {
			failed++
		}
		out = append(out, o)
	}
	res.Torrents = out
	if failed > 0 {
		if plan.Special > 0 {
			return res, fmt.Errorf("special %d of request %d not deleted: %d files or torrents could not be removed", plan.Special, plan.Request.ID, failed)
		}
		if plan.Season > 0 {
			return res, fmt.Errorf("season %d of request %d not deleted: %d files or torrents could not be removed", plan.Season, plan.Request.ID, failed)
		}
		return res, fmt.Errorf("request %d not deleted: %d files or torrents could not be removed", plan.Request.ID, failed)
	}
	err = d.Store.Tx(ctx, func(tx *store.Store) error {
		now, err := plan.snapshot(ctx, tx)
		if err != nil {
			return err
		}
		if !now.equal(plan.seen) {
			return ErrDeleteChanged
		}
		if plan.Special > 0 {
			if err := tx.DeleteSpecial(ctx, plan.Request.ID, plan.Special, plan.dropGrabs, plan.dropImports); err != nil {
				return err
			}
			msg := fmt.Sprintf("speciale %s eliminato (%d file dalla libreria, %d torrent)", SpecialCode(plan.Special), countRemoved(res.Library), countTorrents(out))
			return tx.AddEvent(ctx, store.Event{RequestID: plan.Request.ID, Kind: EventSpecialDeleted, Message: msg})
		}
		if plan.Season > 0 {
			// The following the plan was made for: the question, and its
			// answer, are about it.
			req, err := tx.Request(ctx, plan.Request.ID)
			if err != nil {
				return err
			}
			if req.Followed != plan.Request.Followed || req.SeenSeason != plan.Request.SeenSeason {
				return ErrDeleteChanged
			}
			if err := tx.DeleteSeason(ctx, plan.Request.ID, plan.Season); err != nil {
				return err
			}
			// A season deleted by hand stays seen: the scheduler does not take
			// it on again (a followed show only; the plan asks about the
			// following itself for the last season asked for).
			if err := tx.RaiseSeen(ctx, plan.Request.ID, plan.Season); err != nil {
				return err
			}
			msg := fmt.Sprintf("stagione %d eliminata (%d file dalla libreria, %d torrent)", plan.Season, countRemoved(res.Library), countTorrents(out))
			switch {
			case plan.AskFollow && plan.After == AfterContinue:
				msg += "; resta seguita"
			case plan.AskFollow && plan.After == AfterStop:
				if err := tx.SetFollowing(ctx, plan.Request.ID, false, 0); err != nil {
					return err
				}
				msg += "; non più seguita"
			}
			if err := tx.AddEvent(ctx, store.Event{RequestID: plan.Request.ID, Kind: EventSeasonDeleted, Message: msg}); err != nil {
				return err
			}
			if plan.AskFollow && plan.After == AfterStop {
				// Not followed any more: settled at once, not at the next
				// round (R20h, D53).
				after, err := tx.Request(ctx, plan.Request.ID)
				if err != nil {
					return err
				}
				if _, err := settle(ctx, tx, d.log(), after, req.CompletedAt, d.now()); err != nil {
					return err
				}
			}
			return nil
		}
		return tx.DeleteRequest(ctx, plan.Request.ID)
	})
	if err != nil {
		if errors.Is(err, ErrDeleteChanged) {
			d.log().Warn("request changed while it was being deleted (another process): it stays, with what came meanwhile", "request", plan.Request.ID)
		}
		return res, err
	}
	removed, retired := 0, 0
	for _, o := range out {
		if o.Removed {
			removed++
		}
		if o.Retired {
			retired++
		}
	}
	if plan.Special > 0 {
		d.log().Info("special deleted", "request", plan.Request.ID, "title", plan.Request.Title, "episode", plan.Special, "torrents", removed,
			"torrents_seeding_to_the_minimum", retired, "library_files", len(res.Library))
		return res, nil
	}
	if plan.Season > 0 {
		if plan.AskFollow && plan.After == AfterStop {
			if _, err := MarkFinished(ctx, d.Store, d.log(), plan.Request.ID); err != nil {
				d.log().Warn("mark request finished", "request", plan.Request.ID, "err", err)
			}
		}
		d.log().Info("season deleted", "request", plan.Request.ID, "title", plan.Request.Title, "season", plan.Season, "torrents", removed,
			"torrents_seeding_to_the_minimum", retired, "library_files", len(res.Library))
		return res, nil
	}
	d.log().Info("request deleted", "request", plan.Request.ID, "title", plan.Request.Title, "torrents", removed,
		"torrents_seeding_to_the_minimum", retired, "library_files", len(res.Library))
	return res, nil
}

// EventSeasonDeleted is the event of a season deleted from a request.
const EventSeasonDeleted = "season_deleted"

// EventSpecialDeleted is the event of a special deleted from a request.
const EventSpecialDeleted = "special_deleted"

func countRemoved(lib []LibraryOutcome) int {
	n := 0
	for _, o := range lib {
		if o.Removed {
			n++
		}
	}
	return n
}

func countTorrents(out []TorrentOutcome) int {
	n := 0
	for _, o := range out {
		if o.Removed || o.Retired {
			n++
		}
	}
	return n
}

// fresh reads again the torrent of an outcome right before it is acted on;
// false when there is nothing to act on (gone, no longer ours, an error).
func (d *Deleter) fresh(ctx context.Context, o *TorrentOutcome) (download.Torrent, bool) {
	t, err := getTorrent(ctx, d.Torrents, o.IDs...)
	switch {
	case errors.Is(err, download.ErrNoTorrent):
		o.Note = "non è più fra i download"
		return t, false
	case errors.Is(err, download.ErrNotOurs):
		o.Note = "passato " + download.Elsewhere(d.Torrents) + ", non toccato"
		return t, false
	case err != nil:
		o.Err = err
		return t, false
	}
	return t, true
}

// retire leaves a complete torrent below the minimum ratio to seed to it:
// the engine removes it at the minimum, with its files. A torrent that
// cannot be retired (no longer complete: ErrNotComplete) is an error, and
// the request stays: never a forced removal in its place.
func (d *Deleter) retire(ctx context.Context, plan DeletePlan, o *TorrentOutcome) {
	t, ok := d.fresh(ctx, o)
	if !ok {
		return
	}
	if err := d.Torrents.(Retirer).Retire(ctx, t.Hash); err != nil {
		o.Err = err
		return
	}
	o.Retired = true
	d.log().Info("torrent left to seed to the minimum ratio", "request", plan.Request.ID, "hash", o.Hash, "name", t.Name,
		"ratio", t.Ratio, "minimum", o.MinRatio, "content_path", t.ContentPath)
}

func (d *Deleter) remove(ctx context.Context, plan DeletePlan, o *TorrentOutcome) {
	t, ok := d.fresh(ctx, o)
	if !ok {
		return
	}
	files := false
	if o.DeleteFiles {
		// The files may have moved since the plan: decide on the fresh path.
		files, o.Note = d.pathVerdict(plan.Mode, t.ContentPath)
		if files {
			files, o.Note = d.sharedVerdict(ctx, t)
		}
		o.ContentPath = t.ContentPath
	}
	seed := SeedState{Seeding: o.Seeding, Complete: o.Complete, Ratio: t.Ratio, MinRatio: o.MinRatio, WithFiles: plan.Mode == DeleteAll}
	// Planned as not complete, it goes at once whatever the ratio: the
	// engine checks again, at the removal, that it still is not, and if it
	// is by now it is decided again with the default (completedMeanwhile).
	r, err := removeDecided(ctx, d.Torrents, t.Hash, seed, files, d.log().With("request", plan.Request.ID))
	if r.completed {
		o.Complete, o.Ratio = true, r.ratio
		switch {
		case errors.Is(err, download.ErrNoTorrent):
			o.Note = "non è più fra i download"
			return
		case errors.Is(err, download.ErrNotOurs):
			o.Note = "passato " + download.Elsewhere(d.Torrents) + ", non toccato"
			return
		}
	}
	if err != nil {
		o.Err = err
		return
	}
	if r.retired {
		o.Retired, o.Note = true, "completato nel frattempo: lasciato a seminare fino al minimo di rapporto"
		return
	}
	if r.kept {
		o.Note = "file tenuti: " + keptMeanwhile
	}
	o.Removed, o.FilesDeleted = true, r.gone
	seed.Complete, seed.Ratio = o.Complete, t.Ratio
	if r.completed {
		seed.Ratio = r.ratio
	}
	d.log().Info("torrent removed", append([]any{"request", plan.Request.ID, "hash", o.Hash, "name", t.Name,
		"delete_files", r.gone, "content_path", t.ContentPath, "save_path", d.SavePath}, seed.seedAttrs()...)...)
}

// sharedVerdict is filesVerdict for a deletion, after pathVerdict: the
// files stay when another torrent of the client has files in the same place,
// or when the others cannot be read.
func (d *Deleter) sharedVerdict(ctx context.Context, t download.Torrent) (bool, string) {
	if files, why := filesVerdict(ctx, d.Torrents, d.SavePath, t, nil, d.log()); !files {
		return false, "file tenuti: " + why
	}
	return true, ""
}

// askedSeasons lists the seasons of a set, for slices.Max.
func askedSeasons(asked map[int]bool) []int {
	out := make([]int, 0, len(asked))
	for n := range asked {
		out = append(out, n)
	}
	return out
}
