package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// «Prendi la serie completa» (deviation 13, message 394 G2-6b): a pack of
// several seasons is taken for a request that does not ask for all of them,
// or whose torrent is already the download of one season (a failed import of
// a pack in absolute numbering). The plan
// adds to the request the seasons it does not have and gives every season of
// the pack a grab on the same torrent, as the automatic send does
// (reservePack). It reads TMDB and the indexer before any lock; the
// confirmation makes it again and does nothing when it differs.
//
// A season of the pack that another download of the request covers is
// replaced (G2-6c, message 403 §6): its grabs are marked replaced in the
// same transaction that gives the season its grab on the pack, an old
// torrent shared by several of them is considered once, an imported season
// is swapped at the import of the pack (D36) and the torrent of one in
// download goes right after the confirmation, as seedDecision and
// filesVerdict say (replacePlans, markReplaced and disposeOld, the ones of
// the adoption). The plan shows each of them, and the confirmation does
// nothing unless they are still the same.

// ErrSeriesChanged: the plan made again at the confirmation differs from the
// one shown; nothing was done.
var ErrSeriesChanged = errors.New("nel frattempo qualcosa è cambiato: niente è stato fatto")

// EventSeriesTaken is the event of a pack of several seasons taken by hand.
const EventSeriesTaken = "series_taken"

// SeriesRequest asks for the plan of a pack of several seasons: a release of
// the last search of an item, or the torrent of a grab of the request.
type SeriesRequest struct {
	RequestID int64
	By        Chooser // who chose the pack: the program, unless the person is said
	// Season and Episode are the item whose search found ReleaseID.
	Season, Episode int
	ReleaseID       string
	// GrabID: the pack is the torrent of this grab (ReleaseID is not used).
	GrabID int64
}

// SeriesSeason is a season of the pack in a plan.
type SeriesSeason struct {
	Number   int
	Episodes int  // on TMDB
	Add      bool // not in the request: the confirmation adds it
	Linked   bool // it has a grab of this torrent already
	// Covered says, in Italian, which other download the season has: the
	// plan cannot be confirmed.
	Covered string
	// Busy: what covers it is another download of the request (Covered
	// names the first), not the state of its items: the confirmation
	// replaces it (Replaces).
	Busy bool
}

// SeriesPlan is what «Prendi la serie completa» does.
type SeriesPlan struct {
	SeriesRequest
	Request     store.Request
	Title       string
	Indexer     string
	Size        int64
	Score       int
	Quality     string
	Refused     string // why the search left the release out, in Italian
	InfoHash    string
	ExtraHashes []string
	// Base is the grab of the request that has this torrent already: then
	// nothing is downloaded, and a failed import of it is tried again with
	// the other seasons.
	Base *store.Grab
	// InClient: the torrent is in the downloader already (not added again).
	InClient bool
	// Payload is the file of the release, to add to the downloader (only
	// when there is no Base and the torrent is not there).
	Payload *indexer.Payload
	Seasons []SeriesSeason
	// Absolute: the videos of the torrent are numbered as a pack in absolute
	// numbering: after the confirmation they are matched with TMDB.
	Absolute bool
	// Complete: the pack has every regular season of the show on TMDB.
	Complete bool
	Problem  string // why it cannot be confirmed, in Italian
	// Replaces are the other downloads of the seasons that are Busy, and
	// what happens to each and to its torrent.
	Replaces []ReplacePlan
	added    map[int]*tmdb.Season
	// Matching is the automatic matching of a pack in absolute numbering
	// taken from a failed import (planFailedSeries): the confirmation saves
	// it with the seasons, and the import needs no matching after (message
	// 403, step 4). It is part of the plan of the failed import, whose key
	// has it.
	Matching *MatchPlan
	// notPack: the torrent is not a pack of several seasons, by its name
	// or by its matching: «Risolvi…» does not offer the whole series.
	notPack bool
}

