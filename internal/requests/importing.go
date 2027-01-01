package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// importGrab places the files of a completed torrent in the library and
// returns the grab with its new state and the action, in Italian. A failure
// leaves the grab in import_failed with the reason; it is not retried on its
// own (RetryImports does it on request). The torrent stays in qBittorrent.
//
// When the grab replaces grabs whose files are in the library (D36) the
// import is a journalled swap (swap.go); a grab with a journal is not
// imported until recoverSwaps has dealt with it.
func (s *Service) importGrab(ctx context.Context, g store.Grab, t *download.Torrent, log *slog.Logger, dry bool) (store.Grab, string) {
	var old []store.Grab
	if !dry {
		defer during(&s.working.imports)()
		has, err := s.Store.HasSwapForGrab(ctx, g.ID)
		if err == nil && !has {
			old, err = s.oldGrabsToReplace(ctx, g)
		}
		if err != nil || has {
			if err != nil {
				log.Error("journal of swaps not read: import left to the next round", "err", err)
			}
			return g, "import rimandato: sostituzione in corso"
		}
		if g.Method == MethodUpgrade {
			if ng, action, done := s.undoAtImport(ctx, g, t, old, log); done {
				return ng, action
			}
		}
		if ng, action, done := s.importGroup(ctx, g, log); done {
			return ng, action
		}
	}
	if !dry {
		if err := s.Store.Tx(ctx, func(tx *store.Store) error { return heldAgainIn(ctx, tx, log, g, s.now()) }); err != nil {
			log.Error("episodes of a download set aside before not saved: import left to the next round", "err", err)
			return g, "import rimandato: errore nel salvare"
		}
	}
	items, err := s.planImport(ctx, g, t)
	if err != nil {
		if len(old) > 0 {
			return s.swapFailed(ctx, g, old, err, log)
		}
		if onlyComing(err) {
			return s.leaveComing(ctx, g, log, dry)
		}
		return s.importFailed(ctx, g, err, log, dry)
	}
	if ng, action, done := s.importOverlap(ctx, g, items, old, log, dry); done {
		return ng, action
	}
	if len(old) > 0 {
		req, err := s.Store.Request(ctx, g.RequestID)
		if err != nil {
			return s.swapFailed(ctx, g, old, err, log)
		}
		return s.swapWhatIsThere(ctx, req, g, items, old, log)
	}
	if dry {
		dests := make([]string, len(items))
		for i, it := range items {
			dests[i] = it.Dest
		}
		return g, "verrebbe importato in " + strings.Join(dests, ", ")
	}
	if err := s.besideAnother(ctx, g, items); err != nil {
		return s.importFailed(ctx, g, err, log, dry)
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		log.Error("files of the library not read: import left to the next round", "err", err)
		return g, "import rimandato: errore nel leggere la libreria"
	}
	methods := map[string]int{}
	for _, it := range items {
		method, err := s.place(ctx, g, imports, it)
		if err != nil {
			return s.importFailed(ctx, g, fmt.Errorf("%s: %w", filepath.Base(it.Source), err), log, dry)
		}
		methods[method]++
		episode := 0
		if len(it.Episodes) > 0 {
			episode = it.Episodes[0]
		}
		if err := s.Store.AddImport(ctx, store.Import{RequestID: g.RequestID, GrabID: g.ID, Season: it.Season, Episode: episode,
			Source: it.Source, Dest: it.Dest, Method: method, Size: it.Size}); err != nil {
			if ctx.Err() == nil { // stopped: the row may be there all the same, and the next round goes on from here
				s.unplace(it, method, log)
			}
			return s.importFailed(ctx, g, err, log, dry)
		}
		log.Info("file imported", "source", it.Source, "dest", it.Dest, "method", method)
	}
	g.State, g.Note = store.GrabImported, importNote(len(items), methods)
	if (onlyItsFiles(g) || s.saysItsNames(ctx, g, t.SavePath)) && g.Method != MethodUpgrade {
		g = s.searchLacked(ctx, g, items, log)
	}
	s.event(ctx, g, EventImported, "importato: "+g.Title+" ("+g.Note+")", dry)
	return g, g.Note
}

