package requests

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// A pack in absolute numbering (deviation 12, message 394 G2-5): files
// numbered 1..N across the seasons, DuckTales 001 … 100. Its import is
// matched to the seasons and episodes of TMDB (internal/absolute) and the
// matching is saved (absolute_map) before the import reads it:
//
//   - the monitor never reads TMDB under the lock of the request: a pack in
//     absolute numbering without a matching fails its import with
//     absoluteToMatch in the note (awaitsMatching);
//   - MatchPending (a round of the scheduler) makes the plan with no lock,
//     and applies it when it is automatic (every title matches, one order);
//     otherwise the note says it is to be confirmed;
//   - the download of one season is matched on its way, at the first round
//     that knows its files (matchComing);
//   - «Abbina con TMDB» (FailedMatch) shows the plan, with the rows to check
//     first, and its confirmation saves it as confirmed.
//
// Applying a plan saves the matching and puts the import back in the queue.

// EpisodeOrders is the part of TMDB the matching reads besides Metadata:
// the episode groups and the seasons in the original language.
// *tmdb.Cache and *tmdb.Client have it.
type EpisodeOrders interface {
	EpisodeGroups(ctx context.Context, id int) ([]tmdb.GroupSummary, error)
	EpisodeGroup(ctx context.Context, gid string) (tmdb.EpisodeGroup, error)
	SeasonIn(ctx context.Context, id, number int, lang string) (tmdb.Season, error)
}

// The note of a failed import of a pack in absolute numbering says what to
// do (message 405 §3); MatchPending and the matching recognize the state by
// a fixed part of it, never by the whole sentence shown, and the notes
// written before (absoluteToMatchBefore, absoluteToConfirmBefore) are still
// recognized: grabs in that state stay in the database across the update.
const (
	// absoluteToMatch ends the note of an import waiting for its matching.
	absoluteToMatch = "apri «Risolvi…» per riconoscere le puntate con TMDB"
	// absoluteToConfirm is the note when the matching is not automatic: it
	// is to be checked and confirmed from «Risolvi…».
	absoluteToConfirm = "le puntate non si riconoscono da sole: apri «Risolvi…» per controllare l'abbinamento con TMDB"
	// The notes before message 405.
	absoluteToMatchBefore   = "numerazione assoluta: abbinamento con TMDB da fare"
	absoluteToConfirmBefore = "numerazione assoluta: abbinamento da confermare con «Abbina con TMDB»"
)

// awaitsMatching reports whether note is the one of an import waiting for
// the matching of its pack (MatchPending makes it).
func awaitsMatching(note string) bool {
	return strings.Contains(note, absoluteToMatch) || strings.Contains(note, absoluteToMatchBefore)
}

// awaitsAny reports whether note is one of the two of a matching not made.
func awaitsAny(note string) bool { return awaitsMatching(note) || awaitsConfirmation(note) }

// awaitsConfirmation reports whether note is the one of an import whose
// matching is to be confirmed by hand.
func awaitsConfirmation(note string) bool {
	return strings.Contains(note, absoluteToConfirm) || strings.Contains(note, absoluteToConfirmBefore)
}

// errAbsoluteToMatch: the files have no episodes in their names and are
// numbered across the seasons; the matching is to be made. The note says
// how they are numbered, from the files.
func errAbsoluteToMatch(files []absolute.File) error {
	lo, hi := 0, 0
	for i, f := range files {
		if i == 0 || f.Number < lo {
			lo = f.Number
		}
		hi = max(hi, f.Number)
	}
	return fmt.Errorf("i file sono numerati %s senza stagione: %s", NumberRange(lo, hi), absoluteToMatch)
}

// NumberRange is lo-hi with the zeros of the files of a pack in absolute
// numbering: "001-100", "01-26".
func NumberRange(lo, hi int) string {
	w := max(2, len(fmt.Sprint(hi)))
	return fmt.Sprintf("%0*d-%0*d", w, lo, w, hi)
}

// EventAbsoluteMatched is the event of a saved matching.
const EventAbsoluteMatched = "absolute_matched"