// Matched reports whether the confirmation saves the matching of the files
// with the seasons: they import right away.
func (p SeriesPlan) Matched() bool { return p.Matching != nil }

// Key is what a confirmation stands for.
func (p SeriesPlan) Key() string {
	var b strings.Builder
	fmt.Fprintf(&b, "r%d s%d e%d rel=%q g%d hash=%s client=%t abs=%t complete=%t problem=%q", p.RequestID, p.Season, p.Episode, p.ReleaseID, p.GrabID, p.InfoHash, p.InClient, p.Absolute, p.Complete, p.Problem)
	if p.Base != nil {
		fmt.Fprintf(&b, " base=%d:%s", p.Base.ID, p.Base.State)
	}
	for _, sn := range p.Seasons {
		fmt.Fprintf(&b, " S%d:%d:%t:%t:%q", sn.Number, sn.Episodes, sn.Add, sn.Linked, sn.Covered)
	}
	// What sameReplaces compares (the ratio is not: it changes all the time).
	for _, rp := range p.Replaces {
		fmt.Fprintf(&b, " R%d:%t:%t:%t:%t:%q", rp.Grab.ID, rp.Remove, rp.Seed.Retire, rp.Files, rp.Imported, rp.LibraryFiles)
	}
	return b.String()
}

// Range is the seasons of the pack as "S01-S04".
func (p SeriesPlan) Range() string {
	if len(p.Seasons) == 0 {
		return ""
	}
	return fmt.Sprintf("S%02d-S%02d", p.Seasons[0].Number, p.Seasons[len(p.Seasons)-1].Number)
}

// seasonNumbers are the numbers of the seasons of the plan.
func (p SeriesPlan) seasonNumbers() []int {
	out := make([]int, len(p.Seasons))
	for i, sn := range p.Seasons {
		out[i] = sn.Number
	}
	return out
}

// SeriesResult is what the confirmation did, in Italian.
type SeriesResult struct {
	Lines []string
	// Replaced is what happened to the torrents of the downloads replaced.
	Replaced AdoptResult
}

// IsSeriesPack reports whether the title of a release is a pack of several
// seasons, the ones «Prendi la serie completa» is offered for.
func IsSeriesPack(title string) bool { return release.Parse(title).MultiSeason() }

// PlanSeries makes the plan of «Prendi la serie completa». Nothing is
// changed by it; it reads TMDB and the indexer, with no lock.
func (s *Service) PlanSeries(ctx context.Context, sr SeriesRequest) (SeriesPlan, error) {
	return s.planSeries(ctx, sr, nil)
}

