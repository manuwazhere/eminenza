package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The files of a larger release, looked at before it is sent (message 540,
// 5). One that holds an episode to keep gives only the others, and that works
// only with a file for each: what the import would do is worked out from the
// .torrent, with the same code (importItems, shareOut). A magnet does not say
// its files: it is sent, and judged when it does (magnetlook.go).

// Why a larger release is not sent once its files are known (leftForNow).
var (
	errOneFileRelease = errors.New("the missing episode is in one file with one that stays")
	errFilesUnknown   = errors.New("the release does not say its files, and holds an episode that stays")
	errNotInside      = errors.New("the files of the release do not have the episode")
	errNamesUnread    = errors.New("the import of the release would fail for what its files are")
)

const (
	oneFileNote      = "c'è solo in un file insieme a una puntata da tenere (migliore, o scelta a mano): puoi sceglierla a mano"
	filesUnknownNote = "c'è solo in una release più grande, che ha anche una puntata da tenere e non dice com'è divisa: puoi sceglierla a mano"
	namesUnreadNote  = "c'è solo in una release più grande che non si importerebbe da sola, perché i nomi dei suoi file non dicono le puntate: puoi sceglierla a mano"
	oneForManyNote   = "c'è solo in una release più grande che non si importerebbe da sola: un suo file prenderebbe il posto di più file della libreria; puoi sceglierla a mano"
	notInsideNote    = "le release più grandi trovate non hanno questa puntata: si riprova alla prossima ricerca"
)

// layoutsKept is how many lists of files are remembered: a .torrent read once
// is not asked for again at every search to be left again.
const layoutsKept = 500

// layoutOf is the list of files of a payload; known is false for a magnet.
func layoutOf(payload indexer.Payload) (files []download.File, known bool) {
	if len(payload.Torrent) == 0 {
		return nil, false
	}
	info, err := indexer.ReadTorrent(payload.Torrent)
	if err != nil {
		return nil, false
	}
	for _, f := range info.Files {
		files = append(files, download.File{Name: f.Path, Size: f.Size, Wanted: true})
	}
	return files, true
}

func layoutKey(releaseID, hash string) string { return releaseID + " " + strings.ToLower(hash) }

// rememberLayout keeps the files of the release of p, nil for a magnet.
func (s *Service) rememberLayout(p *Pick, files []download.File) {
	s.keepLayout(p.Release.ID(), p.Release.InfoHash, files)
}

// keepLayout keeps the files of a release, found again with its hash or not.
func (s *Service) keepLayout(releaseID, hash string, files []download.File) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if s.layouts == nil || len(s.layouts) >= layoutsKept {
		s.layouts = map[string][]download.File{}
	}
	s.layouts[layoutKey(releaseID, hash)], s.layouts[layoutKey(releaseID, "")] = files, files
}

// notMatched reports whether the files of a release are numbers that TMDB does
// not say by itself; with files it records it, and them: for the release found
// again with its hash or not, as keepLayout, and for the torrent, whose hash is
// the ID where an indexer tells it (finding 2.1 of review 571).
func (s *Service) notMatched(releaseID, hash string, files []download.File) bool {
	if files != nil {
		s.keepLayout(releaseID, hash, files)
	}
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if files != nil {
		if s.unmatched == nil {
			s.unmatched = map[string]bool{}
		}
		s.unmatched[layoutKey(releaseID, hash)], s.unmatched[layoutKey(releaseID, "")] = true, true
		if hash != "" {
			s.unmatched[layoutKey(hash, hash)] = true
		}
	}
	return s.unmatched[layoutKey(releaseID, hash)]
}

// namesUnread reports whether err, of the import of the release of p, is of
// names that say nothing, or a number and the title of another episode: the
// numbers across the seasons too, once TMDB does not say them.
func (s *Service) namesUnread(p *Pick, err error) bool {
	var names *library.FilesError
	if _, apart := isTitles(err); apart {
		return true
	}
	return errors.As(err, &names) || err != nil && awaitsMatching(err.Error()) && s.notMatched(p.Release.ID(), p.Release.InfoHash, nil)
}

func (s *Service) layoutKnown(p *Pick) (files []download.File, had bool) {
	return s.layoutOfRelease(p.Release.ID(), p.Release.InfoHash)
}