// leaveComing closes a complete download with nothing but episodes still to
// come, as a magnet whose files are not what is needed: it goes, its release is
// not discarded, and what it was to give is searched, now or when it airs.
func (s *Service) leaveComing(ctx context.Context, g store.Grab, log *slog.Logger, dry bool) (store.Grab, string) {
	note := magnetNote(errOnlyComing)
	if dry {
		return g, note
	}
	if err := s.leaveMagnet(ctx, g, errOnlyComing, log); err != nil {
		log.Error("download with nothing that has come out not closed: tried again at the next round", "err", err)
		return g, "import rimandato: errore nel salvare"
	}
	g.State, g.Note, g.RemovePending = store.GrabReplaced, note, true
	return g, note
}

// place is Place for a file of g. A file that is there for another download is
// never its own, a copy with the same bytes neither: who takes away one of the
// two would take the file of the other.
func (s *Service) place(ctx context.Context, g store.Grab, imports []store.Import, it library.Item) (method string, err error) {
	if slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID != g.ID && im.Dest == it.Dest }) {
		src, serr := os.Stat(it.Source)
		dst, derr := os.Stat(it.Dest)
		if serr == nil && derr == nil && !os.SameFile(src, dst) {
			return "", fmt.Errorf("%s: %w", it.Dest, library.ErrExists)
		}
	}
	return s.Library.Place(ctx, it)
}

// besideAnother is the error of a choice by hand with an episode that the
// library has from another download it was not confirmed to replace, under
// another name (the extension): the two files would stay side by side, and the
// one with the same name stops it already (library.ErrExists).
func (s *Service) besideAnother(ctx context.Context, g store.Grab, items []library.Item) error {
	if g.Season <= 0 || !byHand(g) {
		return nil
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return err
	}
	for _, it := range items {
		for _, im := range imports {
			if im.GrabID != g.ID && im.Season == it.Season && im.Dest != it.Dest && !library.IsSubtitle(im.Dest) && !library.IsSubtitle(it.Dest) &&
				slices.ContainsFunc(ImportedEpisodes(im), func(e int) bool { return slices.Contains(it.Episodes, e) }) {
				return fmt.Errorf("%s: %w", im.Dest, library.ErrExists)
			}
		}
	}
	return nil
}

// lackedOldNote is the note of an old grab that stays: the new one was to
// replace it and turned out not to hold all of its episodes.
const lackedOldNote = notReplacedPrefix + "il download nuovo non ha tutte le sue puntate, resta quello di prima"

// swapWhatIsThere is the swap of g for the old grabs it was sent to replace,
// with the files it turned out to have: an old grab with an episode that is
// not imported stays in the library, as if it had not been replaced, and the
// files of g that hold an episode of it are left out (shareOut). g is partial
// then, and what neither has is searched again.
func (s *Service) swapWhatIsThere(ctx context.Context, req store.Request, g store.Grab, items []library.Item, old []store.Grab, log *slog.Logger) (store.Grab, string) {
	if holdingOf(g).film {
		return s.swap(ctx, req, g, items, old, log)
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return s.swapFailed(ctx, g, old, err, log)
	}
	sh := shareOut(items, old, imports, nil)
	if len(sh.stay) == 0 {
		opts, err := s.lackingSwap(ctx, g, items, log)
		if err != nil {
			log.Error("episodes the new download does not have not read: import left to the next round", "err", err)
			return g, "import rimandato: errore nel leggere le puntate"
		}
		return s.swapWith(ctx, req, g, items, old, opts, log)
	}
	if len(sh.items) == 0 || g.Method == MethodUpgrade { // an automatic replacement is whole or nothing
		return s.swapFailed(ctx, g, old, errNotTheOldOnes, log)
	}
	log.Warn("the new download lacks episodes of the ones it replaces: those stay", "stay", len(sh.stay), "replaced", len(sh.gone), "imported", sh.gives)
	goBack, _ := s.stillAwaited(ctx, g, sh.stay, log)
	stay := s.backInLibrary(ctx, goBack)
	return s.swapWith(ctx, req, g, sh.items, sh.gone, swapOpts{
		state: store.GrabPartial,
		note:  "; quello di prima resta per le puntate che questo non ha",
		extra: func(tx *store.Store) error {
			if err := staysIn(ctx, tx, stay); err != nil {
				return err
			}
			if !onlyItsFiles(g) {
				return nil
			}
			// The old ones are back: they cover what is theirs.
			l, err := lackedBy(ctx, tx, g, sh.items, s.now(), nil)
			if err != nil {
				return err
			}
			return searchLackIn(ctx, tx, log, g, l, s.now())
		},
		failed: func(err error) (store.Grab, string) { return s.swapFailed(ctx, g, old, err, log) },
	}, log)
}