// planSeries makes the plan; prev, at the confirmation, is the plan shown:
// its torrent is not fetched again.
func (s *Service) planSeries(ctx context.Context, sr SeriesRequest, prev *SeriesPlan) (SeriesPlan, error) {
	req, err := s.Store.Request(ctx, sr.RequestID)
	if err != nil {
		return SeriesPlan{}, err
	}
	if req.Kind != string(tmdb.KindShow) {
		return SeriesPlan{}, userErrorf("solo una serie ha le stagioni")
	}
	if s.TMDB == nil {
		return SeriesPlan{}, userErrorf("TMDB non è configurato: non posso leggere le stagioni della serie")
	}
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return SeriesPlan{}, err
	}
	plan := SeriesPlan{SeriesRequest: sr, Request: req}
	if err := s.seriesSource(ctx, &plan, grabs, prev); err != nil {
		return SeriesPlan{}, err
	}
	info := release.Parse(plan.Title)
	var matched []int
	if !info.MultiSeason() {
		if matched, err = s.matchedSeasons(ctx, plan); err != nil {
			return SeriesPlan{}, err
		}
		if len(matched) == 0 {
			plan.Problem, plan.notPack = "il titolo non dice più stagioni: non è una serie completa", true
			return plan, nil
		}
	}
	sh, err := s.TMDB.Show(ctx, req.TMDBID)
	if err != nil {
		return SeriesPlan{}, fmt.Errorf("read the show from TMDB: %w", err)
	}
	episodes := regularSeasons(sh)
	numbers := search.PackSeasons(info, episodes)
	if matched != nil {
		numbers = matched
	}
	var unknown []string
	for _, n := range numbers {
		if _, ok := episodes[n]; !ok {
			unknown = append(unknown, fmt.Sprintf("S%02d", n))
		}
	}
	if len(numbers) == 0 || len(unknown) > 0 {
		plan.Problem = fmt.Sprintf("TMDB non ha le stagioni %s di «%s»", strings.Join(unknown, ", "), sh.Title)
		return plan, nil
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return SeriesPlan{}, err
	}
	imports, err := importsIfPartial(ctx, s.Store, grabs)
	if err != nil {
		return SeriesPlan{}, err
	}
	plan.Seasons = seriesSeasons(numbers, episodes, items, grabs, imports, plan.IDs())
	plan.Complete = true
	for n := range episodes {
		if !slices.Contains(numbers, n) {
			plan.Complete = false
		}
	}
	// What TMDB says of the seasons to add is read now: never under the lock.
	for _, sn := range plan.Seasons {
		if !sn.Add {
			continue
		}
		if plan.added == nil {
			plan.added = map[int]*tmdb.Season{}
		}
		if sd, err := s.TMDB.Season(ctx, req.TMDBID, sn.Number); err != nil {
			s.log().Warn("episodes of a season of a pack not read: read later", "request", req.ID, "season", sn.Number, "err", err)
			plan.added[sn.Number] = nil
		} else {
			plan.added[sn.Number] = &sd
		}
	}
	plan.Problem = seriesProblem(plan.Seasons)
	if plan.Problem == "" && plan.Base != nil {
		if err := s.seriesBaseTorrent(ctx, &plan); err != nil {
			return SeriesPlan{}, err
		}
	}
	if plan.Problem == "" {
		if err := s.seriesReplaces(ctx, &plan, grabs, imports); err != nil {
			return SeriesPlan{}, err
		}
	}
	return plan, nil
}

// matchedSeasons are the seasons of the pack of a failed import whose name
// does not say several (a torrent linked by hand is often its bare name):
// those its matching with TMDB puts the files in, when the matching can be
// confirmed and has a season outside the request (message 414, K4b); nil
// otherwise. Only «Risolvi…» asks (GrabID): the search goes by the name.
func (s *Service) matchedSeasons(ctx context.Context, plan SeriesPlan) ([]int, error) {
	if plan.GrabID == 0 || plan.Base == nil || plan.Base.Episode != 0 || plan.Base.Season <= 0 {
		return nil, nil
	}
	m := FailedPlan{Request: plan.Request, Grab: *plan.Base, Action: FailedMatch}
	if err := s.planFailedMatch(ctx, &m); err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		s.log().Warn("matching of a pack not read for the whole series", "request", plan.Request.ID, "grab", plan.Base.ID, "err", err)
		return nil, nil
	}
	if m.Problem != "" || !m.Match.Confirmable() {
		return nil, nil
	}
	items, err := s.Store.Items(ctx, plan.Request.ID)
	if err != nil {
		return nil, err
	}
	seasons := matchSeasons(m.Match)
	if len(outsideOf(seasons, items)) == 0 {
		return nil, nil
	}
	return seasons, nil
}

