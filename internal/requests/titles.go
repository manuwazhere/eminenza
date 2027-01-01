package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The number and the title of two different episodes (message 556, 3). A file
// "S01E02 - Le nozze" whose title is the one TMDB gives to S01E06 comes from a
// release in another order, and by its number it would be taken for an episode
// it is not. The titles are those saved with the episodes: the check waits for
// nothing, and finds nothing where they are not known.
//
//   - A release of an episode whose name says so is left out by the search
//     (search.CodeOtherEpisodeTitle); chosen by hand it is taken.
//   - A pack whose files say so is as one whose names say nothing
//     (namesUnread): the next is tried, and it is the last choice.
//   - Once downloaded, the import stops and asks: «Risolvi…» imports by the
//     titles or by the numbers, and saves which file is which episode, so
//     that it is not asked again.

// titlesMark is the fixed part of the note of such an import; the grabs in that
// state are recognized by it.
const titlesMark = "apri «Risolvi…» per scegliere se vale il numero o il titolo"

// TitlesApart reports whether note is the one of an import stopped because the
// numbers and the titles of its files are of different episodes.
func TitlesApart(note string) bool { return strings.Contains(note, titlesMark) }

// titlesError is the stop of an import for the files of out.
type titlesError struct{ out []absolute.Contrast }

func (e *titlesError) Error() string {
	c := e.out[0]
	if len(e.out) == 1 {
		return fmt.Sprintf("il numero è della %s, ma il titolo è quello della %s: %s", numberLabel(c), c.Label(), titlesMark)
	}
	return fmt.Sprintf("in %d file il numero e il titolo sono di due puntate diverse (la %s ha il titolo della %s): %s", len(e.out), numberLabel(c), c.Label(), titlesMark)
}

// before is what the plan of a choice by hand says of it.
func (e *titlesError) before() string {
	c := e.out[0]
	text := fmt.Sprintf("la %s ha il titolo della %s", numberLabel(c), c.Label())
	if n := len(e.out) - 1; n > 0 {
		text += fmt.Sprintf(", e %s", plural(n, "un altro file fa lo stesso", fmt.Sprintf("altri %d file fanno lo stesso", n)))
	}
	return "nei file il numero e il titolo sono di puntate diverse (" + text + "): a download finito ti si chiede quale vale"
}

// numberLabel is the episode the number of a file says.
func numberLabel(c absolute.Contrast) string {
	return absolute.Contrast{Season: c.File.Season, First: c.File.Episodes[0], Last: c.File.Episodes[len(c.File.Episodes)-1]}.Label()
}

// isTitles reports whether err is the stop for the titles.
func isTitles(err error) (e *titlesError, ok bool) {
	ok = errors.As(err, &e)
	return e, ok
}

// titledEntries are the saved episodes with their titles. One whose original
// title is not read yet has none: with the Italian one only, a title of another
// language would look like the one of another episode.
func titledEntries(eps []store.Episode) (out []absolute.Entry) {
	for _, e := range eps {
		if e.Episode <= 0 {
			continue
		}
		en := absolute.Entry{Season: e.Season, Episode: e.Episode}
		if e.TitlesRead {
			en.Titles = []string{e.Title, e.Original}
		}
		out = append(out, en)
	}
	return out
}

// showNames are the names of the show of a request, which are no title.
func showNames(req store.Request) []string { return []string{req.Title, req.OriginalTitle} }

// titledFiles are the videos of the season of g whose name says an episode, with
// its title; items is what the import would do of them. With one video only the
// name of the release may say both. Where the episode is not the one of the name,
// a person said it: that file is left out.
func titledFiles(req store.Request, g store.Grab, files []library.File, items []library.Item) (out []absolute.Titled) {
	videos := library.SeasonVideos(g.Season, files)
	for _, v := range videos {
		i := slices.IndexFunc(items, func(it library.Item) bool { return it.Source == v.Path })
		eps, title := v.Episodes, release.EpisodeTitle(filepath.Base(v.Path))
		if title == "" && len(videos) == 1 {
			name := givenName(req, g)
			if info := release.Parse(name); info.Season == g.Season {
				eps, title = info.Episodes, release.EpisodeTitle(name)
			}
		}
		if len(v.Episodes) == 0 && title == "" && i >= 0 && len(items[i].Episodes) == 1 {
			eps, title = numberTitle(filepath.Base(v.Path), g.Season, items[i].Episodes[0])
		}
		if i >= 0 && !slices.ContainsFunc(eps, func(e int) bool { return slices.Contains(items[i].Episodes, e) }) {
			continue
		}
		if len(eps) > 0 {
			out = append(out, absolute.Titled{Path: v.Path, Season: g.Season, Episodes: eps, Title: title})
		}
	}
	slices.SortFunc(out, func(a, b absolute.Titled) int { // the note names the first
		return cmp.Or(slices.Compare(a.Episodes, b.Episodes), cmp.Compare(a.Path, b.Path))
	})
	return out
}