// absoluteFiles reads the videos of a pack in absolute numbering: every
// video (samples left out) has a number and maybe a title in its name, all with
// the show before it or all without (message 552, 4). The specials beside those
// of a season do not count, as at the import. ok is false when there are fewer
// than two videos or one is not of that kind.
func absoluteFiles(season int, files []library.File, rel func(string) string) ([]absolute.File, bool) {
	videos := library.Videos(library.WithoutSpecials(files, season))
	if len(videos) < 2 {
		return nil, false
	}
	for _, read := range []func(string) (int, string, bool){release.LeadingNumber, release.AbsoluteNumber} {
		out := make([]absolute.File, 0, len(videos))
		seen := map[int]bool{} // the same number for all is the name of a show ("24 - 05 - Titolo")
		for _, v := range videos {
			if n, title, ok := read(path.Base(rel(v.Path))); ok {
				out, seen[n] = append(out, absolute.File{Path: rel(v.Path), Number: n, Title: title}), true
			}
		}
		if len(out) == len(videos) && len(seen) > 1 {
			return out, true
		}
	}
	return nil, false
}

// MatchPlan is the matching of a pack in a plan of FailedMatch.
type MatchPlan struct {
	Files int // the videos of the pack
	Plan  absolute.Plan
	Lacks []SeasonLack // the episodes that the files of a part do not have
	// Unknown are the files that nothing says the episode of (FailedTitles): they
	// are not saved, and stay in the torrent.
	Unknown []string
	// Unnumbered are the videos whose name has no number (FailedTitles): nothing
	// reads them, and they stay in the torrent.
	Unnumbered []string
	// ByName are the seasons of which no episode is known (FailedTitles): not asked
	// yet, their files keep the numbers of their names. Their rows are not saved:
	// the names are read when the season is asked, and its titles are checked then.
	ByName []int
}

// saved are the rows that a confirmation saves.
func (m *MatchPlan) saved() []absolute.Row {
	return slices.DeleteFunc(slices.Clone(m.Plan.Best.Rows), func(r absolute.Row) bool { return slices.Contains(m.ByName, r.Season) })
}

// SeasonLack is what a part does not have of a season.
type SeasonLack struct {
	Season   int
	Episodes []int
}

// lacksOf are the entries of the seasons that no row of a part has.
func lacksOf(p absolute.Plan, seasons absolute.Order) (out []SeasonLack) {
	if !p.Part {
		return nil
	}
	for _, e := range seasons.Entries {
		if slices.ContainsFunc(p.Best.Rows, func(r absolute.Row) bool {
			return r.Season == e.Season && r.First <= e.Episode && e.Episode <= r.Last
		}) {
			continue
		}
		if n := len(out); n == 0 || out[n-1].Season != e.Season {
			out = append(out, SeasonLack{Season: e.Season})
		}
		out[len(out)-1].Episodes = append(out[len(out)-1].Episodes, e.Episode)
	}
	return out
}

// matchKey is the part of the key of a plan of FailedMatch.
func (m *MatchPlan) key() string {
	if m == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, " match=%d %s auto=%t part=%t %q left=%d", m.Files, m.Plan.Best.Order, m.Plan.Auto, m.Plan.Part, m.Plan.Reason, m.Plan.Best.Leftover)
	for _, r := range m.Plan.Best.Rows {
		fmt.Fprintf(&b, " %q:%d:%d-%d:%s", r.File.Path, r.Season, r.First, r.Last, r.Status)
	}
	for _, f := range m.Unknown {
		fmt.Fprintf(&b, " unknown=%q", f)
	}
	for _, f := range m.Unnumbered {
		fmt.Fprintf(&b, " unnumbered=%q", f)
	}
	return b.String()
}

// Confirmable reports whether the matching can be saved: every file has its
// episodes.
func (m *MatchPlan) Confirmable() bool {
	return m != nil && len(m.Plan.Best.Rows) > 0 &&
		!slices.ContainsFunc(m.Plan.Best.Rows, func(r absolute.Row) bool { return r.Status == absolute.Missing })
}