// seriesReplaces makes the plans of the other downloads of the seasons that
// are Busy: the grabs that cover each season, in the order of the seasons,
// replaced by the pack (its path, when it is in the downloader already,
// decides what happens to files in the same place). An imported one that
// the swap cannot take whole stops the plan, as it stops an adoption.
func (s *Service) seriesReplaces(ctx context.Context, plan *SeriesPlan, grabs []store.Grab, imports []store.Import) error {
	var olds []oldGrab
	other := slices.DeleteFunc(slices.Clone(grabs), func(g store.Grab) bool { return grabHas(g, plan.IDs()...) })
	for _, sn := range plan.Seasons {
		if !sn.Busy {
			continue
		}
		tg := targetOf(true, sn.Number, nil)
		for _, g := range coveringGrabs(other, imports, tg, "") {
			olds = append(olds, oldGrab{Grab: g, Target: tg})
		}
	}
	if len(olds) == 0 {
		return nil
	}
	newPath := ""
	if plan.InClient {
		if t, err := getTorrent(ctx, s.Torrents, plan.IDs()...); err == nil {
			newPath = t.ContentPath
		}
	}
	rps, err := s.replacePlans(ctx, olds, false, newPath)
	if errors.Is(err, ErrAdoptImported) {
		plan.Problem = err.Error()
		return nil
	}
	if err != nil {
		return err
	}
	plan.Replaces = rps
	return nil
}

// busyGrabs are the ids of the grabs that cover the seasons of the plan that
// are Busy, sorted: at the confirmation they must be the ones of Replaces.
func busyGrabs(plan SeriesPlan, grabs []store.Grab, imports []store.Import) []int64 {
	var ids []int64
	other := slices.DeleteFunc(slices.Clone(grabs), func(g store.Grab) bool { return grabHas(g, plan.IDs()...) })
	for _, sn := range plan.Seasons {
		if sn.Busy {
			for _, g := range coveringGrabs(other, imports, targetOf(true, sn.Number, nil), "") {
				ids = append(ids, g.ID)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// IDs are the hashes the torrent of the plan is known by.
func (p SeriesPlan) IDs() []string {
	return append([]string{p.InfoHash}, p.ExtraHashes...)
}

// seriesSource reads the torrent of the plan: the grab asked for, the grab
// of the request with the release, or the release fetched from its indexer
// (prev's when the plan is made again).
func (s *Service) seriesSource(ctx context.Context, plan *SeriesPlan, grabs []store.Grab, prev *SeriesPlan) error {
	useGrab := func(g store.Grab) {
		plan.Base = &g
		plan.Title, plan.Indexer, plan.Size, plan.Score, plan.Quality = g.Title, g.Indexer, g.Size, g.Score, g.Quality
		plan.InfoHash, plan.ExtraHashes = g.InfoHash, g.ExtraHashes
	}
	if plan.GrabID != 0 {
		i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == plan.GrabID && g.State != store.GrabReplaced })
		if i < 0 {
			return ErrSeriesChanged
		}
		useGrab(grabs[i])
		return nil
	}
	if i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ReleaseID == plan.ReleaseID && g.State != store.GrabReplaced }); i >= 0 {
		useGrab(grabs[i])
		return nil
	}
	found, err := s.Store.Found(ctx, plan.RequestID, plan.Season, plan.Episode)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(found, func(f store.FoundRelease) bool { return f.ReleaseID == plan.ReleaseID })
	if i < 0 {
		return ErrChooseGone
	}
	f := found[i]
	plan.Title, plan.Indexer, plan.Size, plan.Score, plan.Quality = f.Title, f.Indexer, f.Size, f.Score, f.Quality
	if f.Status != store.FoundAccepted {
		plan.Refused = f.Reason
	}
	var payload indexer.Payload
	switch {
	case prev != nil && prev.Payload != nil:
		payload = *prev.Payload
	case prev != nil:
		// The plan shown had the torrent of a grab: a grab gone since is a
		// plan that changed.
		return ErrSeriesChanged
	case s.Indexer == nil:
		return ErrNoIndexer
	default:
		if payload, _, err = s.fetchFile(ctx, pickOfFound(plan.Season, plan.Episode, f).Release, s.fileLimit(0), true); err != nil {
			return &FetchError{Indexer: f.Indexer, Err: err}
		}
	}
	hs, err := payload.Hashes()
	switch {
	case err != nil && f.InfoHash == "":
		return userErrorf("non riesco a leggere il torrent della release: %v", err)
	case err != nil:
		hs = indexer.Hashes{V1: f.InfoHash}
	}
	plan.InfoHash = hs.Primary()
	if plan.InfoHash == "" {
		plan.InfoHash = strings.ToLower(f.InfoHash)
	}
	plan.ExtraHashes = otherIDs(plan.InfoHash, hs.All())
	if i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.State != store.GrabReplaced && grabHas(g, plan.IDs()...) }); i >= 0 {
		useGrab(grabs[i])
		return nil
	}
	existing, err := s.Torrents.List(ctx)
	if err != nil {
		return fmt.Errorf("check the downloader: %w", err)
	}
	plan.InClient = findTorrent(existing, plan.IDs()...) != nil
	if !plan.InClient {
		plan.Payload = &payload
	}
	return nil
}