// numberTitle reads the title after a number that says no season ("Serie 003 -
// Titolo", "103 - Titolo"), when the number is that of the episode.
func numberTitle(name string, season, episode int) (eps []int, title string) {
	for _, read := range []func(string) (int, string, bool){release.LeadingNumber, release.AbsoluteNumber} {
		if n, t, ok := read(name); ok && (n == episode || n == 100*season+episode) {
			return []int{episode}, release.EpisodeTitle("S01E01 - " + t) // without what follows it
		}
	}
	return nil, ""
}

// checkTitles is why the import of g is not to be trusted: the numbers and the
// titles of its files are of different episodes.
func (s *Service) checkTitles(ctx context.Context, req store.Request, g store.Grab, files []library.File, items []library.Item) error {
	eps, err := s.Store.Episodes(ctx, req.ID)
	if err != nil {
		return err
	}
	titled, known := titledFiles(req, g, files, items), titledEntries(eps)
	out, stop := absolute.Against(titled, known, showNames(req)...)
	if !stop {
		return nil
	}
	if chosenFromPack(req, g) && slices.ContainsFunc(titled, func(f absolute.Titled) bool {
		return slices.ContainsFunc(items, func(it library.Item) bool { return it.Source == f.Path }) && absolute.HasItsTitle(f, titled, known, showNames(req)...)
	}) {
		return nil // the only file it gives is the right one, whatever the others are
	}
	if chosenFromRange(req, g) {
		// Only what this download gives counts, and who says to be the episode it
		// is for: «Risolvi…» reads these files, and asks of no other.
		out = slices.DeleteFunc(out, func(c absolute.Contrast) bool {
			return !slices.ContainsFunc(items, func(it library.Item) bool { return it.Source == c.File.Path }) &&
				!(c.Season == g.Season && slices.ContainsFunc(titled, func(f absolute.Titled) bool {
					return !absolute.HasItsTitle(f, titled, known, showNames(req)...) && slices.ContainsFunc(items, func(it library.Item) bool {
						return it.Source == f.Path && slices.ContainsFunc(it.Episodes, func(e int) bool { return c.First <= e && e <= c.Last })
					})
				}))
		})
		if len(out) == 0 {
			return nil
		}
	}
	return &titlesError{out}
}

// ReadTitles reads the titles of the episodes of a saved season from TMDB,
// Italian and in the original language of the show (lang), and saves them.
func ReadTitles(ctx context.Context, st *store.Store, md Metadata, req store.Request, season int, lang string) error {
	it, err := md.Season(ctx, req.TMDBID, season)
	if err != nil {
		return fmt.Errorf("season %d: %w", season, err)
	}
	titles, err := titlesByEpisode(ctx, md, req.TMDBID, season, it, lang)
	if err != nil {
		return err
	}
	return st.SetTitles(ctx, req.ID, season, titles)
}

// titlesByEpisode are the titles of the season it, Italian and in the original
// language, by episode.
func titlesByEpisode(ctx context.Context, md Metadata, tmdbID, season int, it tmdb.Season, lang string) (map[int][2]string, error) {
	titles := map[int][2]string{}
	for _, e := range it.Episodes {
		titles[e.Number] = [2]string{e.Name, ""}
	}
	if lang == "" || lang == "it" {
		return titles, nil
	}
	eo, ok := md.(EpisodeOrders)
	if !ok {
		return nil, errors.New("the titles in the original language cannot be read")
	}
	orig, err := eo.SeasonIn(ctx, tmdbID, season, lang)
	if err != nil {
		return nil, fmt.Errorf("season %d (%s): %w", season, lang, err)
	}
	for _, e := range orig.Episodes {
		titles[e.Number] = [2]string{titles[e.Number][0], e.Name}
	}
	return titles, nil
}