// matchFiles reads the videos of the torrent of plan.Grab as a pack in
// absolute numbering, without TMDB and without a lock. problem says why the
// pack cannot be matched; err is an error of the downloader.
func (s *Service) matchFiles(ctx context.Context, g store.Grab) (files []absolute.File, problem string, err error) {
	if s.Library == nil {
		return nil, "MOVIES_DIR e TV_DIR non sono impostate", nil
	}
	t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
	if err != nil {
		if errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
			return nil, "il torrent non è più fra i download", nil
		}
		return nil, "", fmt.Errorf("read the torrent of the grab %d: %w", g.ID, err)
	}
	qfiles, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		return nil, "", fmt.Errorf("leggere i file del torrent: %w", err)
	}
	var lf []library.File
	for _, f := range qfiles {
		if f.Wanted {
			lf = append(lf, library.File{Path: f.Name, Size: f.Size})
		}
	}
	files, ok := absoluteFiles(g.Season, lf, func(p string) string { return p })
	if !ok {
		return nil, "i file del torrent non sono numerati di seguito per tutte le stagioni (numerazione assoluta)", nil
	}
	seen := map[int]bool{}
	for _, f := range files {
		if seen[f.Number] {
			return nil, fmt.Sprintf("due file hanno lo stesso numero (%d)", f.Number), nil
		}
		seen[f.Number] = true
	}
	return files, "", nil
}

// planFailedMatch reads the files of the torrent and the orders of TMDB and
// matches them. It takes no lock: TMDB is read here. What stops it is said
// in Problem.
func (s *Service) planFailedMatch(ctx context.Context, plan *FailedPlan) error {
	files, problem, err := s.matchFiles(ctx, plan.Grab)
	if err != nil {
		return err
	}
	if problem != "" {
		plan.Problem = problem
		return nil
	}
	said, err := s.saidOf(ctx, plan.Grab)
	if err != nil {
		return err
	}
	var p absolute.Plan
	var regular absolute.Order
	for i, seasons := range seasonsToMatch(plan.Request, plan.Grab) {
		orders, err := s.episodeOrders(ctx, plan.Request, seasons)
		if err != nil {
			return err
		}
		if orders == nil {
			plan.Problem = "TMDB non è configurato per leggere i gruppi di puntate"
			return nil
		}
		q := absolute.Match(files, orders)
		if byNumber, ok := absolute.ByNumber(files, orders[0], said); ok && !q.Auto {
			q = byNumber
		}
		fits := (q.Auto || q.Best.Fits) && len(misplaced(q.Best.Rows)) == 0
		if i == 0 || fits || !(&MatchPlan{Plan: p}).Confirmable() {
			p, regular = q, orders[0]
		}
		if fits {
			break // when it is not automatic, it is to be confirmed
		}
	}
	if odd := misplaced(p.Best.Rows); len(odd) > 0 {
		const why = "alcuni file stanno nella cartella di un'altra stagione, o degli extra"
		if slices.ContainsFunc(odd, func(r absolute.Row) bool { return r.Status != absolute.OK }) {
			plan.Problem = why
			return nil
		}
		p.Auto, p.Reason = false, why
	}
	if ok, bad := absolute.Numbers(files); !ok && !p.Auto {
		// Some of the episodes only, and their titles do not say which: the
		// position of a file says nothing of it.
		plan.Problem = fmt.Sprintf("i file non sono numerati da 1 a %d senza buchi né doppi (il numero %d), e i titoli non dicono tutte le puntate", len(files), bad)
		return nil
	}
	asked, err := s.Store.Items(ctx, plan.Request.ID)
	if err != nil {
		return err
	}
	// What is not in the request is not searched: the page does not say it is.
	lacks := slices.DeleteFunc(lacksOf(p, regular), func(l SeasonLack) bool {
		return !slices.ContainsFunc(asked, func(it store.Item) bool { return it.Season == l.Season })
	})
	plan.Match = &MatchPlan{Files: len(files), Plan: p, Lacks: lacks}
	if !plan.Match.Confirmable() {
		plan.Problem = plan.Match.Plan.Reason
	}
	return nil
}

