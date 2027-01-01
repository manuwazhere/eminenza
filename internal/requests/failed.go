package requests

import (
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

// The ways out of a failed import, from the panel (message 389, G1-4): each
// one is a plan to confirm, made again at the confirmation, which does
// nothing when it differs from the one shown.
//
//   - FailedRetry puts the import back in the queue, as `request import`
//     (RetryImports) does for the grab: the monitor tries it again;
//   - FailedAsIs imports the files of a show as they are, under the folder of
//     the show with their path in the torrent: nothing says which episodes
//     they are, Jellyfin reads their names;
//   - FailedDiscard discards the release for good, takes its torrent away
//     with the one decision of every removal and searches the item again;
//   - FailedMatch matches a pack in absolute numbering to the episodes of
//     TMDB and saves the matching (absolute.go): its plan reads TMDB, so its
//     confirmation makes it again before taking the lock;
//   - FailedSeries takes the torrent of a pack of several seasons for all of
//     them (series.go, «Prendi la serie completa»): only for a grab whose
//     title says several seasons; it reads TMDB too;
//   - FailedTitles and FailedNumbers import each file as the episode of its
//     title, or of its number, when the two are not the same (titles.go): only
//     for an import stopped for that.
type FailedAction string

const (
	FailedRetry   FailedAction = "riprova"
	FailedAsIs    FailedAction = "cosi"
	FailedDiscard FailedAction = "scarta"
	FailedMatch   FailedAction = "abbina"
	FailedSeries  FailedAction = "serie"
	FailedTitles  FailedAction = "titoli"
	FailedNumbers FailedAction = "numeri"
)

// Errors of the ways out of a failed import.
var (
	// ErrFailedChanged: the plan made again at the confirmation differs from
	// the one shown; nothing was done.
	ErrFailedChanged = errors.New("nel frattempo qualcosa è cambiato: niente è stato fatto")
	// ErrNotFailed: the grab is not a failed import (any more).
	ErrNotFailed = errors.New("il download non è un import non riuscito")
	// ErrFailedAction: an action that is not one of the three, or «importa così
	// com'è» for a movie.
	ErrFailedAction = errors.New("azione non valida per questo download")
	// ErrFailedInLibrary: the grab has files in the library already (an
	// import stopped halfway): it is not discarded from here.
	ErrFailedInLibrary = errors.New("il download ha già dei file in libreria: per toglierlo elimina la voce dalla richiesta")
	// ErrFailedSwap: the grab has a swap of the library journalled: it needs
	// the swap to be dealt with first.
	ErrFailedSwap = errors.New("c'è una sostituzione in libreria a metà per questo download: riprova più tardi")
)

// failedDiscardReason is why the release of a failed import discarded by hand
// is not taken again.
const failedDiscardReason = "import non riuscito, scartata a mano"

// EventFailedAsIs and EventFailedDiscarded are the events of the ways out.
const (
	EventFailedAsIs      = "imported_as_is"
	EventFailedDiscarded = "failed_discarded"
)

// FailedFile is a file of the plan: where it goes in the library.
type FailedFile struct {
	Source string
	Dest   string
}

// FailedPlan is what a way out of a failed import does.
type FailedPlan struct {
	// By is who confirmed it, for FailedSeries: who shows the plan says it, and
	// it is the program otherwise (Chooser).
	By      Chooser
	Request store.Request
	Grab    store.Grab
	Action  FailedAction
	// Files are, for FailedRetry, what the import would do now (Problem says
	// why it would fail again, when it would); for FailedAsIs, the files
	// that go in the library.
	Files   []FailedFile
	Problem string
	// Cause is what Problem is, where the page has something to advise for it.
	Cause FailedCause
	// The torrent, for FailedDiscard: as in a cancel (CancelTorrent).
	Torrent     CancelTorrent
	DeleteFiles bool
	FilesWhy    string
	ContentPath string
	Seed        SeedState
	Progress    float64
	// Match is the matching of FailedMatch (Problem says why it cannot be
	// saved, when it cannot).
	Match *MatchPlan
	// Series is the plan of FailedSeries (Problem says why it cannot be
	// confirmed, when it cannot).
	Series *SeriesPlan
	aside
}

// aside is what the way out of a download set aside (leave.go) finds: Coming
// are the downloads on their way with episodes of it, AllThere says that the
// library has every one from others.
type aside struct {
	Coming   []store.Grab
	AllThere bool
}

// Key is what a confirmation stands for: two plans with the same key do the
// same thing (the ratio of the torrent is read again at the time).
func (p FailedPlan) Key() string {
	var b strings.Builder
	fmt.Fprintf(&b, "r%d g%d:%s a=%s t=%s files=%t problem=%q", p.Request.ID, p.Grab.ID, p.Grab.State, p.Action, p.Torrent, p.DeleteFiles, p.Problem)
	for _, f := range p.Files {
		fmt.Fprintf(&b, " %q>%q", f.Source, f.Dest)
	}
	for _, g := range p.Coming {
		fmt.Fprintf(&b, " coming:%d", g.ID)
	}
	b.WriteString(p.Match.key())
	if p.Series != nil {
		b.WriteString(" series:" + p.Series.Key())
	}
	return b.String()
}

// FailedResult is what a way out did, in Italian.
type FailedResult struct {
	Grab  store.Grab
	Lines []string
	// Replaced is what happened to the torrents of the downloads replaced
	// by «Prendi la serie completa» (G2-6c).
	Replaced AdoptResult
}

// IsFailedUserError reports whether err is a refusal of a way out that the
// person reads as it is.
func IsFailedUserError(err error) bool {
	for _, target := range []error{ErrFailedChanged, ErrSeriesChanged, ErrNotFailed, ErrFailedAction, ErrFailedInLibrary, ErrFailedSwap, ErrTorrentChecking, ErrCancelBusy, ErrReplacementChanged} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// FailedActions lists the ways out a failed grab of a request of kind has.
func FailedActions(kind string) []FailedAction {
	if kind == string(tmdb.KindShow) {
		return []FailedAction{FailedTitles, FailedNumbers, FailedRetry, FailedSeries, FailedMatch, FailedAsIs, FailedDiscard}
	}
	return []FailedAction{FailedRetry, FailedDiscard}
}

// failedGrab reads the request and its grab whose import failed, with the
// errors of a plan: ErrNotFailed, ErrFailedSwap.
func (s *Service) failedGrab(ctx context.Context, requestID, grabID int64) (store.Request, store.Grab, error) {
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		return store.Request{}, store.Grab{}, err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return store.Request{}, store.Grab{}, err
	}
	i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == grabID })
	if i < 0 || grabs[i].State != store.GrabImportFailed {
		return store.Request{}, store.Grab{}, ErrNotFailed
	}
	if has, err := s.Store.HasSwapForGrab(ctx, grabs[i].ID); err != nil {
		return store.Request{}, store.Grab{}, err
	} else if has {
		return store.Request{}, store.Grab{}, ErrFailedSwap
	}
	return req, grabs[i], nil
}