func (s *Service) layoutOfRelease(releaseID, hash string) (files []download.File, had bool) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	files, had = s.layouts[layoutKey(releaseID, hash)]
	return files, had
}

// filesMatter reports whether what the files of p are decides it: it holds an
// episode that stays, or one before it turned out not to have what it is sent
// for (a partial download that was to give it), as the next might.
func (p *Pick) filesMatter() bool {
	want := holding{season: p.Season, whole: true}
	if e := max(p.Episode, p.For); e > 0 {
		want = holding{season: p.Season, eps: []int{e}}
	}
	return p.fit.keeps || p.fit.overlaps && slices.ContainsFunc(p.view.grabs, func(g store.Grab) bool {
		mine := holdingOf(g)
		return g.State == store.GrabPartial && mine.shares(want) && (mine.whole || !want.whole)
	})
}

// looksInside checks that the release of p, with files, gives what it is sent
// for, as its import would do now; files nil: not known.
func (r *run) looksInside(ctx context.Context, p *Pick, files []download.File) error {
	if !p.fit.looks() {
		return r.looksAlone(ctx, p, files)
	}
	if files == nil && r.Library != nil {
		// A magnet: judged when it says them (magnetlook.go). Of a season on the air
		// only one that says it is a part.
		if p.fit.airing && !isPart(p) {
			return fmt.Errorf("%w: the release does not say its files", errSeasonNotOver)
		}
		return nil
	}
	if r.Library == nil {
		if p.fit.airing {
			return fmt.Errorf("%w: its files cannot be read", errSeasonNotOver)
		}
		if p.fit.sure() || p.filesMatter() {
			return errFilesUnknown
		}
		return nil
	}
	g := p.asGrab()
	g.RequestID, g.Quality = r.req.ID, p.Decision.Quality
	if p.fit.sure() {
		eps, why, err := r.episodesInside(ctx, r.req, g, r.SavePath, files)
		if err != nil {
			return err
		}
		if err := p.goesWith(eps, why, p.view.grabs); err != nil {
			return err
		}
		p.inside = eps
	}
	items, err := r.importItems(ctx, r.req, g, r.SavePath, files, false)
	if err != nil {
		switch {
		case p.filesMatter():
			return fmt.Errorf("%w: %w", errFilesUnknown, err)
		case r.namesUnread(p, err):
			// A season downloaded only for an import that fails, and nobody
			// looks for the missing episode any more: the next one is tried.
			return fmt.Errorf("%w: %w", errNamesUnread, err)
		}
		return nil // absolute numbering may match by itself; the rest is no fault of the release
	}
	if r.auto { // what its import leaves in the torrent it does not give
		if items, err = r.withoutComing(ctx, r.req.ID, p.Season, items); err != nil {
			return err
		}
	}
	olds := overlapping(g, items, p.view.grabs, p.view.imports)
	worse := "nessun profilo"
	if p.view.profile != nil {
		worse = worseThanThere(p.view.profile, p.view.target, g, olds, p.view.imports)
	}
	sh := shareOut(items, olds, p.view.imports, func(o store.Grab) bool {
		return worse != "" && !notThere(o, p.view.imports) || byHand(o)
	})
	if err := oneForMany(sh.items, rowsOfAll(sh.gone, p.view.imports)); err != nil {
		return err
	}
	want := []int{max(p.Episode, p.For)}
	if want[0] == 0 {
		want = p.view.missing()
	}
	if slices.ContainsFunc(want, func(e int) bool { return slices.Contains(sh.gives, e) }) {
		return nil
	}
	if slices.ContainsFunc(want, func(e int) bool { return slices.Contains(sh.lost, e) }) {
		return errOneFileRelease
	}
	return errNotInside
}

// goesWith is why p, whose files have the episodes eps (why: not known for
// sure), is not sent now: beside a pack on its way it must have none of its
// episodes, and for a season not over none that has not come out.
func (p *Pick) goesWith(eps []int, why string, grabs []store.Grab) error {
	switch {
	case why != "" || len(eps) == 0:
		return fmt.Errorf("%w: %s", errNamesUnread, why)
	case p.fit.apart && inPacks(livePacks(grabs, p.Season, p.Release.ID()), eps):
		return fmt.Errorf("%w: it has some of the same episodes", errOtherEpisode)
	case p.fit.airing && slices.ContainsFunc(eps, func(e int) bool { return !slices.Contains(p.view.out, e) }):
		return fmt.Errorf("%w: it says it has episodes still to come", errSeasonNotOver)
	}
	return nil
}

