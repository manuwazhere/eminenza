package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The automatic replacement of a library item below 1080p (D48): the
// scheduler searches the item of a library row again at its interval and,
// when a 1080p release accepted by the scoring, within the size limit, and
// covering everything the old download put in the library, is found, swaps
// it in as D36 does, with no confirmation (the switch is the confirmation).

// Ceilings of the automatic replacement, counted from the grabs of the method
// upgrade, so that they hold after a restart: one under way at a time, and at
// most UpgradeMaxPerWindow sent in UpgradeWindow (a sliding window).
const (
	UpgradeMaxPerWindow = 2
	UpgradeWindow       = 24 * time.Hour
)

// UpgradeMinResolution is the resolution from which a library item is no
// longer searched again, and the least one a replacement may have.
const UpgradeMinResolution = 1080

// UpgradeStatus is how an automatic replacement ended.
type UpgradeStatus string

const (
	// UpgradeSent: the release was sent and the swap is under way.
	UpgradeSent UpgradeStatus = "sent"
	// UpgradeNone: the search was done and nothing better, or nothing that
	// covers the old download, was found.
	UpgradeNone UpgradeStatus = "none"
	// UpgradePostponed: a release was found and the free space (or the
	// impossibility of reading it) put the replacement off.
	UpgradePostponed UpgradeStatus = "postponed"
	// UpgradeNotDone: a release was found and not applied: the plan refused
	// it, changed, or its file could not be fetched.
	UpgradeNotDone UpgradeStatus = "not_done"
	// UpgradeSkipped: nothing was searched because the replacement cannot
	// start (the episodes the old download put in the library cannot be read).
	UpgradeSkipped UpgradeStatus = "skipped"
	// UpgradeWaits: nothing was searched, the row stays due: a replacement is
	// under way (the one of the same item, or the one of the ceiling).
	UpgradeWaits UpgradeStatus = "waits"
	// UpgradeFailed: the search could not be done (Prowlarr or TMDB down).
	UpgradeFailed UpgradeStatus = "failed"
)

// UpgradeResult is what UpgradeItem did.
type UpgradeResult struct {
	Request store.Request
	Season  int // of the item searched: 0 for a movie
	Episode int
	Status  UpgradeStatus
	Note    string // in Italian
	Err     error  // UpgradeFailed: the cause
	// Ceiling: UpgradeWaits because a ceiling is full (one under way, or two
	// in the last 24 hours), whoever's item: the round tries no other row.
	Ceiling  bool
	Searched bool   // the indexers were asked
	Found    int    // releases found
	Release  string // the title of the release sent, or put off
	// Retry: searched also for the quality of the title (retry.go); Silent who
	// did not answer, Untaken what was found and could not be taken yet
	// (store.Grab): neither, and it is not searched again for that. Below: also
	// for D48.
	Retry   bool
	Silent  []string
	Untaken string
	Below   bool
	// SilentSince goes with Silent (store.Grab).
	SilentSince time.Time
}

// The notes of the automatic replacement (UpgradeResult.Note), in Italian.
const (
	upgradeCoverageUnreadable = "gli episodi importati da questo download non si leggono dai file in libreria: la sostituzione automatica non parte"
	upgradeNotBetter          = "nessuna release migliore: niente di 1080p o più accettato entro il limite di dimensione"
	upgradeBusySame           = "una sostituzione automatica di questa voce è ancora aperta: la voce non si cerca"
	upgradeBusyOne            = "un'altra sostituzione automatica è in corso: la voce si cerca quando finisce"
	upgradeBusyDay            = "già due sostituzioni automatiche nelle ultime 24 ore: la voce si cerca più tardi"
	upgradeFreeUnreadable     = "sostituzione automatica rimandata: spazio libero non leggibile (cartella dei download)"
	upgradeFileGone           = "il suo file non è più in libreria: dopo il ripristino da una copia non si riscarica da solo, cercalo a mano"
	upgradeRefilling          = "il suo file mancava e sta tornando: la voce si cerca quando è di nuovo in libreria"
	upgradeSpecial            = "una puntata speciale non si sostituisce da sola: si cerca a mano"
	upgradeAllKnown           = "le release migliori sono torrent già scartati o già della richiesta, o i loro file non possono prendere il posto di quelli che ci sono"
	upgradeAlready1080        = "la voce è già a 1080p o più, o la sua risoluzione non è nota"
	upgradeOthers             = "sostituzione automatica non partita: toccherebbe anche altre voci della libreria"
	upgradeNotImported        = "sostituzione automatica non partita: il download vecchio non è importato in libreria"
)