// FailedChoice is a way out of a failed import as «Risolvi…» offers it:
// Unavailable says why it cannot be taken now (only FailedMatch has one).
type FailedChoice struct {
	Action      FailedAction
	Unavailable string
	Cause       FailedCause // what Unavailable is, as in the plan
}

// FailedCause is a reason why a failed import cannot be made by the titles (or
// by the numbers) that says what to do instead; "" for every other one.
type FailedCause string

const (
	CauseThere FailedCause = "there" // something else has the episodes of the titles
	CauseAgree FailedCause = "agree" // the numbers and the titles are the same now
)

// FailedChoices are the ways out of the failed import of a grab, for the
// page «Risolvi…»: each one leads to its plan.
type FailedChoices struct {
	Request store.Request
	Grab    store.Grab
	Choices []FailedChoice
	// Match and Series are the plans of FailedMatch and FailedSeries made
	// for the page, nil when not made: the labels and the lines of the page
	// are built from them, so they cannot say something else than the plans.
	Match, Series *FailedPlan
	// Titles and Numbers are the plans of FailedTitles and FailedNumbers, nil
	// when the import did not stop for the titles of its files.
	Titles, Numbers *FailedPlan
	// Scope is which seasons an import of this torrent takes.
	Scope ImportScope
	aside
}

// ImportScope is which seasons of the request an import of the torrent of a
// failed grab takes (message 403, step 3). Outside, Pending, Covered and
// Missing are known only for a pack of several seasons read with TMDB.
type ImportScope struct {
	// Seasons have a grab of this torrent: they import from it.
	Seasons []int
	// Pending are asked and in the pack, with no grab of it yet and no other
	// download: the next round of the scheduler links them (sharedPack).
	Pending []int
	// Covered are asked and in the pack, but held by something else: they
	// stay out of the import.
	Covered []SeriesSeason
	// Missing are asked and not in the pack: they are searched on their own.
	Missing []int
	// Outside are in the pack and not asked: «Prendi la serie completa» adds
	// them.
	Outside []int
	// Complete: the pack has every regular season of the show.
	Complete bool
}