// readTitles reads the titles of the season about to be searched when the rounds
// have not yet (a request just made): the search tells the releases by them. One
// that cannot be read is left to the rounds, and the search goes on; the error
// is only that of a run that is over (leavesItem). A season with no episode saved
// is saved first: there is nowhere to keep its titles (SCHEDULER=false, or a
// reading that failed in the round).
func (r *run) readTitles(ctx context.Context, sd tmdb.Season, season int) error {
	if _, ok := r.TMDB.(EpisodeOrders); !ok || r.dry {
		return nil
	}
	eps, err := r.Store.Episodes(ctx, r.req.ID)
	if err == nil && len(sd.Episodes) > 0 && !slices.ContainsFunc(eps, func(e store.Episode) bool { return e.Season == season }) {
		saved := seasonEpisodes(r.req.ID, season, sd)
		if err = r.Store.ReplaceSeason(ctx, r.req.ID, season, sd.AirDate, saved, r.now()); err == nil {
			eps = append(eps, saved...)
		}
	}
	if err == nil && !slices.ContainsFunc(eps, func(e store.Episode) bool { return e.Season == season && !e.TitlesRead }) {
		return nil
	}
	var titles map[int][2]string
	if err == nil {
		id, lang := r.req.TMDBID, r.show.OriginalLanguage
		titles, err = readTMDB(ctx, r, func(ctx context.Context) (map[int][2]string, error) {
			return titlesByEpisode(ctx, r.TMDB, id, season, sd, lang)
		})
	}
	if leavesItem(err) {
		return err
	}
	if err == nil {
		err = r.Store.SetTitles(ctx, r.req.ID, season, titles)
	}
	if err != nil {
		r.log().Warn("titles of the episodes not read: the search goes on without", "request", r.req.ID, "season", season, "err", err)
	}
	return nil
}

// otherTitleNote tells, of a search that found nothing to take, the release left
// out because it has the title of another episode.
func otherTitleNote(l lookup) string {
	for _, u := range l.rep.Unmatched {
		if u.Code == search.CodeOtherEpisodeTitle {
			return "; una release ha il numero di questa puntata, ma " + u.Reason + ": puoi sceglierla a mano"
		}
	}
	return ""
}

// planFailedTitles is the plan of «Importa secondo i titoli» (byTitle) and
// «Importa secondo i numeri»: which episode each file of the torrent is, for
// every season of it, since the matching is saved for the torrent. The files
// whose number and title are not of the same episode are the Mismatch rows.
func (s *Service) planFailedTitles(ctx context.Context, plan *FailedPlan, byTitle bool) error {
	req, g := plan.Request, plan.Grab
	if !TitlesApart(g.Note) {
		return ErrFailedAction
	}
	if s.Library == nil {
		plan.Problem = "MOVIES_DIR e TV_DIR non sono impostate"
		return nil
	}
	t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
	if errors.Is(err, download.ErrNoTorrent) || errors.Is(err, download.ErrNotOurs) {
		plan.Problem = "il torrent non è più fra i download"
		return nil
	} else if err != nil {
		return fmt.Errorf("read the torrent of the grab %d: %w", g.ID, err)
	}
	qfiles, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		return fmt.Errorf("leggere i file del torrent: %w", err)
	}
	files, err := libraryFiles(t.SavePath, qfiles, true)
	if err != nil {
		return err
	}
	eps, err := s.Store.Episodes(ctx, req.ID)
	if err != nil {
		return err
	}
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return err
	}
	// Of a range the episode it was chosen for may be a file with another number:
	// all are read, unless they do not give it.
	wide := false
	var rows []absolute.Row
	var unknown []string
	var problem string
	if chosenFromRange(req, g) {
		rows, unknown, problem, err = s.titleRows(ctx, req, g, grabs, eps, t.SavePath, files, byTitle, true)
		if err != nil {
			return err
		}
		wide = problem == "" && givesAll(rows, g)
	}
	if !wide {
		rows, unknown, problem, err = s.titleRows(ctx, req, g, grabs, eps, t.SavePath, files, byTitle, wide)
		if err != nil {
			return err
		}
	}
	order := "secondo i numeri"
	if byTitle {
		order = "secondo i titoli"
	}
	var byName []int
	if byTitle {
		for _, r := range rows {
			if !knowsSeason(eps, r.Season) && !slices.Contains(byName, r.Season) {
				byName = append(byName, r.Season)
			}
		}
	}
	left := s.unnumbered(req, g, eps, t.SavePath, files, rows, unknown)
	plan.Match = &MatchPlan{Files: len(rows), Unknown: unknown, Unnumbered: left, ByName: byName, Plan: absolute.Plan{Best: absolute.Result{Order: order, Rows: rows}}}
	switch {
	case problem != "":
		plan.Problem = problem
	case !slices.ContainsFunc(rows, func(r absolute.Row) bool { return r.Status == absolute.Mismatch }):
		plan.Problem = "ora i numeri e i titoli vanno d'accordo: scegli «Riprova l'import»"
		plan.Cause = CauseAgree
	default:
		plan.Problem, plan.Cause, err = s.titlesFit(ctx, req, g, grabs, rows)
	}
	return err
}