// errNotTheOldOnes: a new download has nothing of what it was to replace.
var errNotTheOldOnes = errors.New("il download nuovo non ha le puntate di quello che sostituisce")

// stillAwaited splits olds, the old grabs that g does not replace after all, into
// those that go back to the library as if nothing had been to replace them and
// those that another download on its way is to replace too (message 601, 3; the
// seed 1381). The second ones stay as they are, replaced and in the library: put
// back, the import of the other would not find them (oldGrabsToReplace) and
// would leave two files of the same episode. If the other fails or goes away,
// oldImportedState puts them back; so it does with one that could not be read.
func (s *Service) stillAwaited(ctx context.Context, g store.Grab, olds []store.Grab, log *slog.Logger) (back, waiting []store.Grab) {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		log.Warn("old downloads that another may wait to replace not read: left to the next round", "err", err)
		return nil, olds
	}
	for _, o := range olds {
		waits := false
		for _, n := range grabs {
			if n.ID == g.ID || n.State != store.GrabDownloading && n.State != store.GrabStalled && n.State != store.GrabCompleted {
				continue
			}
			target, err := s.replacementTarget(ctx, o, n)
			if err != nil {
				log.Warn("old download that another may wait to replace not read: left to the next round", "grab", o.ID, "err", err)
			}
			if target || err != nil {
				waits = true
				break
			}
		}
		if waits {
			waiting = append(waiting, o)
		} else {
			back = append(back, o)
		}
	}
	return back, waiting
}

// backInLibrary are the old grabs that stay, as they go back to the library:
// read before the transaction that saves them (staysIn).
func (s *Service) backInLibrary(ctx context.Context, olds []store.Grab) []store.Grab {
	out := slices.Clone(olds)
	for i, o := range out {
		out[i].State, out[i].Note = s.goesBack(ctx, o), lackedOldNote
	}
	return out
}

// staysIn saves in the transaction tx the old grabs of backInLibrary, which the
// new one does not replace.
func staysIn(ctx context.Context, tx *store.Store, olds []store.Grab) error {
	for _, o := range olds {
		if err := tx.UpdateGrab(ctx, o); err != nil {
			return err
		}
		if err := tx.SetRemovePending(ctx, o.ID, false); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: o.RequestID, GrabID: o.ID, Kind: EventReplaceUndone, Message: lackedOldNote + ": " + o.Title}); err != nil {
			return err
		}
	}
	return nil
}

// unplace takes away a file the import has just placed and could not record
// (the request was deleted meanwhile by another process): left there, no
// request would know it and no delete would remove it. A file that was
// there already is not ours, and stays.
func (s *Service) unplace(it library.Item, method string, log *slog.Logger) {
	if method != "hardlink" && method != "copy" {
		return
	}
	for _, root := range []string{s.Library.MoviesDir, s.Library.TVDir} {
		if root == "" || !library.Inside(root, it.Dest) {
			continue
		}
		if err := library.Remove(root, it.Dest); err != nil {
			log.Error("file placed for an import that could not be recorded not removed", "dest", it.Dest, "err", err)
			return
		}
		library.PruneDirs(root, filepath.Dir(it.Dest))
		log.Warn("file placed for an import that could not be recorded removed", "dest", it.Dest)
		return
	}
}