// ChoicesFailed lists the ways out of the failed import of grab, with the
// plans of FailedMatch and FailedSeries (they read TMDB, with the cache, and
// the files of the torrent; no lock is taken). FailedMatch is unavailable,
// with the reason, unless the videos of the torrent are numbered as a pack
// in absolute numbering; FailedSeries is offered only for a pack of several
// seasons with a season to add or another download to replace (G2-6c),
// unavailable when its plan cannot be
// confirmed. Nothing is changed by it.
func (s *Service) ChoicesFailed(ctx context.Context, requestID, grabID int64) (FailedChoices, error) {
	req, g, err := s.failedGrab(ctx, requestID, grabID)
	if err != nil {
		return FailedChoices{}, err
	}
	out := FailedChoices{Request: req, Grab: g}
	if out.aside, err = s.asideNow(ctx, g); err != nil {
		return FailedChoices{}, err
	}
	for _, a := range FailedActions(req.Kind) {
		c := FailedChoice{Action: a}
		switch a {
		case FailedTitles, FailedNumbers:
			if !TitlesApart(g.Note) {
				continue
			}
			plan, err := s.PlanFailed(ctx, requestID, grabID, a)
			if err != nil {
				if ctx.Err() != nil {
					return FailedChoices{}, err
				}
				// The page of the plan says what went wrong.
				s.log().Warn("plan by the titles of a failed import", "request", requestID, "grab", grabID, "err", err)
				break
			}
			c.Unavailable, c.Cause = plan.Problem, plan.Cause
			if a == FailedTitles {
				out.Titles = &plan
			} else {
				out.Numbers = &plan
			}
		case FailedMatch:
			if TitlesApart(g.Note) {
				continue // its files say their episodes, twice
			}
			_, problem, err := s.matchFiles(ctx, g)
			if err != nil {
				if ctx.Err() != nil {
					return FailedChoices{}, err
				}
				s.log().Warn("read the files of a failed import", "request", requestID, "grab", grabID, "err", err)
				problem = "non riesco a leggere i file del torrent ora"
			}
			c.Unavailable = problem
			if problem == "" {
				plan, err := s.PlanFailed(ctx, requestID, grabID, FailedMatch)
				if err != nil {
					if ctx.Err() != nil {
						return FailedChoices{}, err
					}
					// The page of the plan says what went wrong.
					s.log().Warn("plan of the matching of a failed import", "request", requestID, "grab", grabID, "err", err)
				} else {
					out.Match = &plan
				}
			}
		case FailedSeries:
			plan, err := s.PlanFailed(ctx, requestID, grabID, FailedSeries)
			if errors.Is(err, ErrFailedAction) {
				continue // only a pack of several seasons is one
			}
			if err != nil {
				if ctx.Err() != nil {
					return FailedChoices{}, err
				}
				// The page of the plan says what went wrong.
				s.log().Warn("plan of the whole series of a failed import", "request", requestID, "grab", grabID, "err", err)
				break
			}
			out.Series = &plan
			if sp := plan.Series; sp != nil && len(sp.Seasons) > 0 && !slices.ContainsFunc(sp.Seasons, func(sn SeriesSeason) bool { return sn.Add || sn.Busy }) {
				continue // nothing to add or replace: the import takes the seasons already
			}
			c.Unavailable = plan.Problem
		}
		out.Choices = append(out.Choices, c)
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return FailedChoices{}, err
	}
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return FailedChoices{}, err
	}
	var sp *SeriesPlan
	if out.Series != nil {
		sp = out.Series.Series
	}
	out.Scope = importScope(g, sp, items, grabs)
	return out, nil
}