// lookAgain fits p again in the season as it is now, the grab without left
// out, with its file in hand: what was decided before the file was fetched
// may have changed.
func (r *run) lookAgain(ctx context.Context, p *Pick, payload indexer.Payload, without int64) error {
	if p.view == nil {
		return nil
	}
	v, err := r.viewOf(ctx, p.Season, without)
	if err != nil {
		return err
	}
	if err := p.fitIn(v); err != nil {
		return err
	}
	files, known := layoutOf(payload)
	if !known {
		files = r.inClient(ctx, p, payload)
	}
	if err := r.looksInside(ctx, p, files); err != nil {
		r.rememberLayout(p, files)
		return err
	}
	if !p.fit.looks() {
		return nil
	}
	if files == nil {
		if enough, err := r.magnetsLeft(ctx, r.req.ID, p.Season); err != nil {
			return err
		} else if enough {
			return fmt.Errorf("%w: %d magnets sent and left in a day", errFilesUnknown, magnetsLeftLimit)
		}
	}
	p.looked, p.untold = true, files == nil
	return nil
}

// inClient are the files of a magnet that was left for what they are and whose
// torrent is in the downloader still, nil for any other: it stays there until its
// removal is done, and after a restart nobody remembers its files. Taken again as
// "existing" it would never be judged. It is asked where the downloader is asked
// already: add lists its torrents right after, and the monitor is about to remove
// the blocked one.
func (r *run) inClient(ctx context.Context, p *Pick, payload indexer.Payload) []download.File {
	hs, err := payload.Hashes()
	if err != nil || !slices.ContainsFunc(p.view.grabs, func(g store.Grab) bool {
		return g.State == store.GrabReplaced && strings.HasPrefix(g.Note, magnetLeftNote) && slices.ContainsFunc(hs.All(), func(h string) bool { return grabHas(g, h) })
	}) {
		return nil
	}
	t, err := getTorrent(ctx, r.Torrents, hs.All()...)
	if err != nil {
		return nil // gone, as nearly always, or not readable now: add says it
	}
	files, err := r.Torrents.Files(ctx, t.Hash)
	if err != nil || len(files) == 0 {
		return nil
	}
	return files
}

// largerText says for whom a larger release is sent, for its event: "" for one
// that touches nothing.
func largerText(p *Pick) string {
	if !p.fit.overlaps || p.view == nil {
		return ""
	}
	eps := p.view.aired
	if p.Episode > 0 {
		eps = GrabEpisodes(p.asGrab())
	} else if len(p.inside) > 0 {
		eps = p.inside
	}
	var give, there []int
	for _, e := range eps {
		if len(p.view.holders([]int{e}, p.Release.ID())) > 0 {
			there = append(there, e)
		} else {
			give = append(give, e)
		}
	}
	what := "una release che ha anche " + episodesLabel(there)
	if p.Episode == 0 && len(p.inside) == 0 {
		what = "la stagione completa"
	}
	end := "sostituirà quello che c'è, tranne le puntate scelte a mano"
	if p.fit.group == fitWorse {
		end = "se ne importano solo le puntate che mancano"
	}
	return fmt.Sprintf("%s %s: prendo %s; a download finito %s: %s", plural(len(give), "manca", "mancano"), episodesLabel(give), what, end, p.Release.Title)
}

// inSeriesNote tells that what is not found is in the pack of the whole
// series, never taken on its own for some episodes (message 540, rule 7).
func inSeriesNote(l lookup) string {
	for _, u := range l.rep.Unmatched {
		if info := release.Parse(u.Title); info.MultiSeason() && strings.HasPrefix(string(u.Code), "pack_") && u.Code != search.CodePackOtherSeason {
			return "; c'è una serie completa fra le release trovate: da sola non si prende, puoi sceglierla a mano"
		}
	}
	return ""
}