// seriesBaseTorrent checks that the torrent of the grab of the plan is still
// in the downloader, and whether its videos are in absolute numbering.
func (s *Service) seriesBaseTorrent(ctx context.Context, plan *SeriesPlan) error {
	if _, err := getTorrent(ctx, s.Torrents, plan.Base.IDs()...); err != nil {
		if errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
			plan.Problem = "il torrent non è più fra i download"
			return nil
		}
		return fmt.Errorf("read the torrent of the grab %d: %w", plan.Base.ID, err)
	}
	plan.InClient = true
	_, problem, err := s.matchFiles(ctx, *plan.Base)
	if err != nil {
		return err
	}
	plan.Absolute = problem == ""
	return nil
}

// seriesSeasons says what every season of the pack has: added, linked to
// the torrent (ids) already, or covered by another download.
func seriesSeasons(numbers []int, episodes map[int]int, items []store.Item, grabs []store.Grab, imports []store.Import, ids []string) []SeriesSeason {
	var other []store.Grab
	for _, g := range grabs {
		if !grabHas(g, ids...) {
			other = append(other, g)
		}
	}
	out := make([]SeriesSeason, 0, len(numbers))
	for _, n := range numbers {
		sn := SeriesSeason{Number: n, Episodes: episodes[n]}
		sn.Linked = slices.ContainsFunc(grabs, func(g store.Grab) bool {
			return g.Season == n && g.State != store.GrabReplaced && grabHas(g, ids...)
		})
		inRequest := slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == n })
		sn.Add = !inRequest
		switch c := coveringGrabs(other, imports, targetOf(true, n, nil), ""); {
		case sn.Linked:
		case len(c) > 0:
			sn.Covered, sn.Busy = fmt.Sprintf("«%s» (%s)", c[0].Title, stateText(c[0].State)), true
		case inRequest && slices.ContainsFunc(items, func(it store.Item) bool {
			return it.Season == n && (it.State == store.StateSent || it.State == store.StatePartial)
		}):
			sn.Covered = "puntate già inviate"
		case inRequest && !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == n && it.Episode == 0 }):
			sn.Covered = "nella richiesta ci sono solo alcune puntate"
		}
		out = append(out, sn)
	}
	return out
}

// seriesProblem says why a plan with these seasons cannot be confirmed.
func seriesProblem(seasons []SeriesSeason) string {
	var covered []string
	linked := 0
	for _, sn := range seasons {
		if sn.Covered != "" && !sn.Busy {
			covered = append(covered, fmt.Sprintf("la stagione %d ha già %s", sn.Number, sn.Covered))
		}
		if sn.Linked {
			linked++
		}
	}
	switch {
	case len(covered) > 0:
		return strings.Join(covered, "; ") + ": quello che c'è resta com'è, e la serie completa non si prende"
	case linked == len(seasons):
		return "tutte le stagioni del pacchetto hanno già questo torrent"
	}
	return ""
}