// unnumbered are the videos of the season of g that are in neither rows nor unknown
// because their name says no episode: only for the text of the plan.
func (s *Service) unnumbered(req store.Request, g store.Grab, eps []store.Episode, savePath string, files []library.File, rows []absolute.Row, unknown []string) (out []string) {
	m := library.Media{Title: req.Title, Year: req.Year, TMDBID: req.TMDBID, Quality: g.Quality, Season: g.Season}
	for _, e := range eps {
		if e.Season == g.Season && e.Episode > 0 {
			m.Known = append(m.Known, e.Episode)
		}
	}
	_, unread, err := s.Library.ReadEpisodes(m, nil, files)
	if err != nil {
		s.log().Warn("videos with no number not read: the plan does not name them", "request", req.ID, "grab", g.ID, "err", err)
		return nil
	}
	for _, f := range unread {
		p, err := filepath.Rel(savePath, f.Path)
		if err != nil {
			continue
		}
		p = filepath.ToSlash(p)
		if !slices.Contains(unknown, p) && !slices.ContainsFunc(rows, func(r absolute.Row) bool { return r.File.Path == p }) {
			out = append(out, p)
		}
	}
	return out
}

// knowsSeason reports whether eps has an episode of the season.
func knowsSeason(eps []store.Episode, season int) bool {
	return slices.ContainsFunc(eps, func(e store.Episode) bool { return e.Season == season && e.Episode > 0 })
}