func (s *Service) importFailed(ctx context.Context, g store.Grab, err error, log *slog.Logger, dry bool) (store.Grab, string) {
	note := "import non riuscito: " + importErrorText(err)
	if dry {
		return g, note
	}
	if isOutside(err) {
		log.Info("import stopped: the torrent has seasons outside the request", "err", err)
	} else {
		log.Error("import failed", "err", err)
	}
	g.State, g.Note = store.GrabImportFailed, note
	s.event(ctx, g, EventImportErr, note+": "+g.Title, dry)
	return g, note
}

// importErrorText is the reason of a failed import in the note of its grab:
// in Italian for a destination taken by another file (library.ErrExists,
// whose message is for the log), with the path the error names; the message
// of the error otherwise.
func importErrorText(err error) string {
	if !errors.Is(err, library.ErrExists) {
		return err.Error()
	}
	where := strings.TrimSuffix(err.Error(), ": "+library.ErrExists.Error())
	if where == err.Error() || where == "" {
		return "nella destinazione c'è già un altro file, che non viene sovrascritto"
	}
	return "nella destinazione c'è già un altro file, che non viene sovrascritto: " + where
}

// The noun of the note of an import, of one file and of more.
const importedOne, importedMany = "file importato", "file importati"

func importNote(files int, methods map[string]int) string {
	var parts []string
	for _, m := range []struct{ key, one, many string }{{"hardlink", "hardlink", "hardlink"}, {"copy", "copia", "copie"}, {"existing", "già presente", "già presenti"}} {
		switch n := methods[m.key]; {
		case n == 1:
			parts = append(parts, "1 "+m.one)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, m.many))
		}
	}
	noun := importedMany
	if files == 1 {
		noun = importedOne
	}
	return fmt.Sprintf("%d %s (%s)", files, noun, strings.Join(parts, ", "))
}

// MethodLabel is the way a file was imported, in Italian.
func MethodLabel(method string) string {
	switch method {
	case "copy":
		return "copia"
	case "existing":
		return "già presente"
	}
	return method // "hardlink"
}

// planImport reads the files of the torrent and decides where each goes.
func (s *Service) planImport(ctx context.Context, g store.Grab, t *download.Torrent) ([]library.Item, error) {
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	qfiles, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		return nil, fmt.Errorf("leggere i file del torrent: %w", err)
	}
	items, err := s.importItems(ctx, req, g, t.SavePath, qfiles, true)
	if err != nil || !leavesComing(g) {
		return items, err
	}
	out, err := s.withoutComing(ctx, g.RequestID, g.Season, items)
	switch {
	case err != nil:
		return nil, err
	case len(out) == 0 && len(items) > 0:
		s.keepLayout(g.ReleaseID, g.InfoHash, qfiles) // not sent again for what it does not give
		return nil, errOnlyComing
	case len(out) < len(items):
		s.log().Info("files of episodes still to come left in the torrent", "request", g.RequestID, "release", g.Title, "files", len(items)-len(out))
	}
	return out, nil
}

// importItems plans the import of the files of a torrent saved under
// savePath. With done only the files fully downloaded count; without it the
// plan is what the import will do once everything is there.
func (s *Service) importItems(ctx context.Context, req store.Request, g store.Grab, savePath string, qfiles []download.File, done bool) ([]library.Item, error) {
	items, _, err := s.readItems(ctx, req, g, savePath, qfiles, done)
	return items, err
}

// readItems is importItems with the videos of an episode or a pack that do not
// say what they are (library.ReadEpisodes).
func (s *Service) readItems(ctx context.Context, req store.Request, g store.Grab, savePath string, qfiles []download.File, done bool) (items []library.Item, unread []library.File, err error) {
	files, err := libraryFiles(savePath, qfiles, done)
	if err != nil {
		return nil, nil, err
	}
	items, unread, named, err := s.readNames(ctx, req, g, savePath, files, done)
	if err == nil && named {
		err = s.checkTitles(ctx, req, g, files, items)
	}
	if err != nil {
		return nil, nil, err
	}
	return items, unread, nil
}