// TakeSeries carries out a plan of «Prendi la serie completa». The plan is
// made again before the lock (TMDB) and must be the one shown; under the
// lock of the request the seasons are read again in the transaction that
// adds them, with the grabs. A torrent to add is added first, under the
// lock, and taken back if the transaction fails.
func (s *Service) TakeSeries(ctx context.Context, confirmed SeriesPlan) (SeriesResult, error) {
	plan, err := s.planSeries(ctx, confirmed.SeriesRequest, &confirmed)
	if errors.Is(err, ErrChooseGone) || errors.Is(err, store.ErrNotFound) {
		return SeriesResult{}, ErrSeriesChanged
	}
	if err != nil {
		return SeriesResult{}, err
	}
	if plan.Key() != confirmed.Key() {
		return SeriesResult{}, ErrSeriesChanged
	}
	if plan.Problem != "" {
		return SeriesResult{}, userErrorf("%s", plan.Problem)
	}
	plan.Matching = confirmed.Matching // made again and compared by doFailedSeries
	requestID := plan.Request.ID
	log := s.log().With("request", requestID, "hash", plan.InfoHash, "title", plan.Title)
	unlock, err := s.Store.RequestLocks().Lock(ctx, requestID)
	if err != nil {
		return SeriesResult{}, err
	}
	res, err := s.takeSeries(ctx, plan, log)
	unlock()
	if err != nil {
		return SeriesResult{}, err
	}
	for _, sn := range plan.Seasons {
		if sn.Add {
			s.saveAddedSeason(ctx, plan.Request, sn.Number, plan.added[sn.Number])
		}
	}
	s.Wake()
	return res, nil
}