// importScope is which seasons an import of the torrent of g takes: from
// the plan of the whole series when there is one with its seasons, from the
// grabs of the torrent otherwise.
func importScope(g store.Grab, sp *SeriesPlan, items []store.Item, grabs []store.Grab) ImportScope {
	var sc ImportScope
	if sp == nil || len(sp.Seasons) == 0 {
		for _, o := range grabs {
			if o.Season > 0 && o.State != store.GrabReplaced && grabHas(o, g.IDs()...) && !slices.Contains(sc.Seasons, o.Season) {
				sc.Seasons = append(sc.Seasons, o.Season)
			}
		}
		slices.Sort(sc.Seasons)
		return sc
	}
	sc.Complete = sp.Complete
	pack := sp.seasonNumbers()
	for _, sn := range sp.Seasons {
		switch {
		case sn.Linked:
			sc.Seasons = append(sc.Seasons, sn.Number)
		case sn.Add:
			sc.Outside = append(sc.Outside, sn.Number)
		case sn.Covered != "":
			sc.Covered = append(sc.Covered, sn)
		default:
			sc.Pending = append(sc.Pending, sn.Number)
		}
	}
	for _, it := range items {
		if it.Season > 0 && !slices.Contains(pack, it.Season) && !slices.Contains(sc.Missing, it.Season) {
			sc.Missing = append(sc.Missing, it.Season)
		}
	}
	slices.Sort(sc.Missing)
	return sc
}

// PlanFailed makes the plan of a way out of the failed import of grab.
// Nothing is changed by it.
func (s *Service) PlanFailed(ctx context.Context, requestID, grabID int64, action FailedAction) (FailedPlan, error) {
	req, g, err := s.failedGrab(ctx, requestID, grabID)
	if err != nil {
		return FailedPlan{}, err
	}
	if !slices.Contains(FailedActions(req.Kind), action) {
		return FailedPlan{}, ErrFailedAction
	}
	plan := FailedPlan{Request: req, Grab: g, Action: action}
	if plan.aside, err = s.asideNow(ctx, g); err != nil {
		return FailedPlan{}, err
	}
	switch action {
	case FailedRetry:
		err = s.planFailedRetry(ctx, &plan)
	case FailedAsIs:
		err = s.planFailedAsIs(ctx, &plan)
	case FailedDiscard:
		err = s.planFailedDiscard(ctx, &plan)
	case FailedMatch:
		err = s.planFailedMatch(ctx, &plan)
	case FailedSeries:
		err = s.planFailedSeries(ctx, &plan)
	case FailedTitles, FailedNumbers:
		err = s.planFailedTitles(ctx, &plan, action == FailedTitles)
	}
	if err != nil {
		return FailedPlan{}, err
	}
	return plan, nil
}

// planFailedRetry says what the import would do now, or why it would fail.
func (s *Service) planFailedRetry(ctx context.Context, plan *FailedPlan) error {
	if s.Library == nil {
		plan.Problem = "MOVIES_DIR e TV_DIR non sono impostate"
		return nil
	}
	t, err := getTorrent(ctx, s.Torrents, plan.Grab.IDs()...)
	if err != nil {
		if errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
			plan.Problem = "il torrent non è più fra i download"
			return nil
		}
		return fmt.Errorf("read the torrent of the grab %d: %w", plan.Grab.ID, err)
	}
	g := plan.Grab
	if OutsideSeasons(g.Note) {
		g.Note = onlyAskedNote // the retry takes the seasons of the request only
	}
	items, err := s.planImport(ctx, g, &t)
	if err != nil {
		plan.Problem = importErrorText(err)
		return nil
	}
	// Those it was confirmed to replace (retrySwap): the import takes their place.
	own, problem, err := s.replacedAgain(ctx, g)
	if err != nil {
		return err
	}
	// The downloads it has episodes in common with (overlap.go).
	ov, olds, imports, _, err := s.overlapNow(ctx, g, items, own)
	if err != nil {
		return err
	}
	var going []string // the files of the library it takes the place of
	if len(olds) == 0 && len(own) > 0 {
		if items, going, err = s.sharedAgain(ctx, g, items, own); errors.Is(err, errNotTheOldOnes) {
			plan.Problem = importErrorText(err)
			return nil
		} else if err != nil {
			return err
		}
	}
	if len(olds) > 0 {
		if err := ov.oneFile(items); err != nil {
			plan.Problem = importErrorText(err)
			return nil
		}
		items = ov.items
		for _, im := range imports {
			if slices.ContainsFunc(ov.gone, func(o store.Grab) bool { return o.ID == im.GrabID }) {
				going = append(going, im.Dest)
			}
		}
	}
	s.failedFiles(plan, items, going...)
	if problem != "" {
		plan.Problem = problem
	}
	return nil
}