// titleRows are the files of the torrent of g with their episodes, by season: by
// title, those that go to the one of their title are Mismatch, and those without
// a title that go where the others leave them a place NoTitle, or that keep a number their
// title does not say Unsaid; unknown are the
// files nothing says the episode of. By number, Mismatch are those whose title is
// of another one; by title too the files of a season of which no episode is known
// keep their number, for no title can say it. With wide all the files are read, of a download of an episode
// too. problem says why they cannot be told.
func (s *Service) titleRows(ctx context.Context, req store.Request, g store.Grab, grabs []store.Grab, eps []store.Episode, savePath string, files []library.File, byTitle, wide bool) (rows []absolute.Row, unknown []string, problem string, err error) {
	seasons := []int{g.Season}
	own := map[int]store.Grab{g.Season: g}
	if g.Episode == 0 {
		for _, o := range grabs {
			if o.ID != g.ID && o.State != store.GrabReplaced && grabHas(o, g.IDs()...) {
				own[o.Season] = o
				seasons = append(seasons, o.Season)
			}
		}
		for _, v := range library.Videos(files) {
			if info := release.Parse(filepath.Base(v.Path)); len(info.Episodes) > 0 && info.Season > 0 {
				seasons = append(seasons, info.Season)
			}
		}
		slices.Sort(seasons)
		seasons = slices.Compact(seasons)
	}
	known, show := titledEntries(eps), showNames(req)
	whose := map[[2]int]string{}
	rel := func(p string) (string, error) {
		r, err := filepath.Rel(savePath, p)
		if err != nil {
			return "", fmt.Errorf("path of %q in the torrent: %w", p, err)
		}
		return filepath.ToSlash(r), nil
	}
	for _, n := range seasons {
		o, asked := own[n]
		if !asked {
			o = store.Grab{RequestID: g.RequestID, Season: n, Title: g.Title, InfoHash: g.InfoHash}
		}
		items, err := s.numbered(ctx, req, o, files, byTitle, wide)
		var names *library.FilesError
		if errors.As(err, &names) {
			if asked {
				return nil, nil, importErrorText(err), nil
			}
			continue
		} else if err != nil {
			return nil, nil, "", err
		}
		if byTitle && !asked && !knowsSeason(eps, n) && slices.ContainsFunc(items, func(it library.Item) bool {
			return it.Episodes[len(it.Episodes)-1]-it.Episodes[0]+1 != len(it.Episodes)
		}) {
			continue // not of this choice: read when the season is asked
		}
		var placed []absolute.Placed
		titled := titledFiles(req, o, files, items)
		if byTitle && knowsSeason(eps, n) {
			placed = absolute.ByTitles(titlesOfItems(n, items, titled), known, show...)
		} else {
			against, _ := absolute.Against(titled, known, show...)
			for _, f := range titlesOfItems(n, items, titled) {
				p := absolute.Placed{File: f, Season: n, First: f.Episodes[0], Last: f.Episodes[len(f.Episodes)-1]}
				if slices.ContainsFunc(against, func(c absolute.Contrast) bool { return c.File.Path == f.Path }) {
					p.How = absolute.ItsTitle // which is denied here
				}
				placed = append(placed, p)
			}
		}
		for _, p := range placed {
			path, err := rel(p.File.Path)
			if err != nil {
				return nil, nil, "", err
			}
			if p.How == absolute.Nowhere {
				unknown = append(unknown, path)
				continue
			}
			if (p.How == absolute.ItsNumber || p.How == absolute.Kept) && p.Last-p.First+1 != len(p.File.Episodes) {
				return nil, nil, fmt.Sprintf("%s ha puntate che non sono di seguito", filepath.Base(path)), nil
			}
			row := absolute.Row{File: absolute.File{Path: path}, Season: p.Season, First: p.First, Last: p.Last,
				Status: map[absolute.How]absolute.Status{absolute.ItsNumber: absolute.OK, absolute.Kept: absolute.Unsaid, absolute.ItsTitle: absolute.Mismatch, absolute.Beside: absolute.NoTitle}[p.How]}
			for e := row.First; e <= row.Last; e++ {
				k := [2]int{row.Season, e}
				if other := whose[k]; other != "" {
					problem = fmt.Sprintf("due file sarebbero la S%02dE%02d (%s e %s)", row.Season, e, filepath.Base(other), filepath.Base(path))
				}
				whose[k] = path
				row.Titles = append(row.Titles, italianTitle(eps, row.Season, e))
			}
			rows = append(rows, row)
		}
	}
	slices.SortStableFunc(rows, func(a, b absolute.Row) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.First, b.First))
	})
	return rows, unknown, problem, nil
}

// numbered are the videos the import of o would take, with the episodes of their
// numbers; with all those too whose number TMDB does not have, as a pack in
// another order has. With wide those of the episodes o is not for are there too.
func (s *Service) numbered(ctx context.Context, req store.Request, o store.Grab, files []library.File, all, wide bool) ([]library.Item, error) {
	listed, err := s.knownEpisodes(ctx, req.ID, o.Season)
	if err != nil {
		return nil, err
	}
	m := library.Media{Title: req.Title, Year: req.Year, TMDBID: req.TMDBID, Quality: o.Quality, Season: o.Season, Known: listed}
	var want []int
	if o.Episode > 0 && !wide && !chosenFromPack(req, o) {
		want = GrabEpisodes(o)
	}
	items, _, err := s.Library.ReadEpisodes(m, want, files)
	if err != nil {
		return nil, err
	}
	if all {
		m.Known = nil
		if more, _, err := s.Library.ReadEpisodes(m, want, files); err == nil {
			items = more
		}
	}
	return slices.DeleteFunc(items, func(it library.Item) bool { return it.Subtitle }), nil
}