// readNames is readItems without the check of the titles; named reports whether
// the episodes were read from the names of the files.
func (s *Service) readNames(ctx context.Context, req store.Request, g store.Grab, savePath string, files []library.File, done bool) (items []library.Item, unread []library.File, named bool, err error) {
	m := library.Media{Title: req.Title, Year: req.Year, TMDBID: req.TMDBID, Quality: g.Quality, Season: g.Season}
	if req.Kind == string(tmdb.KindMovie) {
		if videos := library.Videos(files); len(videos) > 1 {
			s.log().Warn("several videos in a movie torrent, importing the largest", "request", req.ID, "release", g.Title, "videos", len(videos))
		}
		items, err = s.Library.PlanMovie(m, files)
		return items, nil, false, err
	}
	// Only the episodes TMDB has are imported (message 389, G1-2): a file
	// of another one stays in the torrent, and «Riprova l'import» takes it
	// once TMDB lists it.
	known, err := s.knownEpisodes(ctx, req.ID, g.Season)
	if err != nil {
		return nil, nil, false, err
	}
	m.Known = known
	info := release.Parse(g.Title)
	m.Pack = chosenFromPack(req, g)
	if rows, how, err := s.mappedFiles(ctx, req.ID, g.InfoHash, savePath); err != nil {
		return nil, nil, false, err
	} else if how != "" {
		if g.Episode > 0 { // of a pack only the episode it was chosen for, of a range what it says
			said := append([]int{g.Episode}, info.Episodes...)
			rows = slices.DeleteFunc(rows, func(r library.Mapped) bool {
				return r.Season == m.Season && !slices.ContainsFunc(r.Episodes, func(e int) bool { return slices.Contains(said, e) })
			})
		}
		// A matching made when the torrent was the download of another episode
		// says nothing of this one: its names are read, when they are more than
		// a number (that would be matched again, for ever).
		_, numbers := absoluteFiles(g.Season, files, func(p string) string { return p })
		says := slices.ContainsFunc(rows, func(r library.Mapped) bool { return r.Season == m.Season })
		// So does one of a season nobody had asked for then: its names are read,
		// but for the files that are said to be of another season.
		rest := files
		if g.Episode == 0 && !says && !numbers {
			rest = slices.DeleteFunc(slices.Clone(files), func(f library.File) bool {
				return slices.ContainsFunc(rows, func(r library.Mapped) bool { return r.Path == f.Path })
			})
			says = !slices.ContainsFunc(library.SeasonVideos(m.Season, rest), func(v library.SeasonVideo) bool { return len(v.Episodes) > 0 })
		}
		if numbers || says {
			items, err = s.Library.PlanMapped(m, rows, files)
			return items, nil, false, err
		}
		files = rest
	}
	if done {
		if err := s.checkOutside(ctx, g, files); err != nil {
			return nil, nil, false, err
		}
	}
	var want []int
	if g.Episode > 0 {
		want = append([]int{g.Episode}, info.Episodes...)
		slices.Sort(want)
		want = slices.Compact(want)
		if len(known) > 0 {
			want = slices.DeleteFunc(want, func(e int) bool { return !slices.Contains(known, e) })
			if len(want) == 0 {
				return nil, nil, false, fmt.Errorf("nessuna delle puntate della release è su TMDB per la stagione %d", g.Season)
			}
		}
	}
	items, unread, err = s.Library.ReadEpisodes(m, want, files)
	if err != nil && (g.Episode == 0 || len(info.Episodes) > 1) {
		if abs, ok := absoluteFiles(g.Season, files, func(p string) string { return p }); ok {
			if g.Episode > 0 { // still a FilesError: beside episodes that are there it is left
				return nil, nil, false, fmt.Errorf("%w; %w", err, errAbsoluteToMatch(abs))
			}
			return nil, nil, false, errAbsoluteToMatch(abs)
		}
	}
	return items, unread, true, err
}

// libraryFiles are the files of a torrent saved under savePath, with done only
// those downloaded.
func libraryFiles(savePath string, qfiles []download.File, done bool) (files []library.File, err error) {
	for _, f := range qfiles {
		if !f.Wanted || (done && f.Progress < 1) {
			continue // not downloaded
		}
		p := filepath.Join(savePath, filepath.FromSlash(f.Name))
		if !library.Inside(savePath, p) {
			return nil, fmt.Errorf("file %q fuori dalla cartella del torrent", f.Name)
		}
		files = append(files, library.File{Path: p, Size: f.Size})
	}
	return files, nil
}