// replacedAgain are the downloads that «Riprova l'import» of g replaces, those of
// the replacement saved with it; problem is why it does not hold any more.
func (s *Service) replacedAgain(ctx context.Context, g store.Grab) (own []store.Grab, problem string, err error) {
	saved, err := s.Store.Replacements(ctx, g.ID)
	if err != nil || len(saved) == 0 {
		return nil, "", err
	}
	holds, err := s.replacementHolds(ctx, g, saved)
	if err != nil {
		return nil, "", err
	}
	if !holds {
		return nil, replacementChangedNote, nil
	}
	own, err = s.oldGrabsIn(ctx, g, store.GrabImported, store.GrabPartial)
	return own, "", err
}

// sharedAgain is what the import of g gives of items in the place of own, and the
// files of the library that go, as swapWhatIsThere does.
func (s *Service) sharedAgain(ctx context.Context, g store.Grab, items []library.Item, own []store.Grab) (gives []library.Item, going []string, err error) {
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return nil, nil, err
	}
	gone := own
	if !holdingOf(g).film {
		if sh := shareOut(items, own, imports, nil); len(sh.stay) > 0 {
			if len(sh.items) == 0 || g.Method == MethodUpgrade {
				return nil, nil, errNotTheOldOnes
			}
			items, gone = sh.items, sh.gone
		}
	}
	for _, im := range imports {
		if slices.ContainsFunc(gone, func(o store.Grab) bool { return o.ID == im.GrabID }) {
			going = append(going, im.Dest)
		}
	}
	return items, going, nil
}

// failedFiles puts the items in the plan, and in Problem the first reason
// why one of them could not be placed now; a file of going is no reason.
func (s *Service) failedFiles(plan *FailedPlan, items []library.Item, going ...string) {
	for _, it := range items {
		plan.Files = append(plan.Files, FailedFile{Source: it.Source, Dest: it.Dest})
		if slices.Contains(going, it.Dest) {
			continue
		}
		if err := s.Library.Conflict(it); err != nil && plan.Problem == "" {
			plan.Problem = importErrorText(fmt.Errorf("%s: %w", filepath.Base(it.Source), err))
		}
	}
}

// asIsItems are the files of a torrent of a show imported as they are: the
// videos and the subtitles, each under the folder of the show with its path
// in the torrent (without the folder of the torrent itself).
func (s *Service) asIsItems(req store.Request, g store.Grab, savePath string, qfiles []download.File) ([]library.Item, error) {
	var names []string
	byName := map[string]download.File{}
	for _, f := range qfiles {
		if !f.Wanted || f.Progress < 1 {
			continue
		}
		names = append(names, f.Name)
		byName[f.Name] = f
	}
	var files []library.File
	for _, n := range names {
		p := filepath.Join(savePath, filepath.FromSlash(n))
		if !library.Inside(savePath, p) {
			return nil, fmt.Errorf("file %q fuori dalla cartella del torrent", n)
		}
		files = append(files, library.File{Path: p, Size: byName[n].Size})
	}
	return s.Library.PlanAsIs(library.Media{Title: req.Title, Year: req.Year, TMDBID: req.TMDBID, Quality: g.Quality, Season: g.Season}, savePath, files)
}

// planFailedAsIs lists where the files of the torrent go.
func (s *Service) planFailedAsIs(ctx context.Context, plan *FailedPlan) error {
	if s.Library == nil {
		return fmt.Errorf("%w: MOVIES_DIR e TV_DIR non sono impostate", ErrFailedAction)
	}
	t, err := getTorrent(ctx, s.Torrents, plan.Grab.IDs()...)
	if err != nil {
		if errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
			plan.Problem = "il torrent non è più fra i download"
			return nil
		}
		return fmt.Errorf("read the torrent of the grab %d: %w", plan.Grab.ID, err)
	}
	qfiles, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		return fmt.Errorf("leggere i file del torrent: %w", err)
	}
	items, err := s.asIsItems(plan.Request, plan.Grab, t.SavePath, qfiles)
	if err != nil {
		plan.Problem = importErrorText(err)
		return nil
	}
	s.failedFiles(plan, items)
	return nil
}