// titlesOfItems are the videos items of a season with the title of their name,
// which titled has.
func titlesOfItems(season int, items []library.Item, titled []absolute.Titled) (out []absolute.Titled) {
	for _, it := range items {
		f := absolute.Titled{Path: it.Source, Season: season, Episodes: it.Episodes}
		if i := slices.IndexFunc(titled, func(t absolute.Titled) bool { return t.Path == it.Source }); i >= 0 {
			f.Title = titled[i].Title
		}
		out = append(out, f)
	}
	return out
}

func italianTitle(eps []store.Episode, season, episode int) string {
	for _, e := range eps {
		if e.Season == season && e.Episode == episode {
			return e.Title
		}
	}
	return ""
}

// chosenFromPack reports whether g is a pack of its season chosen by hand for
// one episode.
func chosenFromPack(req store.Request, g store.Grab) bool {
	return g.Episode > 0 && isSeasonPack(givenName(req, g))
}

// chosenFromRange reports whether g is a release of more episodes than those it
// was chosen by hand for ("S01E01-E06" for the second), and no pack.
func chosenFromRange(req store.Request, g store.Grab) bool {
	if g.Episode == 0 || g.Season == 0 || isSeasonPack(givenName(req, g)) {
		return false
	}
	info, mine := release.Parse(givenName(req, g)), GrabEpisodes(g)
	return info.Season == g.Season && len(sortedCopy(info.Episodes)) > len(mine) &&
		!slices.ContainsFunc(mine, func(e int) bool { return !slices.Contains(info.Episodes, e) })
}

// givesAll reports whether rows have every episode g is for.
func givesAll(rows []absolute.Row, g store.Grab) bool {
	eps, _ := seasonRows(rows, g.Season)
	return !slices.ContainsFunc(GrabEpisodes(g), func(e int) bool { return !slices.Contains(eps, e) })
}

// titlesFit is why rows cannot be imported as the download g, "" when they can.
// One of an episode may turn out to be another one: only if that is asked and
// nothing has it (CauseThere: something has them all).
func (s *Service) titlesFit(ctx context.Context, req store.Request, g store.Grab, grabs []store.Grab, rows []absolute.Row) (why string, cause FailedCause, err error) {
	eps, outside := seasonRows(rows, g.Season)
	if chosenFromRange(req, g) && givesAll(rows, g) {
		return "", "", nil
	}
	if g.Episode == 0 || chosenFromPack(req, g) {
		if g.Episode > 0 && !slices.Contains(eps, g.Episode) {
			return fmt.Sprintf("nessun file sarebbe la S%02dE%02d", g.Season, g.Episode), "", nil
		}
		if len(eps) == 0 {
			return fmt.Sprintf("nessun file sarebbe della stagione %d", g.Season), "", nil
		}
		return "", "", nil
	}
	if outside != "" {
		return "il titolo è quello della " + outside + ", di un'altra stagione: qui non si può importare", "", nil
	}
	others := newEpisodes(g, eps)
	if len(others) == 0 {
		return "", "", nil
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return "", "", err
	}
	imports, err := s.Store.Imports(ctx, req.ID)
	if err != nil {
		return "", "", err
	}
	saved, err := s.Store.Replacements(ctx, g.ID)
	if err != nil {
		return "", "", err
	}
	rest := slices.DeleteFunc(slices.Clone(grabs), func(o store.Grab) bool { return o.ID == g.ID })
	there := 0
	for _, e := range others {
		label := fmt.Sprintf("S%02dE%02d", g.Season, e)
		switch {
		case !slices.ContainsFunc(items, func(it store.Item) bool {
			return it.Season == g.Season && (it.Episode == e || it.Episode == 0 && g.Season > 0)
		}):
			return cmp.Or(why, "la "+label+" non è nella richiesta"), "", nil
		case len(coveringGrabs(rest, imports, targetOf(true, g.Season, []int{e}), "")) > 0,
			slices.ContainsFunc(imports, func(im store.Import) bool {
				return im.Season == g.Season && slices.Contains(ImportedEpisodes(im), e)
			}):
			why = cmp.Or(why, "la "+label+" c'è già")
			there++
		}
	}
	if why != "" {
		if there == len(others) {
			cause = CauseThere
		}
		return why, cause, nil
	}
	if len(saved) > 0 {
		return "doveva sostituire una puntata che non ha", "", nil
	}
	return "", "", nil
}

