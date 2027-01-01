package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Choosing a release by hand: the release is one the last search found and
// saved, and the choice goes through the same plan and the same transaction
// as an adoption (see Adopt): the item must not be covered by another
// download, unless the replacement is asked for, and the release then
// becomes a grab with the method "manual".
var (
	// ErrChooseGone is returned for a release that is not in the saved list any more.
	ErrChooseGone = errors.New("la release non è più nell'elenco: la ricerca è stata rifatta")
	// ErrChooseRefused is returned for a release the search refused, when
	// accepting it anyway was not asked for.
	ErrChooseRefused = errors.New("la ricerca ha scartato questa release")
	// ErrNoIndexer is returned when there is no Prowlarr to fetch the release from.
	ErrNoIndexer = errors.New("Prowlarr non è configurato: non posso scaricare la release")
)

// ChooseRequest asks to send a release of the last search of an item.
type ChooseRequest struct {
	By        Chooser // who chose the release: the program, unless the person is said
	RequestID int64
	Season    int // 0 for a movie
	Episode   int // 0 with a season: the pack
	ReleaseID string
	Override  bool // "accetta comunque": also a release the search refused
	Replace   bool // replace the download the item already has, if not imported
	// Method is the method of the grab made; "" means MethodManual. The
	// automatic replacement of D48 sets MethodUpgrade.
	Method string
	// Target, when set, is what the release holds, in place of what its
	// name and the item say (pickTarget): the automatic replacement of D48
	// reads it from the name of the release (a pack, or the episodes it
	// writes out), because it searched by the item of the old grab.
	Target *AdoptTarget
	// Silent and SilentSince are for the grab (retry.go).
	Silent      []string
	SilentSince time.Time
}

// FetchError is the failure of «Usa questa» to have the file of the release
// (the .torrent, through Prowlarr): Indexer is the indexer it comes from,
// Err why (indexer.TimeoutError, indexer.StatusError, Prowlarr not
// answering...). view.FetchMessage says it in Italian.
type FetchError struct {
	Indexer string
	Err     error
}

func (e *FetchError) Error() string {
	return fmt.Sprintf("fetch the release from %s: %v", cmp.Or(e.Indexer, "its indexer"), e.Err)
}
func (e *FetchError) Unwrap() error { return e.Err }

// NextAccepted is the release to try after the one with releaseID in the
// saved list of an item (found, in its order): the first accepted one after
// it that is not already sent (taken) nor discarded before, by its ID or by
// its hash; "" when none.
func NextAccepted(found []store.FoundRelease, releaseID string, taken, discarded map[string]bool) string {
	after := false
	in := func(m map[string]bool, f store.FoundRelease) bool {
		return m[f.ReleaseID] || (f.InfoHash != "" && m[strings.ToLower(f.InfoHash)])
	}
	for _, f := range found {
		switch {
		case f.ReleaseID == releaseID:
			after = true
		case after && f.Status == store.FoundAccepted && !in(taken, f) && !in(discarded, f):
			return f.ReleaseID
		}
	}
	return ""
}