// takeSeries is TakeSeries under the lock of the request.
func (s *Service) takeSeries(ctx context.Context, plan SeriesPlan, log *slog.Logger) (SeriesResult, error) {
	requestID := plan.Request.ID
	if err := s.mayChoose(ctx, requestID, plan.By); err != nil {
		return SeriesResult{}, err
	}
	replaced := "sostituito a mano dalla serie completa: " + plan.Title
	if plan.Base != nil {
		if has, err := s.Store.HasSwapForGrab(ctx, plan.Base.ID); err != nil {
			return SeriesResult{}, err
		} else if has {
			return SeriesResult{}, ErrFailedSwap
		}
	}
	// The failed imports of the torrent that were to take the place of what is in
	// the library are put back in the queue as they were confirmed (retrySwap),
	// after the rest is recorded.
	swaps, err := s.failedSwaps(ctx, requestID, plan)
	if err != nil {
		return SeriesResult{}, err
	}
	added, since := false, s.now()
	if plan.Payload != nil {
		opts := download.AddOptions{}
		if len(plan.Payload.Torrent) > 0 {
			opts.Files = []download.TorrentFile{{Name: torrentFileName(plan.Title), Data: plan.Payload.Torrent}}
		} else {
			opts.URLs = []string{plan.Payload.Magnet}
		}
		if err := s.handOver(ctx, requestID, plan.By, opts); err != nil {
			if noAnswer(ctx, err) {
				s.takeBack(ctx, plan.IDs(), since, false, log)
			}
			return SeriesResult{}, fmt.Errorf("invio del torrent non riuscito: %w", err)
		}
		added = true
		log.Info("pack of several seasons sent", "downloader", download.Kind(s.Torrents))
	}
	numbers := plan.seasonNumbers()
	note := PackNote(numbers)
	var made []int
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		made = nil
		grabOf := map[int]int64{}
		grabs, err := tx.Grabs(ctx, requestID)
		if err != nil {
			return err
		}
		items, err := tx.Items(ctx, requestID)
		if err != nil {
			return err
		}
		imports, err := importsIfPartial(ctx, tx, grabs)
		if err != nil {
			return err
		}
		episodes := map[int]int{}
		for _, sn := range plan.Seasons {
			episodes[sn.Number] = sn.Episodes
		}
		now := seriesSeasons(numbers, episodes, items, grabs, imports, plan.IDs())
		if !slices.Equal(now, plan.Seasons) {
			return ErrSeriesChanged
		}
		// The downloads replaced are still the ones of the plan: none more,
		// none less, none in another state.
		want := make([]int64, 0, len(plan.Replaces))
		for _, rp := range plan.Replaces {
			i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == rp.Grab.ID })
			if i < 0 || grabs[i].State != rp.Grab.State || grabs[i].InfoHash != rp.Grab.InfoHash {
				return ErrSeriesChanged
			}
			want = append(want, rp.Grab.ID)
		}
		slices.Sort(want)
		if !slices.Equal(busyGrabs(plan, grabs, imports), want) {
			return ErrSeriesChanged
		}
		if plan.Base != nil {
			i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == plan.Base.ID })
			if i < 0 || grabs[i].State != plan.Base.State || grabs[i].InfoHash != plan.Base.InfoHash {
				return ErrSeriesChanged
			}
		}
		var add []store.Item
		for _, sn := range plan.Seasons {
			if sn.Add {
				add = append(add, store.Item{Season: sn.Number})
			}
		}
		if len(add) > 0 {
			if err := tx.AddItems(ctx, requestID, add); err != nil {
				return err
			}
		}
		pack := store.Grab{
			RequestID: requestID, ReleaseID: plan.ReleaseID, InfoHash: plan.InfoHash, ExtraHashes: plan.ExtraHashes,
			Title: plan.Title, Indexer: plan.Indexer, Size: plan.Size, Score: plan.Score, Quality: plan.Quality,
			Method: MethodManual, State: store.GrabDownloading,
		}
		if plan.Base != nil {
			b := *plan.Base
			pack.ReleaseID, pack.Indexer, pack.Size, pack.Score, pack.Quality, pack.Method = b.ReleaseID, b.Indexer, b.Size, b.Score, b.Quality, b.Method
		}
		for _, sn := range plan.Seasons {
			if sn.Linked {
				continue
			}
			g := pack
			g.Season, g.Episode = sn.Number, 0
			added, err := tx.AddGrab(ctx, g)
			if err != nil {
				return fmt.Errorf("add the grab of season %d: %w", sn.Number, err)
			}
			grabOf[sn.Number] = added.ID
			if err := tx.SetItem(ctx, requestID, sn.Number, 0, store.StateSent, note); err != nil {
				return err
			}
			if err := tx.DropUnsentEpisodes(ctx, requestID, sn.Number); err != nil {
				return err
			}
			made = append(made, sn.Number)
		}
		// The other downloads of the Busy seasons: replaced by the grab of
		// their season, in the same transaction.
		if err := s.markReplaced(ctx, tx, replacedMarks{
			RequestID: requestID, Plans: plan.Replaces, NewGrab: func(old store.Grab) int64 { return grabOf[old.Season] },
			Replaced: replaced, Why: "sostituito a mano dalla serie completa", How: "sostituito a mano dalla serie completa",
		}); err != nil {
			return err
		}
		// A failed import of the torrent is tried again with every season:
		// a pack in absolute numbering waits for its matching, once, unless
		// the plan has it: then it is saved here and the seasons import
		// with it.
		if b := plan.Base; b != nil && b.State == store.GrabImportFailed && swaps[b.ID] == nil {
			g := *b
			g.State, g.Note = store.GrabCompleted, "import da riprovare"
			if err := tx.UpdateGrab(ctx, g); err != nil {
				return err
			}
		}
		// The other seasons of the torrent stopped for the seasons outside
		// the request (K4a): those seasons are in it now.
		for _, o := range grabs {
			if o.State == store.GrabImportFailed && OutsideSeasons(o.Note) && o.ID != baseID(plan.Base) && grabHas(o, plan.IDs()...) && swaps[o.ID] == nil {
				o.State, o.Note = store.GrabCompleted, "import da riprovare"
				if err := tx.UpdateGrab(ctx, o); err != nil {
					return err
				}
			}
		}
		if plan.Matching != nil {
			if err := saveMatchIn(ctx, tx, requestID, plan.InfoHash, baseID(plan.Base), plan.Title, store.MapAuto, plan.Matching, awaitsAny); err != nil {
				return err
			}
		}
		return tx.AddEvent(ctx, store.Event{RequestID: requestID, GrabID: baseID(plan.Base), Kind: EventSeriesTaken,
			Message: fmt.Sprintf("serie completa presa (%s): %s", plan.Range(), plan.Title)})
	})
	if err != nil {
		if added {
			s.takeBack(ctx, plan.IDs(), since, true, log)
		}
		return SeriesResult{}, err
	}
	log.Info("pack of several seasons taken", "seasons", numbers, "grabs", made, "replaced", len(plan.Replaces))
	res := SeriesResult{Lines: seriesLines(plan, made)}
	// The grabs are recorded: now the torrents replaced go (as Adopt does).
	s.disposeOld(ctx, plan.IDs(), plan.Replaces, replaced, log, &res.Replaced)
	for id, saved := range swaps {
		g, err := s.Store.Grab(ctx, id)
		if err != nil {
			return res, err
		}
		ok, err := s.retrySwap(ctx, g, saved)
		if err != nil {
			return res, err // it is still a failed import: «Risolvi…» tries it again
		}
		if !ok {
			res.Lines = append(res.Lines, fmt.Sprintf("la stagione %d non si importa: %s", g.Season, replacementChangedNote))
		}
	}
	return res, nil
}