// misplaced are the rows whose folder says that the file is something else: an
// episode of another season, in a torrent with the folders of more than one
// ("Stagione 1/02.mkv", "Stagione 2/01.mkv": the numbers begin again), or an
// extra beside the others.
func misplaced(rows []absolute.Row) (out []absolute.Row) {
	seasons, extras := map[int]bool{}, 0
	for _, r := range rows {
		if n := library.FolderSeason(r.File.Path); n > 0 {
			seasons[n] = true
		}
		if library.InExtras(r.File.Path) {
			extras++
		}
	}
	for _, r := range rows {
		n := library.FolderSeason(r.File.Path)
		if r.Status == absolute.Missing {
			continue // it is given to nothing
		}
		if len(seasons) > 1 && n > 0 && n != r.Season || extras < len(rows) && library.InExtras(r.File.Path) {
			out = append(out, r)
		}
	}
	return out
}

// saidOf is what is known of the release of g besides its files.
func (s *Service) saidOf(ctx context.Context, g store.Grab) (absolute.Said, error) {
	info := release.Parse(g.Title)
	said := absolute.Said{Episodes: info.Episodes, First: slices.Contains([]string{"parte 1", "in corso", "incompleta"}, info.Part)}
	if n, of := 0, 0; len(said.Episodes) == 0 {
		// "6 di 10": the first six, and no other number of them.
		if _, err := fmt.Sscanf(info.Part, "%d di %d", &n, &of); err == nil {
			for e := 1; e <= n; e++ {
				said.Episodes = append(said.Episodes, e)
			}
		}
	}
	eps, err := s.Store.Episodes(ctx, g.RequestID)
	for _, e := range eps {
		if e.Season == g.Season && e.Episode > 0 && !e.AirDate.IsZero() && !e.AirDate.After(s.now()) {
			said.Aired++
		}
	}
	return said, err
}

// seasonsToMatch are the seasons the files of g may be of, to be tried in this
// order; nil is every regular one of the show. The name of the release says
// them, not the title of the grab, where a choice by hand puts the season it is
// for (adoptTitle). When it says none, or not the one it was chosen for, they
// are that season, then the whole show.
func seasonsToMatch(req store.Request, g store.Grab) [][]int {
	info := release.Parse(givenName(req, g))
	seasons := info.Seasons
	if len(seasons) == 0 && info.Season > 0 {
		seasons = []int{info.Season}
	}
	if g.Season <= 0 || slices.Contains(seasons, g.Season) {
		return [][]int{seasons}
	}
	return [][]int{{g.Season}, nil}
}

// episodeOrders reads from TMDB the orders of the episodes of the seasons (nil:
// every regular one of the show): the regular one ("Stagioni") and every episode
// group, with the Italian titles and the ones in the original language. nil when
// TMDB cannot read the groups.
func (s *Service) episodeOrders(ctx context.Context, req store.Request, seasons []int) ([]absolute.Order, error) {
	eo, ok := s.TMDB.(EpisodeOrders)
	if s.TMDB == nil || !ok {
		return nil, nil
	}
	show, err := s.TMDB.Show(ctx, req.TMDBID)
	if err != nil {
		return nil, fmt.Errorf("leggere la serie da TMDB: %w", err)
	}
	if len(seasons) == 0 {
		for _, ss := range show.Seasons {
			if ss.Number > 0 {
				seasons = append(seasons, ss.Number)
			}
		}
	}
	titles := map[[2]int][]string{}
	regular := absolute.Order{Name: "Stagioni"}
	lang := show.OriginalLanguage
	for _, n := range seasons {
		it, err := s.TMDB.Season(ctx, req.TMDBID, n)
		if err != nil {
			return nil, fmt.Errorf("leggere la stagione %d da TMDB: %w", n, err)
		}
		orig := map[int]string{}
		if lang != "" && lang != "it" {
			o, err := eo.SeasonIn(ctx, req.TMDBID, n, lang)
			if err != nil {
				return nil, fmt.Errorf("leggere la stagione %d da TMDB (%s): %w", n, lang, err)
			}
			for _, e := range o.Episodes {
				orig[e.Number] = e.Name
			}
		}
		for _, e := range it.Episodes {
			ts := []string{e.Name, orig[e.Number]}
			titles[[2]int{n, e.Number}] = ts
			regular.Entries = append(regular.Entries, absolute.Entry{Season: n, Episode: e.Number, Titles: ts})
		}
	}
	orders := []absolute.Order{regular}
	groups, err := eo.EpisodeGroups(ctx, req.TMDBID)
	if err != nil && !errors.Is(err, tmdb.ErrNotFound) {
		return nil, fmt.Errorf("leggere i gruppi di puntate da TMDB: %w", err)
	}
	for _, gs := range groups {
		eg, err := eo.EpisodeGroup(ctx, gs.ID)
		if err != nil {
			return nil, fmt.Errorf("leggere il gruppo di puntate «%s» da TMDB: %w", gs.Name, err)
		}
		o := absolute.Order{Name: eg.Name}
		for _, e := range eg.Episodes {
			if !slices.Contains(seasons, e.Season) {
				continue
			}
			ts, ok := titles[[2]int{e.Season, e.Number}]
			if !ok {
				ts = []string{e.Name}
			}
			o.Entries = append(o.Entries, absolute.Entry{Season: e.Season, Episode: e.Number, Titles: ts})
		}
		if len(o.Entries) > 0 {
			orders = append(orders, o)
		}
	}
	return orders, nil
}