// planFailedDiscard decides what happens to the torrent: the one decision of
// every removal (decideChosenTorrent), as for a cancel.
func (s *Service) planFailedDiscard(ctx context.Context, plan *FailedPlan) error {
	imports, err := s.Store.Imports(ctx, plan.Request.ID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == plan.Grab.ID }) {
		return ErrFailedInLibrary
	}
	cp := CancelPlan{Request: plan.Request, Chosen: plan.Grab, Grab: plan.Grab}
	if err := s.planCancelTorrent(ctx, &cp); err != nil {
		return err
	}
	plan.Torrent, plan.DeleteFiles, plan.FilesWhy = cp.Torrent, cp.Files, cp.FilesWhy
	plan.ContentPath, plan.Seed, plan.Progress = cp.ContentPath, cp.Seed, cp.Progress
	return nil
}

// DoFailed carries out a plan of a way out of a failed import. It takes the
// lock of the request (waiting for it: a person is in front of it), makes the
// plan again and does nothing if it differs from the confirmed one
// (ErrFailedChanged). As for a cancel, the lock stays held during the calls
// to the client (255 §7.2), never inside a transaction.
func (s *Service) DoFailed(ctx context.Context, confirmed FailedPlan) (FailedResult, error) {
	if confirmed.Action == FailedMatch {
		return s.doFailedMatch(ctx, confirmed, store.MapConfirmed) // TMDB: never under the lock
	}
	if confirmed.Action == FailedSeries {
		return s.doFailedSeries(ctx, confirmed) // TMDB: never under the lock
	}
	requestID := confirmed.Request.ID
	unlock, err := s.Store.RequestLocks().Lock(ctx, requestID)
	if err != nil {
		return FailedResult{}, err
	}
	defer unlock()
	plan, err := s.PlanFailed(ctx, requestID, confirmed.Grab.ID, confirmed.Action)
	if errors.Is(err, ErrNotFailed) {
		return FailedResult{}, ErrFailedChanged
	}
	if err != nil {
		return FailedResult{}, err
	}
	if plan.Key() != confirmed.Key() {
		return FailedResult{}, ErrFailedChanged
	}
	log := s.log().With("request", requestID, "grab", plan.Grab.ID, "hash", plan.Grab.InfoHash, "title", plan.Grab.Title)
	switch plan.Action {
	case FailedRetry:
		return s.doFailedRetry(ctx, plan)
	case FailedAsIs:
		return s.doFailedAsIs(ctx, plan, log)
	case FailedTitles, FailedNumbers:
		return s.doFailedTitles(ctx, plan)
	}
	return s.doFailedDiscard(ctx, plan, log)
}

// doFailedRetry puts the import of the grab back in the queue: what
// RetryImports does for it (a confirmed replacement only as it was
// confirmed), then the monitor is woken.
func (s *Service) doFailedRetry(ctx context.Context, plan FailedPlan) (FailedResult, error) {
	g := plan.Grab
	saved, err := s.Store.Replacements(ctx, g.ID)
	if err != nil {
		return FailedResult{}, err
	}
	lost, err := s.lostReplacement(ctx, g, saved)
	if err != nil {
		return FailedResult{}, err
	}
	if len(saved) > 0 || lost {
		ok, err := s.retrySwap(ctx, g, saved)
		if err != nil {
			return FailedResult{}, err
		}
		if !ok {
			return FailedResult{}, ErrReplacementChanged
		}
	} else {
		g.State, g.Note = store.GrabCompleted, "import da riprovare"
		if OutsideSeasons(plan.Grab.Note) {
			g.Note = onlyAskedNote
		}
		if err := s.Store.UpdateGrab(ctx, g); err != nil {
			return FailedResult{}, err
		}
	}
	s.Wake()
	return FailedResult{Grab: byIDAfter(ctx, s, g), Lines: []string{"import rimesso in coda: si riprova fra pochi secondi, l'esito è nella pagina della richiesta"}}, nil
}