// failedSwaps are the replacements saved for the failed imports that the plan puts
// back in the queue, by grab: the one it is made from, and the other seasons of
// its torrent stopped for the seasons outside the request.
func (s *Service) failedSwaps(ctx context.Context, requestID int64, plan SeriesPlan) (map[int64]map[int64][]string, error) {
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return nil, err
	}
	out := map[int64]map[int64][]string{}
	for _, g := range grabs {
		if g.State != store.GrabImportFailed || g.ID != baseID(plan.Base) && !(OutsideSeasons(g.Note) && grabHas(g, plan.IDs()...)) {
			continue
		}
		saved, err := s.Store.Replacements(ctx, g.ID)
		if err != nil {
			return nil, err
		}
		if len(saved) > 0 {
			out[g.ID] = saved
		}
	}
	return out, nil
}

func baseID(g *store.Grab) int64 {
	if g == nil {
		return 0
	}
	return g.ID
}

// seriesLines says, in Italian, what the confirmation did.
func seriesLines(plan SeriesPlan, made []int) []string {
	var lines []string
	var addedS []string
	for _, sn := range plan.Seasons {
		if sn.Add {
			addedS = append(addedS, fmt.Sprint(sn.Number))
		}
	}
	if len(addedS) > 0 {
		lines = append(lines, "stagioni aggiunte alla richiesta: "+strings.Join(addedS, ", "))
	}
	ss := make([]string, len(made))
	for i, n := range made {
		ss[i] = fmt.Sprint(n)
	}
	lines = append(lines, fmt.Sprintf("le stagioni %s vanno con «%s» (%s)", strings.Join(ss, ", "), plan.Title, PackNote(plan.seasonNumbers())))
	switch {
	case plan.Payload != nil:
		lines = append(lines, "torrent inviato ai download")
	case plan.Base != nil && plan.Base.State == store.GrabImportFailed:
		lines = append(lines, "import rimesso in coda per tutte le stagioni: si fa fra pochi secondi, l'esito è nella pagina della richiesta")
	default:
		lines = append(lines, "il torrent è già fra i download: niente da scaricare di nuovo")
	}
	if plan.Absolute {
		lines = append(lines, "file in numerazione assoluta: si abbinano con TMDB prima dell'import (da soli se tutto torna, altrimenti da «Risolvi…»)")
	}
	return lines
}

// grabHas reports whether g is a grab of the torrent known by ids.
func grabHas(g store.Grab, ids ...string) bool {
	for _, id := range g.IDs() {
		for _, x := range ids {
			if x != "" && strings.EqualFold(id, x) {
				return true
			}
		}
	}
	return false
}