// upgradeNotCovering says that a better release was found but none holds all
// the episodes the old download put in the library.
func upgradeNotCovering(old []int) string {
	return "release 1080p trovate ma nessuna copre tutti gli episodi importati (" + episodeRanges(old) + "): la sostituzione automatica non parte"
}

// UpgradePostponedText says why the free space puts a replacement off: free
// is the space free, size the release, min the space to keep.
func upgradePostponedText(free, size, min int64) string {
	return fmt.Sprintf("sostituzione automatica rimandata: spazio libero %s; tolta la release (%s) resterebbero meno dei %s richiesti",
		SizeText(free), SizeText(size), SizeText(min))
}

// episodeRanges writes episodes as "1-6" or "1, 3-4".
func episodeRanges(eps []int) string {
	eps = sortedCopy(eps)
	var parts []string
	for i := 0; i < len(eps); {
		j := i
		for j+1 < len(eps) && eps[j+1] == eps[j]+1 {
			j++
		}
		if j == i {
			parts = append(parts, strconv.Itoa(eps[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", eps[i], eps[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, ", ")
}

// upgradeLibraryGrab picks, among the grabs of a request, the one that holds
// the library item (season, episode) (LibraryEpisode): the latest imported
// one, or partial, or one replaced whose swap is still to come (it still waits
// in the library). false if none.
func (s *Service) upgradeLibraryGrab(ctx context.Context, grabs []store.Grab, season, episode int) (store.Grab, bool, error) {
	var out store.Grab
	for _, g := range grabs {
		if g.Season != season || g.ID <= out.ID || !inTheLibrary(g) && !(g.State == store.GrabReplaced && g.RemovePending) {
			continue
		}
		e, ok, err := LibraryEpisode(ctx, s.Store, g)
		if err != nil {
			return store.Grab{}, false, err
		}
		if ok && e == episode {
			out = g
		}
	}
	return out, out.ID != 0, nil
}

// SameUpgradeItem reports whether two grabs hold the same library item: the
// same season, and the same episode or one of them the pack.
func SameUpgradeItem(a, b store.Grab) bool {
	return a.Season == b.Season && (a.Episode == b.Episode || a.Episode == 0 || b.Episode == 0)
}

// importedCoverage reads the episodes a grab put in the library, and only
// from its imports rows (never from the title of the grab): the names of the
// files in the library, written by the import with the first and the last
// episode of a file that holds several ("S04E01-E06"). A row whose name does
// not say a season and episodes, or says other than the row recorded
// (imports.episode is only the first episode of a file), makes the coverage
// unreadable: ok is false and the replacement does not start. Naming writes
// only the first and the last episode, so a file that held E01 and E03 reads
// 1-3: more than it holds, which only asks more of the new release.
func importedCoverage(imports []store.Import, grabID int64) (eps []int, ok bool) {
	n := 0
	for _, im := range imports {
		if im.GrabID != grabID {
			continue
		}
		n++
		info := release.Parse(filepath.Base(im.Dest))
		if !info.TV || info.Season != im.Season || len(info.Episodes) == 0 {
			return nil, false
		}
		if slices.Min(info.Episodes) != im.Episode {
			return nil, false
		}
		eps = append(eps, info.Episodes...)
	}
	if n == 0 {
		return nil, false
	}
	return sortedCopy(eps), true
}

// upgradeRoom reads the ceilings of the automatic replacement from the
// database: ok is false, with the note, when one is under way or two were
// sent in the last 24 hours. The grabs of any request count.
func (s *Service) upgradeRoom(ctx context.Context) (ok bool, note string, err error) {
	grabs, err := s.Store.GrabsOfMethod(ctx, MethodUpgrade)
	if err != nil {
		return false, "", err
	}
	now := s.now()
	recent := 0
	for i, g := range grabs {
		switch g.State {
		case store.GrabReserved, store.GrabDownloading, store.GrabCompleted:
			if !GroupWaiting(g) {
				return false, upgradeBusyOne, nil
			}
		}
		if now.Sub(g.SentAt) < UpgradeWindow && !slices.ContainsFunc(grabs[:i], func(o store.Grab) bool { return sameSending(o, g) }) {
			recent++ // the releases of a group are one replacement
		}
	}
	if recent >= UpgradeMaxPerWindow {
		return false, upgradeBusyDay, nil
	}
	return true, "", nil
}

// freeSpace reads the free space of the folder of the downloads.
func (s *Service) freeSpace() (int64, error) {
	if s.FreeSpace != nil {
		return s.FreeSpace(s.SavePath)
	}
	return download.FreeSpace(s.SavePath)
}

// upgradeCandidate is a release of the search that the replacement may take.
type upgradeCandidate struct {
	d      scoring.Decision
	target AdoptTarget
	all    []int64 // the grabs of the season, all replaced by a pack (wholeSeason)
	// who was silent, for the grab made (retry.go)
	silent      []string
	silentSince time.Time
	retry       *retrying // found by its filter
}

// leave writes in res that c, good, was not taken for why, which passes by
// itself: a title marked 2160p is searched again.
func (c *upgradeCandidate) leave(res *UpgradeResult, why string) {
	if c.retry != nil && why != "" {
		res.Untaken = c.retry.untaken(*c, why)
	}
}

// UpgradeItem searches again the library item (season, episode) of a request,
// held by an imported grab below 1080p (the item of a row of the kind
// library, D48), and replaces it by the first release of the search that is
// accepted by the scoring, within the size limit, 1080p or more, and that
// covers what the old download put in the library (all of its episodes,
// read from the imports, never from a title). Unlike ProcessItem it does not
// look at the state of the item (sent): the item is in the library.
//
// What it does not do, and says in the result: nothing is searched when a
// replacement of the same item is open, one is under way elsewhere or two
// were sent in the last 24 hours (UpgradeWaits), nor when the episodes of the
// old download cannot be read (UpgradeSkipped). It saves the releases of the
// search for the item with ReplaceFound like every search (that is the list
// «Usa questa» shows). A release that is found and not applied (the free
// space, the plan, the file) is a result, not an error: it is tried again at
// the next search.
//
// The lock of the request is let go while the indexers answer and before the
// plan is made (which fetches the file from an indexer) and the swap is
// started (Adopt takes the lock itself).
//
// A download marked by its send is searched also for the quality of the title
// (retry.go), and only for that with AUTO_UPGRADE off.
func (s *Service) UpgradeItem(ctx context.Context, requestID int64, season, episode int) (UpgradeResult, error) {
	var old store.Grab
	res, err := s.upgradeItem(ctx, requestID, season, episode, &old)
	// Sent, the mark stays: the new download may be undone or blocked, and then
	// this one is searched again.
	if err == nil && res.Retry && res.Searched && res.Status != UpgradeWaits && res.Status != UpgradeSent {
		err = s.Store.SetGrabSilent(ctx, old.ID, res.Silent, res.Untaken)
	}
	return res, err
}

// upgradeItem is UpgradeItem but for the mark of the old grab, given in was.
func (s *Service) upgradeItem(ctx context.Context, requestID int64, season, episode int, was *store.Grab) (UpgradeResult, error) {
	held, err := s.lockRequest(ctx, requestID)
	if err != nil {
		return UpgradeResult{}, err
	}
	defer func() { held.close() }()

	req, err := s.firstRead(ctx, requestID)
	if err != nil {
		return UpgradeResult{}, err
	}
	res := UpgradeResult{Request: req, Season: season, Episode: episode}
	log := s.log().With("request", requestID, "title", req.Title, "season", season, "episode", episode)
	if season == 0 && episode > 0 {
		// A special is searched by hand only, never replaced by the rounds.
		res.Status, res.Note = UpgradeSkipped, upgradeSpecial
		return res, nil
	}
	if req.ByHand {
		res.Status, res.Note = UpgradeSkipped, ErrChoiceByHand.Error()
		return res, nil
	}
	if s.Indexer == nil {
		return res, ErrNoIndexer
	}

	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return res, err
	}
	old, ok, err := s.upgradeLibraryGrab(ctx, grabs, season, episode)
	if err != nil {
		return res, err
	}
	if !ok {
		return res, fmt.Errorf("request %d has no library item %d/%d: %w", requestID, season, episode, ErrNoSuchItem)
	}
	// The item it is searched by: for a partial one the first episode it has.
	item := old
	item.Episode = episode
	if !inTheLibrary(old) {
		res.Status, res.Note = UpgradeWaits, upgradeBusySame // its swap is under way
		return res, nil
	}
	rt, err := s.retryingOf(ctx, req, old)
	if err != nil {
		return res, err
	}
	resolution := release.Parse(old.Title).Quality.Resolution
	res.Below = resolution > 0 && resolution < UpgradeMinResolution && !s.NoAutoUpgrade
	*was, res.Retry, res.Silent, res.SilentSince = old, rt != nil, old.Silent, old.SilentSince
	if !res.Below && rt == nil {
		res.Status, res.Note = UpgradeSkipped, upgradeAlready1080
		return res, nil
	}
	for _, g := range grabs {
		if g.Method == MethodUpgrade && SameUpgradeItem(g, item) {
			switch {
			case g.State == store.GrabImported, g.State == store.GrabReplaced, g.State == store.GrabImportFailed, g.State == store.GrabPartial && !UpgradeStopped(g):
			default:
				res.Status, res.Note = UpgradeWaits, upgradeBusySame
				return res, nil
			}
		}
	}

	if group, err := s.groupOf(ctx, old, grabs); err != nil {
		return res, err
	} else if len(group) > 0 {
		res.Status, res.Note = UpgradeWaits, upgradeBusySame
		return res, nil
	}

	if rt != nil && SeasonBusy(grabs, old, s.now()) {
		res.Status, res.Note = UpgradeWaits, RetrySeasonBusy // the row stays due
		return res, nil
	}

	if going, err := s.refilling(ctx, old.ID); err != nil {
		return res, err
	} else if going {
		res.Status, res.Note = UpgradeWaits, upgradeRefilling
		return res, nil
	}
	if gone, err := s.goneSinceCopy(ctx, old); err != nil {
		return res, err
	} else if gone {
		res.Status, res.Note = UpgradeSkipped, upgradeFileGone
		log.Info("library upgrade not started: the data come from a copy, and the file is not in the library", "grab", old.ID, "release", old.Title)
		return res, nil
	}

	var oldEps []int
	if req.Kind == string(tmdb.KindShow) {
		imports, err := s.Store.Imports(ctx, requestID)
		if err != nil {
			return res, err
		}
		if oldEps, ok = importedCoverage(imports, old.ID); !ok {
			res.Status, res.Note = UpgradeSkipped, upgradeCoverageUnreadable
			log.Info("library upgrade not started: the episodes imported by the old grab cannot be read", "grab", old.ID, "release", old.Title)
			return res, nil
		}
	}
	if room, note, err := s.upgradeRoom(ctx); err != nil {
		return res, err
	} else if !room {
		res.Status, res.Note, res.Ceiling = UpgradeWaits, note, true
		return res, nil
	}

	items, err := s.Store.Items(ctx, requestID)
	if err != nil {
		return res, err
	}
	excluded, err := s.Store.Discarded(ctx, requestID)
	if err != nil {
		return res, err
	}
	r := &run{Service: s, req: req, excluded: excluded, auto: true, items: items, held: held}
	log = log.With("grab", old.ID, "old_release", old.Title)
	rep, err := r.searchUpgrade(ctx, item, len(oldEps) > 1 || rt != nil && rt.seasonToo(ctx, r, item, grabs))
	if err != nil {
		var u *unavailable
		if ctx.Err() != nil || !errors.As(err, &u) {
			return res, err
		}
		res.Status, res.Err = UpgradeFailed, err
		res.Note = "ricerca non riuscita: " + u.says()
		log.Warn("search for the library upgrade could not be done", "err", err)
		return res, nil
	}
	res.Found = rep.Found
	if allFailed(rep.Indexers) {
		res.Status, res.Err = UpgradeFailed, fmt.Errorf("every indexer failed: %s", indexerProblems(rep.Indexers))
		res.Note = "ricerca non riuscita: tutti gli indexer in errore (" + indexerProblems(rep.Indexers) + ")"
		log.Warn("search for the library upgrade could not be done", "err", res.Err)
		return res, nil
	}
	res.Searched = true
	if rt != nil {
		res.Silent, rt.over = r.unanswered, r.seasonOver(ctx, season)
		if r.halfDone && len(res.Silent) == 0 {
			res.Silent = old.Silent
		}
		log = log.With("retry_silent", res.Silent)
	}

	// The lock was let go during the search: what was read before is read
	// again, and the old grab must still be the one imported.
	same := func() (bool, error) {
		if grabs, err = s.Store.Grabs(ctx, requestID); err != nil {
			return false, err
		}
		cur, ok, err := s.upgradeLibraryGrab(ctx, grabs, season, episode)
		if now, rerr := s.Store.Request(ctx, requestID); rerr != nil {
			return false, rerr
		} else if err == nil && (!ok || cur.ID != old.ID || cur.State != old.State ||
			rt != nil && (!cur.SearchedAgain() || now.Quality != req.Quality)) {
			res.Status, res.Note, res.Release = UpgradeNone, "la voce è cambiata durante la ricerca: si riprova alla ricerca dopo", ""
			return false, nil
		}
		return err == nil, err
	}
	if ok, err := same(); err != nil || !ok {
		return res, err
	}

	// A release whose file turns out to be a torrent discarded for the
	// request, or one it has already, is no choice (upgradeWith discards its
	// ID): the next one is tried, maxFilesTried files at most.
	decisions := slices.Clone(rep.Decisions)
	imports, err := s.Store.Imports(ctx, requestID)
	if err != nil {
		return res, err
	}
	among := upgradeAmong{old: item, eps: oldEps, grabs: grabs, imports: imports, show: req.Kind == string(tmdb.KindShow),
		packs: old.State != store.GrabPartial || r.seasonOver(ctx, season)}
	skipped := map[string]bool{} // by ID: no choice of a group either
	for known := 0; ; known++ {
		var pick, touching *upgradeCandidate
		var better int
		if rt != nil {
			if pick = among.wholeSeason(rt, decisions); pick == nil {
				pick, touching, _ = among.pickOf(decisions, rt.takes)
			}
			if pick != nil {
				pick.retry = rt
			}
		}
		if pick == nil && res.Below {
			pick, touching, better = among.pick(decisions)
		}
		if pick != nil && known >= maxFilesTried {
			res.Status, res.Note = UpgradeNone, upgradeAllKnown
			log.Info("library upgrade: too many releases that are known torrents, the others at the next search", "known", known)
			return res, nil
		}
		if pick == nil && len(oldEps) > 1 && res.Below {
			// No release holds them all: more of them together.
			if sent, err := s.upgradeByGroup(ctx, &res, r, rep, skipped, old, oldEps, log); err != nil || sent {
				return res, err
			}
		}
		if pick == nil && touching != nil {
			res.Status, res.Note, res.Release = UpgradeNotDone, among.touchingNote(*touching), touching.d.Name
			log.Info("library upgrade not started: the only release has episodes of other downloads", "release", touching.d.Name, "note", res.Note)
			return res, nil
		}
		if pick == nil && !res.Below && known == 0 {
			res.Status, res.Note = UpgradeNone, rt.note()
			log.Info("no 2160p to take the place of a download of the title", "found", res.Found, "note", res.Note)
			return res, nil
		}
		if pick != nil {
			all := pick.all
			if all == nil {
				all = []int64{old.ID}
			}
			pick.silentSince = retrySince(grabs, all, s.now())
			pick.silent = retrySilent(req.Quality, pick.d.Name, pick.d.OverLimit, r.unanswered)
		}
		again, err := s.upgradeWith(ctx, &res, held, pick, better, known, item, oldEps, log)
		if err != nil || !again {
			return res, err
		}
		skipped[pick.d.ID] = true
		decisions = slices.DeleteFunc(decisions, func(d scoring.Decision) bool { return d.ID == pick.d.ID })
		// The file was fetched with the run over (upgradeWith): the next one
		// starts another, on what there is now.
		held.close()
		if held, err = s.lockRequest(ctx, requestID); err != nil {
			return res, err
		}
		r.held = held
		if ok, err := same(); err != nil || !ok {
			return res, err
		}
		among.grabs = grabs
		if among.imports, err = s.Store.Imports(ctx, requestID); err != nil {
			return res, err
		}
	}
}

// upgradeWith replaces the old grab by the release picked and writes in res
// how it went; pick nil means the search has none (left), better and known
// say why. again is true when the release is a torrent the request knows
// already, or is no good for what its files are (AdoptPlan.unfit): nothing was
// done, and the next one is to be tried.
func (s *Service) upgradeWith(ctx context.Context, res *UpgradeResult, held *heldLock, pick *upgradeCandidate, better, known int, old store.Grab, oldEps []int, log *slog.Logger) (again bool, err error) {
	if pick == nil {
		res.Status = UpgradeNone
		switch {
		case known > 0:
			res.Note = upgradeAllKnown
		case better > 0:
			res.Note = upgradeNotCovering(oldEps)
		default:
			res.Note = upgradeNotBetter
		}
		log.Info("library upgrade: no release to replace with", "found", res.Found, "better", better, "known", known)
		return false, nil
	}
	res.Release = pick.d.Name

	if s.UpgradeMinFree > 0 {
		free, err := s.freeSpace()
		if err != nil {
			res.Status, res.Note = UpgradePostponed, upgradeFreeUnreadable
			pick.leave(res, "lo spazio libero non si legge")
			log.Info("library upgrade postponed: free space not readable", "release", pick.d.Name, "size", pick.d.Size, "min_free_gb", s.UpgradeMinFree>>30, "err", err)
			return false, nil
		}
		if free-pick.d.Size < s.UpgradeMinFree {
			res.Status, res.Note = UpgradePostponed, upgradePostponedText(free, pick.d.Size, s.UpgradeMinFree)
			pick.leave(res, "manca lo spazio")
			log.Info("library upgrade postponed: not enough free space", "release", pick.d.Name, "size", pick.d.Size, "free", free, "min_free_gb", s.UpgradeMinFree>>30)
			return false, nil
		}
	}

	// No lock from here: the plan fetches the file from the indexer, and
	// Adopt takes the lock of the request itself.
	held.close()
	if room, note, err := s.upgradeRoom(ctx); err != nil {
		return false, err
	} else if !room {
		res.Status, res.Note, res.Ceiling = UpgradeWaits, note, true
		return false, nil
	}
	plan, err := s.PlanChoose(ctx, ChooseRequest{RequestID: old.RequestID, Season: old.Season, Episode: old.Episode, ReleaseID: pick.d.ID,
		Replace: true, Method: MethodUpgrade, Target: &pick.target, Silent: pick.silent, SilentSince: pick.silentSince})
	if why, ok := knownTorrentReason(err); ok {
		log.Info("library upgrade: release skipped, its torrent is one the request has or discarded", "release", pick.d.Name, "reason", why)
		if err := s.Store.Discard(ctx, old.RequestID, pick.d.ID, pick.d.Name, why); err != nil {
			return false, err
		}
		res.Release = ""
		return true, nil
	}
	if err != nil {
		pick.leave(res, untakenWhy(err))
		return false, s.upgradeNotDone(ctx, res, err, log)
	}
	if plan.unfit != nil { // left for this search: the next one is tried
		log.Info("library upgrade: release skipped", "release", pick.d.Name, "reason", plan.unfit)
		res.Release = ""
		return true, nil
	}
	// Every grab the plan replaces must be one of the library (replacing
	// others would take away a download under way too), and only the grab
	// of the row, or all those of the season a pack was chosen for.
	for _, rp := range plan.Replaces {
		if !rp.Imported {
			res.Status, res.Note = UpgradeNotDone, upgradeNotImported
			log.Info("library upgrade not started: the plan replaces a grab that is not imported", "grab", rp.Grab.ID, "state", rp.Grab.State)
			return false, nil
		}
	}
	all := pick.all
	if all == nil {
		all = []int64{old.ID}
	}
	if len(plan.Replaces) != len(all) || slices.ContainsFunc(plan.Replaces, func(rp ReplacePlan) bool { return !slices.Contains(all, rp.Grab.ID) }) {
		res.Status, res.Note = UpgradeNotDone, upgradeOthers
		log.Info("library upgrade not started: the plan replaces more than the grab of the row", "replaces", len(plan.Replaces))
		return false, nil
	}
	if _, err := s.Adopt(ctx, plan); err != nil {
		pick.leave(res, untakenWhy(err))
		return false, s.upgradeNotDone(ctx, res, err, log)
	}
	res.Status = UpgradeSent
	res.Note = "sostituzione automatica partita: " + pick.d.Name
	log.Info("library upgrade sent", "new_release", pick.d.Name, "size", pick.d.Size)
	return false, nil
}

// upgradeNotDone turns the failure of the plan or of the swap into a result
// when the person can read why (a user error, a file not fetched, a torrent
// being checked): tried again at the next search. Anything else is an error.
func (s *Service) upgradeNotDone(ctx context.Context, res *UpgradeResult, err error, log *slog.Logger) error {
	var fe *FetchError
	var reason string
	switch {
	case ctx.Err() != nil:
		return err
	case errors.As(err, &fe):
		reason = "il file della release non è scaricabile"
	case errors.Is(err, ErrNoIndexer), IsUserError(err), errors.Is(err, ErrItemCovered), errors.Is(err, ErrTorrentChecking), errors.Is(err, download.ErrBusy):
		reason = err.Error()
	default:
		return err
	}
	res.Status, res.Note = UpgradeNotDone, "sostituzione automatica non partita: "+reason
	log.Info("library upgrade not done", "err", err)
	return nil
}

// upgradeAmong is what a release that may replace an old download is chosen by.
type upgradeAmong struct {
	old     store.Grab // under the key of its library item
	eps     []int      // the episodes it put in the library; none for a movie
	grabs   []store.Grab
	imports []store.Import // those of the request
	show    bool
	packs   bool // the pack of the season may take its place
}

// pick chooses the release of a search to replace the old grab with: the
// first of the decisions accepted, within the size limit, 1080p or more, never
// sent before, that covers all the episodes of the old one (a movie has none)
// and whose target the swap can take (a season pack only replaces a whole
// season held by this grab alone). One that has episodes of other downloads
// would replace those too, and is never taken: the first of them is touching,
// for when there is no other. better counts the ones that were better and
// within the limit, covering or not.
func (u upgradeAmong) pick(decisions []scoring.Decision) (pick, touching *upgradeCandidate, better int) {
	return u.pickOf(decisions, upgradeTakes)
}

// pickOf is pick for the releases that takes says are fit.
func (u upgradeAmong) pickOf(decisions []scoring.Decision, takes func(scoring.Decision) bool) (pick, touching *upgradeCandidate, better int) {
	tried := u.tried()
	otherInSeason := slices.ContainsFunc(u.grabs, func(g store.Grab) bool {
		return g.ID != u.old.ID && g.Season == u.old.Season && g.State != store.GrabReplaced
	})
	for _, d := range decisions {
		if !takes(d) || tried[d.ID] {
			continue
		}
		better++
		if !u.show {
			return &upgradeCandidate{d: d, target: AdoptTarget{}}, nil, better
		}
		info := d.Info
		if !info.TV || info.MultiSeason() || info.Season != u.old.Season {
			continue
		}
		c := &upgradeCandidate{d: d, target: AdoptTarget{Season: u.old.Season}}
		if info.SeasonPack() {
			// The whole season replaces every grab of the season: only
			// when this grab is the only one there. A part of it does not
			// say that it has the episodes of the old one.
			if !u.packs || info.Part != "" || u.old.Episode > 0 && otherInSeason {
				continue
			}
		} else {
			c.target.Episodes = sortedCopy(info.Episodes)
			if slices.ContainsFunc(u.eps, func(e int) bool { return !slices.Contains(c.target.Episodes, e) }) {
				continue // does not cover an episode the old download put in the library
			}
		}
		if len(u.others(*c)) == 0 {
			return c, nil, better
		}
		if touching == nil {
			touching = c
		}
	}
	return nil, touching, better
}

func upgradeTakes(d scoring.Decision) bool {
	return d.Accepted() && !d.OverLimit && d.Info.Quality.Resolution >= UpgradeMinResolution
}

// tried are the releases sent before, by ID and by hash (a copy with the hash
// of a torrent sent, message 492).
func (u upgradeAmong) tried() map[string]bool {
	tried := map[string]bool{}
	for _, g := range u.grabs {
		tried[g.ReleaseID] = true
		for _, id := range g.IDs() {
			tried[id] = true
		}
	}
	return tried
}

// others are the downloads, besides the old one, that c would replace.
func (u upgradeAmong) others(c upgradeCandidate) []store.Grab {
	return onlyWithout(heldBy(u.grabs, u.imports, c.target, ""), u.old.ID)
}

// touchingNote says why a release that has episodes of others is not taken.
func (u upgradeAmong) touchingNote(c upgradeCandidate) string {
	if slices.ContainsFunc(u.others(c), func(g store.Grab) bool { return !inTheLibrary(g) }) {
		return upgradeNotImported
	}
	return upgradeOthers
}

// searchUpgrade searches for the item of the old grab. For a grab that holds
// several episodes (several: the episodes its imports say) it makes two
// searches, one by the key of the grab (its first episode) and one by the
// season (the pack), and joins what they find: a range such as S04E01-06
// may come out of only one of them. The list saved for the item is the
// union of the two, without duplicates (the first search's order first), in
// one ReplaceFound under the key of the grab (PlanChoose reads that list). If
// one search could not be done the other is used and saved; if both could
// not, nothing is saved and the first error (or report) is returned. Any
// other item has one search, saved as every search is; so has a grab whose
// key is already the whole season (episode 0): the second search would be
// the same query again. The two searches tell their pass ("episode" and
// "season") in their log lines.
func (r *run) searchUpgrade(ctx context.Context, g store.Grab, several bool) (search.Report, error) {
	if !several || g.Episode == 0 {
		return r.searchAgain(ctx, g)
	}
	r.noSave = true
	defer func() { r.noSave = false }()
	pack := g
	pack.Episode = 0
	defer func() { r.pass = "" }()
	r.pass = "episode"
	rep1, err1 := r.searchAgain(ctx, g)
	r.pass = "season"
	rep2, err2 := r.searchAgain(ctx, pack)
	r.pass = ""
	for _, err := range []error{err1, err2} {
		var u *unavailable
		if err != nil && (ctx.Err() != nil || !errors.As(err, &u)) {
			return search.Report{}, err
		}
		r.halfDone = r.halfDone || err != nil
	}
	ok1, ok2 := err1 == nil && !allFailed(rep1.Indexers), err2 == nil && !allFailed(rep2.Indexers)
	var rep search.Report
	switch {
	case ok1 && ok2:
		rep = rep1
		seen := map[string]bool{}
		for _, d := range rep.Decisions {
			seen[d.ID] = true
		}
		rep.Releases, rep.Notes = maps.Clone(rep1.Releases), maps.Clone(rep1.Notes)
		for _, d := range rep2.Decisions {
			if !seen[d.ID] {
				rep.Decisions = append(slices.Clone(rep.Decisions), d)
				seen[d.ID] = true
				rep.Releases[d.ID], rep.Notes[d.ID] = rep2.Releases[d.ID], rep2.Notes[d.ID]
			}
		}
		for _, u := range rep2.Unmatched {
			if !seen[u.ID()] && !slices.ContainsFunc(rep.Unmatched, func(x search.Unmatched) bool { return x.ID() == u.ID() }) {
				rep.Unmatched = append(rep.Unmatched, u)
			}
		}
		rep.Found = max(rep1.Found, rep2.Found)
		rep.Indexers = append(slices.Clone(rep1.Indexers), rep2.Indexers...)
	case ok1:
		rep = rep1
	case ok2:
		rep = rep2
	case err1 != nil:
		return search.Report{}, err1
	case err2 != nil:
		return search.Report{}, err2
	default:
		return rep1, nil // every indexer failed twice: the caller sees it, the list is not touched
	}
	if err := r.saveFound(ctx, g.Season, g.Episode, rep); err != nil {
		return rep, err
	}
	return rep, nil
}