// doFailedAsIs places the files of the plan and records them: the grab is
// imported, with a note that says how. A file that cannot be placed stops
// it: the grab stays a failed import with the reason, and the files placed
// before stay recorded (an import made again finds them there).
func (s *Service) doFailedAsIs(ctx context.Context, plan FailedPlan, log *slog.Logger) (FailedResult, error) {
	g := plan.Grab
	if plan.Problem != "" {
		return FailedResult{}, fmt.Errorf("%w: %s", ErrFailedAction, plan.Problem)
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return FailedResult{}, err
	}
	methods := map[string]int{}
	for _, f := range plan.Files {
		if slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == g.ID && im.Dest == f.Dest }) {
			methods["existing"]++
			continue
		}
		it := library.Item{Source: f.Source, Dest: f.Dest, Season: g.Season, Show: true}
		method, err := s.place(ctx, g, imports, it)
		if err != nil {
			g.Note = "import non riuscito: " + importErrorText(fmt.Errorf("%s: %w", filepath.Base(f.Source), err))
			if uerr := s.Store.UpdateGrab(ctx, g); uerr != nil {
				return FailedResult{}, uerr
			}
			return FailedResult{Grab: g, Lines: []string{g.Note}}, nil
		}
		if err := s.Store.AddImport(ctx, store.Import{RequestID: g.RequestID, GrabID: g.ID, Season: g.Season, Episode: 0,
			Source: f.Source, Dest: f.Dest, Method: method}); err != nil {
			if ctx.Err() == nil { // as in importGrab
				s.unplace(it, method, s.log())
			}
			return FailedResult{}, err
		}
		methods[method]++
		log.Info("file imported as it is", "source", f.Source, "dest", f.Dest, "method", method)
	}
	g.State, g.Note = store.GrabImported, AsIsNotePrefix+importNote(len(plan.Files), methods)
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if err := heldAgainIn(ctx, tx, log, g, s.now()); err != nil {
			return err
		}
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventFailedAsIs, Message: "importato così com'è: " + g.Title + " (" + g.Note + ")"})
	})
	if err != nil {
		return FailedResult{}, err
	}
	if _, err := MarkFinished(ctx, s.Store, s.log(), g.RequestID); err != nil {
		return FailedResult{}, err
	}
	return FailedResult{Grab: g, Lines: []string{g.Note}}, nil
}

// AsIsNotePrefix starts the note of a grab imported as it is.
const AsIsNotePrefix = "importato così com'è, puntate non verificate: "

// doFailedDiscard takes the torrent away as the plan decided, then, in one
// transaction, discards the release for good and makes the item to search
// again: for a season pack the season is what the other grabs hold
// (reopenSeasonIn, as for a cancelled pack); for episodes or a movie their
// items are requested again. The search is woken.
func (s *Service) doFailedDiscard(ctx context.Context, plan FailedPlan, log *slog.Logger) (FailedResult, error) {
	cp := CancelPlan{Request: plan.Request, Chosen: plan.Grab, Grab: plan.Grab, Torrent: plan.Torrent, Files: plan.DeleteFiles, FilesWhy: plan.FilesWhy}
	note, err := s.cancelTorrent(ctx, cp, s.log().With("request", plan.Request.ID, "grab", plan.Grab.ID))
	if err != nil {
		return FailedResult{}, err
	}
	note = strings.Replace(note, replaceCancelledNote, failedDiscardReason, 1)
	g := plan.Grab
	now := s.now()
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		grabs, err := tx.Grabs(ctx, g.RequestID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(grabs, func(x store.Grab) bool { return x.ID == g.ID })
		if i < 0 || grabs[i].State != store.GrabImportFailed {
			return ErrFailedChanged
		}
		g = grabs[i]
		g.State, g.Note = store.GrabReplaced, note
		if err := closeGrabIn(ctx, tx, g, EventFailedDiscarded, failedDiscardReason); err != nil {
			return err
		}
		if g.Season > 0 && g.Episode == 0 {
			err := reopenSeasonIn(ctx, tx, s.log(), cp, now)
			return err
		}
		return reopenItemsIn(ctx, tx, s.log(), g, grabs, store.StateRequested, failedSearchNote, now)
	})
	if err != nil {
		log.Error("discard of a failed import not recorded after its torrent was dealt with", "note", note, "err", err)
		return FailedResult{}, err
	}
	log.Info("failed import discarded by hand: its release is discarded", "note", note)
	s.Wake()
	return FailedResult{Grab: g, Lines: []string{note, "la voce torna da cercare: la ricerca parte al prossimo giro, senza questa release"}}, nil
}

// failedSearchNote is the note of an item searched again after the release of
// its failed import was discarded.
const failedSearchNote = "da cercare di nuovo: import non riuscito, release scartata"