// PlanChoose says what choosing the release will do, without changing
// anything: it fetches the torrent file (or the magnet) and makes the plan of
// an adoption of it. A release whose grab was replaced (D40) is a revival of
// that grab (revive.go), and so is one whose import failed: the file is fetched only when the release has to be
// sent again.
func (s *Service) PlanChoose(ctx context.Context, cr ChooseRequest) (AdoptPlan, error) {
	if s.Indexer == nil {
		return AdoptPlan{}, ErrNoIndexer
	}
	found, err := FoundWithOwn(ctx, s.Store, cr.RequestID, cr.Season, cr.Episode)
	if err != nil {
		return AdoptPlan{}, err
	}
	req, err := s.Store.Request(ctx, cr.RequestID)
	if err != nil {
		return AdoptPlan{}, err
	}
	most, err := s.maxFor(ctx, req)
	if err != nil {
		return AdoptPlan{}, err
	}
	found = OverMax(found, most, req)
	var f *store.FoundRelease
	for i := range found {
		if found[i].ReleaseID == cr.ReleaseID {
			f = &found[i]
		}
	}
	if f == nil {
		return AdoptPlan{}, ErrChooseGone
	}
	c := &Chosen{ReleaseID: f.ReleaseID, Indexer: f.Indexer, Score: f.Score, Quality: f.Quality, Size: f.Size, OverLimit: f.OverLimit, Method: cr.Method,
		Silent: cr.Silent, SilentSince: cr.SilentSince}
	if f.Status != store.FoundAccepted {
		c.Refused = f.Reason
		if c.Refused == "" {
			c.Refused = "non accettata dalla ricerca"
		}
		if !cr.Override {
			return AdoptPlan{}, fmt.Errorf("%w: %s", ErrChooseRefused, c.Refused)
		}
	}
	pick := pickOfFound(cr.Season, cr.Episode, *f)
	tg := pickTarget(pick, isShow(req))
	var dropped []int
	if cr.Target != nil {
		tg = cr.Target.clone()
	} else if tg, dropped, err = s.onTMDBTarget(ctx, req.ID, tg); err != nil {
		return AdoptPlan{}, err
	}
	ar := AdoptRequest{By: cr.By, RequestID: cr.RequestID, Target: &tg, Replace: cr.Replace, Chosen: c}

	// A release whose grab was replaced (D40) comes back on that grab. What
	// it needs is known before anything is fetched: a torrent still in the
	// client, or one gone with its imports, needs no file, so an indexer
	// that does not answer cannot stop it; only a re-send does.
	grabs, err := s.Store.Grabs(ctx, cr.RequestID)
	if err != nil {
		return AdoptPlan{}, err
	}
	h := strings.ToLower(f.InfoHash)
	if i := slices.IndexFunc(grabs, func(g store.Grab) bool {
		if g.Season != tg.Season && release.Parse(g.Title).MultiSeason() {
			return false // the same pack, for another season
		}
		return g.ReleaseID == cr.ReleaseID && canComeBack(g, req.ByHand) ||
			g.State == store.GrabImportFailed && h != "" && slices.Contains(g.IDs(), h) && cr.Method != MethodUpgrade
	}); i >= 0 && (cr.Method != MethodUpgrade || grabs[i].State == store.GrabReplaced) {
		ar.Revive = grabs[i].ID
		rv, err := s.reviveState(ctx, cr.RequestID, ar.Revive)
		if err != nil {
			return AdoptPlan{}, err
		}
		if rv.how != ReviveResend {
			plan, err := s.planAdopt(ctx, ar)
			return withDropped(plan, err, dropped)
		}
	} else if _, ok := linkedElsewhere(grabs, []string{h}, tg, 0); ok && h != "" && cr.Method != MethodUpgrade {
		// Its pack is there for another season: linked, with nothing sent.
		ar.Hash = h
		plan, err := s.planAdopt(ctx, ar)
		return withDropped(plan, err, dropped)
	} else if h != "" && slices.ContainsFunc(grabs, func(g store.Grab) bool { return slices.Contains(g.IDs(), h) }) {
		// Another copy of a torrent the request has (message 490): the plan
		// would refuse it once fetched (ErrAdoptLinked, the hash is the
		// request's), so it is refused before asking the indexer for it.
		// Never a torrent replaced with itself.
		return AdoptPlan{}, ErrAdoptLinked
	}
	payload, _, err := s.fetchFile(ctx, pick.Release, s.fileLimit(0), cr.Method != MethodUpgrade)
	if err != nil {
		return AdoptPlan{}, &FetchError{Indexer: f.Indexer, Err: err}
	}
	if cr.Method == MethodUpgrade {
		// Nobody chose it: the discards count, and which torrent it is
		// comes out only now for a release found with no hash (message 512).
		why, err := s.knownTorrent(ctx, cr.RequestID, torrentIDs(pick.Release, payload))
		if err != nil {
			return AdoptPlan{}, err
		}
		if why != "" {
			return AdoptPlan{}, &knownTorrentError{reason: why}
		}
	}
	ar.Payload = &payload
	plan, err := s.planAdopt(ctx, ar)
	return withDropped(plan, err, dropped)
}

// onTMDBTarget leaves out of the target of a release chosen by hand the
// episodes its season does not have on TMDB (message 389, G1-2): accepted
// anyway, such a release marks and imports only the others; the files of
// those stay in the torrent («Riprova l'import» takes them once TMDB lists
// them). It returns the episodes left out. A target with none of its
// episodes on TMDB stays as it is: the check of the target refuses it.
func (s *Service) onTMDBTarget(ctx context.Context, requestID int64, tg AdoptTarget) (AdoptTarget, []int, error) {
	if tg.Season <= 0 || len(tg.Episodes) == 0 {
		return tg, nil, nil
	}
	known, err := s.knownEpisodes(ctx, requestID, tg.Season)
	if err != nil || len(known) == 0 {
		return tg, nil, err
	}
	var keep, dropped []int
	for _, e := range tg.Episodes {
		if slices.Contains(known, e) {
			keep = append(keep, e)
		} else {
			dropped = append(dropped, e)
		}
	}
	if len(keep) == 0 {
		return tg, nil, nil
	}
	tg.Episodes = keep
	return tg, dropped, nil
}

// withDropped adds to a plan the episodes left out by onTMDBTarget.
func withDropped(plan AdoptPlan, err error, dropped []int) (AdoptPlan, error) {
	if err == nil && len(dropped) > 0 {
		eps := make([]string, len(dropped))
		for i, e := range dropped {
			eps[i] = fmt.Sprint(e)
		}
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("TMDB non ha gli episodi %s: non si segnano e i loro file restano nel torrent (si prendono con «Riprova l'import» quando TMDB li aggiunge)", strings.Join(eps, ", ")))
	}
	return plan, err
}