// seasonRows are the episodes that rows give to a season, and the label of the
// first one of another season ("" with none).
func seasonRows(rows []absolute.Row, season int) (eps []int, outside string) {
	for _, r := range rows {
		if r.Season != season {
			if outside == "" {
				outside = absolute.Contrast{Season: r.Season, First: r.First, Last: r.Last}.Label()
			}
			continue
		}
		for e := r.First; e <= r.Last; e++ {
			eps = append(eps, e)
		}
	}
	return sortedCopy(eps), outside
}

// newEpisodes are those of eps that g is no download of.
func newEpisodes(g store.Grab, eps []int) []int {
	return slices.DeleteFunc(slices.Clone(eps), func(e int) bool { return slices.Contains(GrabEpisodes(g), e) })
}

// doFailedTitles saves which episode each file is, as confirmed by a person, and
// puts the import back in the queue, with the ones of the other seasons of the
// torrent that wait for the same choice. The download of an episode that turned
// out to be another is from now on the download of that one, as if it had been
// chosen by hand for it, and the first goes back to search. The caller holds the
// lock of the request.
func (s *Service) doFailedTitles(ctx context.Context, plan FailedPlan) (FailedResult, error) {
	g, req := plan.Grab, plan.Request
	if plan.Problem != "" || !plan.Match.Confirmable() {
		return FailedResult{}, fmt.Errorf("%w: %s", ErrFailedAction, plan.Problem)
	}
	eps, _ := seasonRows(plan.Match.Plan.Best.Rows, g.Season)
	lines := []string{matchMessage(store.MapConfirmed, plan.Match)}
	g, err := s.confirmMatch(ctx, g, store.MapConfirmed, plan.Match, TitlesApart, func(tx *store.Store, g *store.Grab) error {
		if g.Episode == 0 || chosenFromPack(req, *g) || chosenFromRange(req, *g) && givesAll(plan.Match.Plan.Best.Rows, *g) || len(newEpisodes(*g, eps)) == 0 {
			return nil
		}
		back, err := s.becomesIn(ctx, tx, req, g, eps)
		if len(back) > 0 {
			lines = append(lines, episodesLabel(back)+" "+plural(len(back), "torna", "tornano")+" da cercare")
		}
		return err
	})
	if err != nil {
		return FailedResult{}, err
	}
	return FailedResult{Grab: g, Lines: append(lines, importQueuedLine)}, nil
}

// becomesIn makes g the download of the episodes eps of its season, which are
// sent, and puts those it was taken for, and nothing else has, back to search.
func (s *Service) becomesIn(ctx context.Context, tx *store.Store, req store.Request, g *store.Grab, eps []int) (back []int, err error) {
	was := GrabEpisodes(*g)
	g.Title = adoptTitle(req, givenName(req, *g), targetOf(true, g.Season, eps))
	g.Episode, g.Gives = eps[0], nil
	if err := tx.SetGrabItem(ctx, g.ID, g.Episode, g.Title); err != nil {
		return nil, err
	}
	for _, e := range eps {
		if err := tx.SetItem(ctx, req.ID, g.Season, e, store.StateSent, ""); err != nil {
			return nil, err
		}
	}
	grabs, err := tx.Grabs(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	imports, err := tx.Imports(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range was {
		if len(coveringGrabs(grabs, imports, targetOf(true, g.Season, []int{e}), "")) > 0 {
			continue
		}
		if err := tx.SetItem(ctx, req.ID, g.Season, e, store.StateRequested, otherTitleBackNote); err != nil {
			return nil, err
		}
		back = append(back, e)
	}
	if len(back) == 0 {
		return nil, nil
	}
	items, err := tx.Items(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if g.Season > 0 && seasonIsSent(items, g.Season) {
		if err := tx.SetItem(ctx, req.ID, g.Season, 0, store.StatePartial, otherTitleBackNote); err != nil {
			return nil, err
		}
	}
	_, err = SettleCompleted(ctx, tx, s.log(), req, s.now())
	return back, err
}

// otherTitleBackNote is the note of an episode searched again because its
// download was, by its title, another one.
const otherTitleBackNote = "da cercare di nuovo: il download era di un'altra puntata"