// reopenItemsIn puts in state (one to search again) the items of a grab
// that goes: the movie, the season of a pack, or all its episodes that
// nobody holds; the rest of the season follows (settleSeasonIn).
func reopenItemsIn(ctx context.Context, tx *store.Store, log *slog.Logger, g store.Grab, grabs []store.Grab, state store.State, note string, now time.Time) error {
	if g.Episode == 0 {
		if err := settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, note, now); err != nil {
			return err
		}
		return tx.SetItem(ctx, g.RequestID, g.Season, 0, state, note)
	}
	imports, err := importsIfPartial(ctx, tx, grabs)
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(slices.Clone(grabs), func(o store.Grab) bool { return o.ID == g.ID })
	lacked := slices.DeleteFunc(GrabEpisodes(g), func(e int) bool {
		return len(coveringGrabs(others, imports, targetOf(true, g.Season, []int{e}), "")) > 0
	})
	if lacked, err = notInLibrary(ctx, tx, g, lacked); err != nil {
		return err
	}
	for _, e := range lacked {
		if err := tx.SetItem(ctx, g.RequestID, g.Season, e, state, note); err != nil {
			return err
		}
	}
	if err := settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, note, now); err != nil || len(lacked) == 0 {
		return err
	}
	// Of a season whose episodes are not known nothing was settled.
	items, err := tx.Items(ctx, g.RequestID)
	if err != nil || !seasonIsSent(items, g.Season) {
		return err
	}
	return tx.SetItem(ctx, g.RequestID, g.Season, 0, store.StatePartial, note)
}

// reopenItems is reopenItemsIn in a transaction of its own.
func (s *Service) reopenItems(ctx context.Context, g store.Grab, state store.State, note string) error {
	return s.Store.Tx(ctx, func(tx *store.Store) error {
		grabs, err := tx.Grabs(ctx, g.RequestID)
		if err != nil {
			return err
		}
		return reopenItemsIn(ctx, tx, s.log(), g, grabs, state, note, s.now())
	})
}

// planFailedSeries is the plan of «Prendi la serie completa» for the torrent
// of the grab. It takes no lock: TMDB is read here.
func (s *Service) planFailedSeries(ctx context.Context, plan *FailedPlan) error {
	if plan.Request.Kind != string(tmdb.KindShow) || plan.Grab.Episode != 0 {
		return ErrFailedAction
	}
	sp, err := s.PlanSeries(ctx, SeriesRequest{RequestID: plan.Request.ID, GrabID: plan.Grab.ID})
	if err != nil {
		return err
	}
	if sp.notPack {
		return ErrFailedAction // by its name and by its files
	}
	plan.Series, plan.Problem = &sp, sp.Problem
	// A pack in absolute numbering already here whose matching is automatic
	// (the condition of MatchPending, nothing more): the confirmation saves
	// it with the seasons, and they import right away (message 403, step
	// 4). Otherwise the matching comes after, as before.
	if sp.Problem != "" || !sp.Absolute || sp.Base == nil {
		return nil
	}
	m := FailedPlan{Request: plan.Request, Grab: plan.Grab, Action: FailedMatch}
	if err := s.planFailedMatch(ctx, &m); err != nil {
		if ctx.Err() != nil {
			return err
		}
		s.log().Warn("matching of a pack taken whole not made: it is made after", "request", plan.Request.ID, "grab", plan.Grab.ID, "err", err)
		return nil
	}
	if m.Problem == "" && m.Match.Confirmable() && m.Match.Plan.Auto {
		plan.Match, plan.Series.Matching = m.Match, m.Match
	}
	return nil
}

// doFailedSeries carries out «Prendi la serie completa» from a failed
// import: the plan is made again (TMDB, before any lock) and must be the
// one shown, then TakeSeries does it.
func (s *Service) doFailedSeries(ctx context.Context, confirmed FailedPlan) (FailedResult, error) {
	plan, err := s.PlanFailed(ctx, confirmed.Request.ID, confirmed.Grab.ID, FailedSeries)
	if errors.Is(err, ErrNotFailed) || errors.Is(err, ErrSeriesChanged) {
		return FailedResult{}, ErrFailedChanged
	}
	if err != nil {
		return FailedResult{}, err
	}
	if plan.Key() != confirmed.Key() || plan.Series == nil {
		return FailedResult{}, ErrFailedChanged
	}
	if plan.Problem != "" {
		return FailedResult{}, fmt.Errorf("%w: %s", ErrFailedAction, plan.Problem)
	}
	plan.Series.By = confirmed.By
	res, err := s.TakeSeries(ctx, *plan.Series)
	if errors.Is(err, ErrSeriesChanged) {
		return FailedResult{}, ErrFailedChanged
	}
	if err != nil {
		return FailedResult{}, err
	}
	return FailedResult{Grab: byIDAfter(ctx, s, plan.Grab), Lines: res.Lines, Replaced: res.Replaced}, nil
}