// mappedFiles reads the matching of a pack in absolute numbering saved for
// the torrent (absolute_map, deviation 12), with the paths under savePath;
// how is "" when the torrent has none, and its files are mapped from their
// names as always.
func (s *Service) mappedFiles(ctx context.Context, requestID int64, hash, savePath string) ([]library.Mapped, string, error) {
	if hash == "" {
		return nil, "", nil
	}
	rows, how, err := s.Store.AbsoluteMap(ctx, requestID, hash)
	if err != nil || how == "" {
		return nil, "", err
	}
	out := make([]library.Mapped, 0, len(rows))
	for _, r := range rows {
		p := filepath.Join(savePath, filepath.FromSlash(r.Path))
		if !library.Inside(savePath, p) {
			return nil, "", fmt.Errorf("abbinamento: file %q fuori dalla cartella del torrent", r.Path)
		}
		eps := make([]int, 0, r.Last-r.First+1)
		for e := r.First; e <= r.Last; e++ {
			eps = append(eps, e)
		}
		out = append(out, library.Mapped{Path: p, Season: r.Season, Episodes: eps})
	}
	return out, how, nil
}

// knownEpisodes lists the episodes of a season of a request saved from
// TMDB; nil for season 0 (the specials are imported by their own rules) and
// for a season with none saved (nothing to check against).
func (s *Service) knownEpisodes(ctx context.Context, requestID int64, season int) ([]int, error) {
	return listedEpisodes(ctx, s.Store, requestID, season)
}

// listedEpisodes is knownEpisodes read from st, which may be a transaction.
func listedEpisodes(ctx context.Context, st *store.Store, requestID int64, season int) ([]int, error) {
	if season <= 0 {
		return nil, nil
	}
	eps, err := st.Episodes(ctx, requestID)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range eps {
		if e.Season == season && e.Episode > 0 {
			out = append(out, e.Episode)
		}
	}
	return out, nil
}

// ErrReplacementChanged: the retry of a failed swap found that what was
// confirmed is not valid any more; nothing was touched.
var ErrReplacementChanged = errors.New(replacementChangedNote)

// EventReplaceInvalid: a failed swap was not retried because the confirmed
// replacement is not valid any more.
const EventReplaceInvalid = "replace_invalid"

const replacementChangedNote = "la sostituzione confermata non è più valida: scegli di nuovo «Usa questa»"

// AsksToChooseAgain reports whether g is a failed import whose note sends the
// person to «Usa questa» on its release, or a download gone of a title by hand:
// the page offers it there.
func AsksToChooseAgain(g store.Grab) bool {
	return g.State == store.GrabImportFailed && g.Note == replacementChangedNote || g.State == store.GrabMissing && g.Note == missingByHandNote
}

// RetryImports puts the failed imports of a request back in the queue: the
// next Check tries them again. It returns how many.
//
// A new grab that has a confirmed replacement (library_replacements, written
// when the person confirmed «Usa questa» over imported grabs) is retried as a
// swap, but only against exactly what was confirmed: the saved old grabs
// must still be imported with the saved library files, and be the very grabs
// the swap would replace. Otherwise nothing is touched but a note and an
// event on the new grab, and a new confirmation is asked.
func (s *Service) RetryImports(ctx context.Context, requestID int64) (int, error) {
	unlock, err := s.Store.RequestLocks().Lock(ctx, requestID)
	if err != nil {
		return 0, err
	}
	defer unlock()
	if _, err := s.Store.Request(ctx, requestID); err != nil {
		return 0, err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return 0, err
	}
	n, invalid := 0, 0
	for _, g := range grabs {
		if g.State != store.GrabImportFailed {
			continue
		}
		if has, err := s.Store.HasSwapForGrab(ctx, g.ID); err != nil {
			return n, err
		} else if has {
			continue // a swap cut halfway needs a person: not imported again
		}
		saved, err := s.Store.Replacements(ctx, g.ID)
		if err != nil {
			return n, err
		}
		lost, err := s.lostReplacement(ctx, g, saved)
		if err != nil {
			return n, err
		}
		if len(saved) == 0 && !lost {
			g.State, g.Note = store.GrabCompleted, "import da riprovare"
			if err := s.Store.UpdateGrab(ctx, g); err != nil {
				return n, err
			}
			n++
			continue
		}
		ok, err := s.retrySwap(ctx, g, saved)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		} else {
			invalid++
		}
	}
	if n == 0 && invalid > 0 {
		return 0, ErrReplacementChanged
	}
	if n == 0 {
		return 0, errors.New("nessun import non riuscito da riprovare")
	}
	return n, nil
}