// doFailedMatch saves a confirmed matching. The plan is made again first,
// with no lock (TMDB is read), and must be the confirmed one; then, under
// the lock of the request, the grab must still be the failed import of the
// same torrent. The matching is saved and the import put back in the queue
// in one transaction.
func (s *Service) doFailedMatch(ctx context.Context, confirmed FailedPlan, how string) (FailedResult, error) {
	requestID := confirmed.Request.ID
	plan, err := s.PlanFailed(ctx, requestID, confirmed.Grab.ID, FailedMatch)
	if errors.Is(err, ErrNotFailed) {
		return FailedResult{}, ErrFailedChanged
	}
	if err != nil {
		return FailedResult{}, err
	}
	if plan.Key() != confirmed.Key() {
		return FailedResult{}, ErrFailedChanged
	}
	if plan.Problem != "" || !plan.Match.Confirmable() {
		return FailedResult{}, fmt.Errorf("%w: %s", ErrFailedAction, plan.Problem)
	}
	unlock, err := s.Store.RequestLocks().Lock(ctx, requestID)
	if err != nil {
		return FailedResult{}, err
	}
	defer unlock()
	g, err := s.Store.Grab(ctx, plan.Grab.ID)
	if errors.Is(err, store.ErrNotFound) {
		return FailedResult{}, ErrFailedChanged
	}
	if err != nil {
		return FailedResult{}, err
	}
	if g.State != store.GrabImportFailed || g.InfoHash != plan.Grab.InfoHash || g.RequestID != requestID {
		return FailedResult{}, ErrFailedChanged
	}
	if has, err := s.Store.HasSwapForGrab(ctx, g.ID); err != nil {
		return FailedResult{}, err
	} else if has {
		return FailedResult{}, ErrFailedSwap
	}
	g, err = s.confirmMatch(ctx, g, how, plan.Match, awaitsAny, nil)
	if err != nil {
		return FailedResult{}, err
	}
	return FailedResult{Grab: g, Lines: []string{matchMessage(how, plan.Match), importQueuedLine}}, nil
}

// importQueuedLine is what is said of an import put back in the queue.
const importQueuedLine = "import rimesso in coda: si fa fra pochi secondi, l'esito è nella pagina della richiesta"

// confirmMatch saves the matching of the failed import g and puts it back in the
// queue; also is done in the same transaction. One that was to take the place of
// what is in the library goes on only as it was confirmed (retrySwap), or both
// would stay there. The caller holds the lock of the request.
func (s *Service) confirmMatch(ctx context.Context, g store.Grab, how string, m *MatchPlan, waits func(note string) bool, also func(tx *store.Store, g *store.Grab) error) (store.Grab, error) {
	saved, err := s.Store.Replacements(ctx, g.ID)
	if err != nil {
		return g, err
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if len(saved) == 0 {
			g.State, g.Note = store.GrabCompleted, "import da riprovare"
			if err := tx.UpdateGrab(ctx, g); err != nil {
				return err
			}
		}
		if also != nil {
			if err := also(tx, &g); err != nil {
				return err
			}
		}
		return saveMatchIn(ctx, tx, g.RequestID, g.InfoHash, g.ID, g.Title, how, m, waits)
	})
	if err != nil {
		return g, err
	}
	if len(saved) > 0 {
		ok, err := s.retrySwap(ctx, g, saved)
		if err != nil {
			return g, err
		}
		if !ok {
			return g, ErrReplacementChanged
		}
	}
	s.Wake()
	return byIDAfter(ctx, s, g), nil
}

// matchMessage is the line of a saved matching.
func matchMessage(how string, m *MatchPlan) string {
	return fmt.Sprintf("abbinamento con TMDB salvato (%s, %s): %d file", map[string]string{store.MapAuto: "automatico", store.MapConfirmed: "confermato"}[how], m.Plan.Best.Order, len(m.saved()))
}

// saveMatchIn saves the matching of the pack of hash in tx, puts back in
// the queue the failed imports of the pack waiting for it (a grab each
// season, deviation 13) and records the event, on grabID.
func saveMatchIn(ctx context.Context, tx *store.Store, requestID int64, hash string, grabID int64, title, how string, m *MatchPlan, waits func(note string) bool) error {
	rows := make([]store.MapRow, 0, len(m.Plan.Best.Rows))
	for _, r := range m.saved() {
		rows = append(rows, store.MapRow{Path: r.File.Path, Season: r.Season, First: r.First, Last: r.Last})
	}
	if err := tx.SetAbsoluteMap(ctx, requestID, hash, how, rows); err != nil {
		return err
	}
	grabs, err := tx.Grabs(ctx, requestID)
	if err != nil {
		return err
	}
	for _, o := range grabs {
		if o.InfoHash != hash || o.State != store.GrabImportFailed || !waits(o.Note) {
			continue
		}
		if saved, err := tx.Replacements(ctx, o.ID); err != nil {
			return err
		} else if len(saved) > 0 {
			continue // it goes on as it was confirmed only, from «Risolvi…»
		}
		o.State, o.Note = store.GrabCompleted, "import da riprovare"
		if err := tx.UpdateGrab(ctx, o); err != nil {
			return err
		}
	}
	return tx.AddEvent(ctx, store.Event{RequestID: requestID, GrabID: grabID, Kind: EventAbsoluteMatched, Message: matchMessage(how, m) + ": " + title})
}

// MatchPending makes the matching of the packs in absolute numbering whose
// import is waiting for it (absoluteToMatch): applied when automatic, to be
// confirmed otherwise. It is a step of the rounds of the scheduler and takes
// no lock while it reads TMDB. A request that fails is told in the log and
// tried again at the next round.
func (s *Service) MatchPending(ctx context.Context) {
	reqs, err := s.Store.Requests(ctx)
	if err != nil {
		s.log().Warn("packs in absolute numbering not matched", "err", err)
		return
	}
	for _, req := range reqs {
		if req.Kind != string(tmdb.KindShow) {
			continue
		}
		grabs, err := s.Store.Grabs(ctx, req.ID)
		if err != nil {
			s.log().Warn("packs in absolute numbering not matched", "request", req.ID, "err", err)
			continue
		}
		for _, g := range grabs {
			match := func() error { return s.matchOne(ctx, req.ID, g.ID) }
			if g.State != store.GrabImportFailed || !awaitsMatching(g.Note) {
				match = func() error { return s.matchComing(ctx, req, g) }
			}
			if err := match(); err != nil {
				s.log().Warn("pack in absolute numbering not matched", "request", req.ID, "grab", g.ID, "err", err)
			}
		}
	}
}