// lostReplacement reports whether g has nothing saved to replace and, imported
// alone, would land beside what is there: one of the automatic replacement (D48),
// for which what it was sent for is not true any more, or one (chosen by hand, or
// of a film) that covers a download of the library, as after a replacement in
// reverse that failed (message 589, 2). One of a season that nobody chose looks at
// what is there by itself (importOverlap).
func (s *Service) lostReplacement(ctx context.Context, g store.Grab, saved map[int64][]string) (bool, error) {
	if len(saved) > 0 {
		return false, nil
	}
	theirs, err := s.againByHand(ctx, g)
	if err != nil {
		return false, err
	}
	if !theirs && g.Method == MethodUpgrade {
		return true, nil
	}
	if !theirs && !byHand(g) && g.Season > 0 {
		return false, nil
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(grabs, func(o store.Grab) bool {
		return o.ID != g.ID && inTheLibrary(o) && len(rowsOf(o, imports)) > 0 && swapMatches(o, imports, holdingOf(g))
	}), nil
}

// retrySwap puts a failed swap back in the queue if the confirmed
// replacement still holds (true): the saved old grabs go back to replaced
// with the mark of removal, as Adopt left them, and g to completed. If not
// it only notes it on g (false) and forgets the saved rows.
func (s *Service) retrySwap(ctx context.Context, g store.Grab, saved map[int64][]string) (bool, error) {
	valid, err := s.replacementHolds(ctx, g, saved)
	if err != nil {
		return false, err
	}
	if !valid {
		g.Note = replacementChangedNote
		err := s.Store.Tx(ctx, func(tx *store.Store) error {
			if err := tx.UpdateGrab(ctx, g); err != nil {
				return err
			}
			if err := tx.DeleteReplacements(ctx, g.ID); err != nil {
				return err
			}
			return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventReplaceInvalid, Message: replacementChangedNote + ": " + g.Title})
		})
		return false, err
	}
	all, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		for _, o := range all {
			if _, ok := saved[o.ID]; !ok {
				continue
			}
			o.State, o.Note = store.GrabReplaced, "sostituzione riprovata: "+keptInLibraryNote
			if err := tx.UpdateGrab(ctx, o); err != nil {
				return err
			}
			if err := tx.SetRemovePending(ctx, o.ID, true); err != nil {
				return err
			}
		}
		g.State, g.Note = store.GrabCompleted, "import da riprovare"
		return tx.UpdateGrab(ctx, g)
	})
	return err == nil, err
}

// replacementHolds reports whether the saved replacement of g is still true:
// every saved old grab is imported with exactly the saved dests (as sorted
// lists), and the grabs the swap would replace are exactly the saved ones.
func (s *Service) replacementHolds(ctx context.Context, g store.Grab, saved map[int64][]string) (bool, error) {
	if len(saved) == 0 {
		return false, nil
	}
	would, err := s.oldGrabsIn(ctx, g, store.GrabImported, store.GrabPartial)
	if err != nil {
		return false, err
	}
	if len(would) != len(saved) {
		return false, nil
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	for _, o := range would {
		want, ok := saved[o.ID]
		if !ok {
			return false, nil
		}
		var have []string
		for _, im := range imports {
			if im.GrabID == o.ID && !slices.Contains(have, im.Dest) {
				have = append(have, im.Dest)
			}
		}
		slices.Sort(have)
		if !slices.Equal(have, want) {
			return false, nil
		}
	}
	return true, nil
}