// matchOne applies the plan of one grab when automatic, or says in its note
// why it is to be confirmed.
func (s *Service) matchOne(ctx context.Context, requestID, grabID int64) error {
	plan, err := s.PlanFailed(ctx, requestID, grabID, FailedMatch)
	if errors.Is(err, ErrNotFailed) || errors.Is(err, ErrFailedSwap) {
		return nil
	}
	if err != nil {
		return err
	}
	var outside []int
	if plan.Problem == "" && plan.Match != nil && plan.Match.Plan.Auto {
		items, err := s.Store.Items(ctx, requestID)
		if err != nil {
			return err
		}
		outside = outsideOf(matchSeasons(plan.Match), items)
	}
	if plan.Problem == "" && plan.Match != nil && plan.Match.Plan.Auto && len(outside) == 0 {
		_, err := s.doFailedMatch(ctx, plan, store.MapAuto)
		if errors.Is(err, ErrFailedChanged) {
			return nil // the next round sees what changed
		}
		return err
	}
	why := plan.Problem
	if why == "" && plan.Match != nil {
		why = plan.Match.Plan.Reason
	}
	unlock, err := s.Store.RequestLocks().Lock(ctx, requestID)
	if err != nil {
		return err
	}
	defer unlock()
	g, err := s.Store.Grab(ctx, grabID)
	if err != nil || g.State != store.GrabImportFailed || !awaitsMatching(g.Note) {
		return err
	}
	g.Note = "import non riuscito: " + absoluteToConfirm
	if why != "" {
		g.Note += " (" + why + ")"
	}
	if len(outside) > 0 {
		// Automatic, with seasons the request has not: «Risolvi…» says
		// whether to take them (K4a).
		g.Note = outsideNote(g.Season, outside)
	}
	return s.Store.UpdateGrab(ctx, g)
}

// matchComing matches g, a download of one season on its way, as soon as its
// files are known (message 554, 3): its matching is saved when it is automatic,
// and then it counts for the episodes it has (inside.go). When it is not, one
// taken by itself is as one whose names say nothing (magnetlook.go): it leaves
// the place to what is found without it. One chosen by hand stays, and asks when
// it is complete. An automatic replacement that was complete before waits for it
// (undoAtImport).
func (s *Service) matchComing(ctx context.Context, req store.Request, g store.Grab) error {
	coming := func(g store.Grab) bool {
		return (g.State == store.GrabDownloading || g.State == store.GrabStalled || waitsForMatch(g)) && len(g.Gives) == 0
	}
	if _, ok := s.TMDB.(EpisodeOrders); !ok || s.Library == nil || !coming(g) || !onlyItsFiles(g) || s.notMatched(g.ReleaseID, g.InfoHash, nil) {
		return nil
	}
	t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
	if errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read the torrent: %w", err)
	}
	files, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		return fmt.Errorf("read the files of the torrent: %w", err)
	}
	if len(files) == 0 || t.Progress >= 1 && !waitsForMatch(g) {
		return nil
	}
	if _, _, err := s.readItems(ctx, req, g, t.SavePath, files, false); err == nil || !awaitsMatching(err.Error()) {
		return nil
	}
	plan := FailedPlan{Request: req, Grab: g}
	if err := s.planFailedMatch(ctx, &plan); err != nil {
		return err
	}
	unlock, err := s.Store.RequestLocks().Lock(ctx, req.ID)
	if err != nil {
		return err
	}
	defer unlock()
	now, err := s.Store.Grab(ctx, g.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!coming(now) || now.InfoHash != g.InfoHash) {
		return nil
	} else if err != nil {
		return err
	}
	if plan.Problem == "" && plan.Match != nil && plan.Match.Plan.Auto {
		err = s.Store.Tx(ctx, func(tx *store.Store) error {
			return saveMatchIn(ctx, tx, req.ID, g.InfoHash, g.ID, g.Title, store.MapAuto, plan.Match, awaitsAny)
		})
		if err != nil {
			return err
		}
	} else {
		s.notMatched(g.ReleaseID, g.InfoHash, files)
	}
	s.lookAgainInside(g.ID)
	s.Wake()
	return nil
}

// matchSeasons are the seasons the rows of a matching put episodes in.
func matchSeasons(m *MatchPlan) []int {
	var out []int
	for _, r := range m.Plan.Best.Rows {
		if !slices.Contains(out, r.Season) {
			out = append(out, r.Season)
		}
	}
	slices.Sort(out)
	return out
}

// The clients the app gives the service read the groups too.
var (
	_ EpisodeOrders = (*tmdb.Client)(nil)
	_ EpisodeOrders = (*tmdb.Cache)(nil)
)
