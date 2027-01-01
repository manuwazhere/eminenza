package requests

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The swap import (D36): the files of a new grab replace the library files of
// the grabs it replaces (state replaced, still with imports rows), with a
// journal (store.BeginSwap...) so that a cut at any step is undone or
// completed by recoverSwaps. Everything here runs under the lock of the
// request and makes no network call.
//
// Two ways to delete a file never mix: the files of the old torrent go from
// seedDecision and filesVerdict only; the old files of the library go from
// here only, always "old minus every new dest", after the new files are in
// place, and only with library.Remove.

// Notes of the grabs touched by a swap, in Italian.
const (
	swapUndoneNote = "sostituzione non fatta: import non riuscito, resta quello di prima"
	swapStuckNote  = "sostituzione a metà: serve un intervento a mano"
)

// swapStopped is what a test hook asked for: stop here, leaving disk and
// database as they are (a cut), and no rollback.
type swapStopped struct{ err error }

func (e *swapStopped) Error() string { return "swap stopped: " + e.err.Error() }
func (e *swapStopped) Unwrap() error { return e.err }

// errSwapStuck: the swap is committed and cannot be completed without a
// person (a file is gone, or something else is at a dest). The journal stays.
var errSwapStuck = errors.New("the swap needs manual action")

// step calls the test hook after a step of a swap; a non-nil answer is a cut.
func (s *Service) step(name string, n int) error {
	if s.swapStep == nil {
		return nil
	}
	if err := s.swapStep(name, n); err != nil {
		return &swapStopped{err}
	}
	return nil
}

// rootOf is the library folder holding path, or "".
func (s *Service) rootOf(path string) string {
	for _, root := range []string{s.Library.MoviesDir, s.Library.TVDir} {
		if root != "" && library.Inside(root, path) {
			return root
		}
	}
	return ""
}

// oldGrabsToReplace are the grabs g replaces in the library: same request,
// state replaced, still with imports rows, covered by g (swapMatches) and that g
// was sent to take the place of (takesPlace).
func (s *Service) oldGrabsToReplace(ctx context.Context, g store.Grab) ([]store.Grab, error) {
	return s.oldGrabsIn(ctx, g, store.GrabReplaced)
}

// oldGrabsIn is oldGrabsToReplace for the grabs in the states given: a retry
// asks it for those in the library, to compare what the swap would
// replace once they are marked replaced again.
func (s *Service) oldGrabsIn(ctx context.Context, g store.Grab, states ...store.GrabState) ([]store.Grab, error) {
	return s.oldGrabsFrom(ctx, s.Store, g, states...)
}

// oldGrabsFrom is oldGrabsIn read from st, the store or a transaction.
func (s *Service) oldGrabsFrom(ctx context.Context, st *store.Store, g store.Grab, states ...store.GrabState) ([]store.Grab, error) {
	grabs, err := st.Grabs(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	imports, err := st.Imports(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	has := map[int64]bool{}
	for _, im := range imports {
		has[im.GrabID] = true
	}
	var out []store.Grab
	for _, n := range grabs {
		if !slices.Contains(states, n.State) || n.ID == g.ID || !has[n.ID] || !swapMatches(n, imports, holdingOf(g)) {
			continue
		}
		takes, err := s.takesPlace(ctx, st, g, n)
		if err != nil {
			return nil, err
		}
		if takes {
			out = append(out, n)
		}
	}
	return out, nil
}

// swapFailed is the end of a swap that did not happen: the new grab is
// import_failed and the old ones go back from replaced to imported, their
// torrents kept and the mark of removal off (the release stays discarded). One
// that another download is to replace too stays as it is, for that one
// (stillAwaited).
func (s *Service) swapFailed(ctx context.Context, g store.Grab, old []store.Grab, err error, log *slog.Logger) (store.Grab, string) {
	log.Error("swap import failed, the old files stay", "err", err)
	g.State, g.Note = store.GrabImportFailed, swapUndoneNote
	what := swapUndoneNote
	if errors.Is(err, errManyForOne) || errors.Is(err, errOtherFile) {
		what += " (" + err.Error() + ")"
	}
	if _, apart := isTitles(err); apart { // the note leads to the choice
		what += ": " + err.Error()
		g.Note = what
	}
	goBack, _ := s.stillAwaited(ctx, g, old, log)
	back := make([]store.GrabState, len(goBack))
	for i, o := range goBack {
		back[i] = s.goesBack(ctx, o)
	}
	reverse := slices.ContainsFunc(old, func(o store.Grab) bool { return o.ID > g.ID })
	unsaved := map[int64][]string{}
	if byHand(g) && !reverse {
		// Chosen over another one that was still on its way, it takes the place
		// of what that one was to replace, and its own confirmation did not name
		// it: saved now, or a retry would find those files in its way.
		saved, rerr := s.Store.Replacements(ctx, g.ID)
		for _, o := range old {
			if _, ok := saved[o.ID]; !ok && rerr == nil {
				unsaved[o.ID], rerr = s.libraryFilesOf(ctx, o)
			}
		}
		if rerr != nil {
			log.Error("what a failed swap was to replace not read: a retry will not know it", "err", rerr)
			clear(unsaved)
		}
	}
	werr := s.Store.Tx(ctx, func(tx *store.Store) error {
		for i, o := range goBack {
			// Imported again, with the note that says the replacement did
			// not happen (the adoption note said the old one waited).
			o.State, o.Note = back[i], replaceUndoneNote
			if err := tx.UpdateGrab(ctx, o); err != nil {
				return err
			}
			if err := tx.SetRemovePending(ctx, o.ID, false); err != nil {
				return err
			}
		}
		if err := tx.UpdateGrab(ctx, g); err != nil {
			return err
		}
		if reverse {
			if err := tx.DeleteReplacements(ctx, g.ID); err != nil {
				return err
			}
		}
		for id, dests := range unsaved {
			if err := tx.SaveReplacement(ctx, g.RequestID, g.ID, id, dests); err != nil {
				return err
			}
		}
		return tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventImportErr, Message: what + ": " + g.Title})
	})
	if werr != nil {
		log.Error("swap failure not saved: tried again at the next round", "err", werr)
	}
	return g, g.Note
}

// swap imports the planned items of g with a journalled swap. old are the
// grabs replaced (the library files of their imports rows go away once the
// new ones are in place); it may be empty: then it is a journalled placing
// with nothing to remove. It returns the grab as saved and the action.
func (s *Service) swap(ctx context.Context, req store.Request, g store.Grab, items []library.Item, old []store.Grab, log *slog.Logger) (store.Grab, string) {
	return s.swapWith(ctx, req, g, items, old, swapOpts{}, log)
}

// swapOpts is what differs when a swap is not the import of a grab that
// replaces others: the completion of a held pack (D42, held_complete.go).
type swapOpts struct {
	// going are files of the library that go with the swap though their grab
	// stays: the ones of an old grab replaced a part at a time (a group,
	// upgrade_group.go). Their imports rows go too.
	going []string
	// state is the state of the new grab once its files are in the library;
	// imported when empty.
	state store.GrabState
	// note is added to the note of the import.
	note string
	// event is the kind of the event of the commit; imported when empty.
	event string
	// extra writes more in the transaction of the commit (the grabs the new
	// one replaces, discarded releases, items): all or nothing with it.
	extra func(tx *store.Store) error
	// failed, when set, ends a swap that did not happen, in place of
	// importFailed (nothing to replace) and swapFailed (old grabs): the old
	// grabs are not touched by it, the writes of extra never happened.
	failed func(err error) (store.Grab, string)
}

// swapWith is swap with opts.
func (s *Service) swapWith(ctx context.Context, req store.Request, g store.Grab, items []library.Item, old []store.Grab, opts swapOpts, log *slog.Logger) (store.Grab, string) {
	var swapID int64
	fail := func(err error) (store.Grab, string) {
		var st *swapStopped
		if errors.As(err, &st) {
			return g, "scambio interrotto"
		}
		if swapID != 0 {
			committed, uerr := s.undoPlacing(ctx, swapID, log)
			if committed {
				// The commit went through after all: recovery completes it.
				return s.grabNow(ctx, g), "sostituzione da finire al prossimo giro"
			}
			if uerr != nil {
				log.Error("temporary files of a swap not removed: the next round goes back", "err", uerr)
			}
		}
		if opts.failed != nil {
			return opts.failed(err)
		}
		if len(old) == 0 {
			return s.importFailed(ctx, g, err, log, false)
		}
		return s.swapFailed(ctx, g, old, err, log)
	}

	oldIDs := map[int64]bool{}
	for _, o := range old {
		oldIDs[o.ID] = true
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return fail(err)
	}
	oldDests := slices.Clone(opts.going)
	for _, im := range imports {
		if oldIDs[im.GrabID] && !slices.Contains(oldDests, im.Dest) {
			oldDests = append(oldDests, im.Dest)
		}
	}
	for _, d := range oldDests {
		if s.rootOf(d) == "" {
			return fail(fmt.Errorf("%s: fuori dalla libreria", d))
		}
	}
	if err := s.stillThoseOfTheCopy(ctx, g, items, imports, oldDests); err != nil {
		return fail(err)
	}
	if !byHand(g) {
		if err := oneForMany(items, slices.DeleteFunc(slices.Clone(imports), func(im store.Import) bool { return !slices.Contains(oldDests, im.Dest) })); err != nil {
			return fail(err)
		}
	}

	// The plan: a dest that exists must be an old one, or the same file as
	// its source; anything else is ErrExists as for any import.
	files := make([]store.SwapFile, len(items))
	for i, it := range items {
		root := s.Library.MoviesDir
		if len(it.Episodes) > 0 {
			root = s.Library.TVDir
		}
		if root == "" || !library.Inside(root, it.Dest) {
			return fail(fmt.Errorf("destination %q outside the library folder %q", it.Dest, root))
		}
		method := "hardlink"
		fi, err := os.Lstat(it.Dest)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fail(fmt.Errorf("check destination: %w", err))
		case !fi.Mode().IsRegular():
			return fail(fmt.Errorf("%s: %w", it.Dest, library.ErrExists))
		case slices.Contains(oldDests, it.Dest):
		default:
			src, err := os.Stat(it.Source)
			if err != nil {
				return fail(fmt.Errorf("read downloaded file: %w", err))
			}
			if !os.SameFile(src, fi) {
				return fail(fmt.Errorf("%s: %w", it.Dest, library.ErrExists))
			}
			method = "existing"
		}
		episode := 0
		if len(it.Episodes) > 0 {
			episode = it.Episodes[0]
		}
		files[i] = store.SwapFile{Temp: library.TempName(it.Dest, g.ID, i), Dest: it.Dest, Source: it.Source, Method: method,
			Size: it.Size, Season: it.Season, Episode: episode, Subtitle: it.Subtitle}
	}

	if swapID, err = s.Store.BeginSwap(ctx, g.RequestID, g.ID, files, oldDests); err != nil {
		return fail(err)
	}
	if err := s.step("begin", 0); err != nil {
		return fail(err)
	}
	idents := map[string]store.FileIdent{}
	for i, f := range files {
		root := s.rootOf(f.Dest)
		method, err := s.Library.PlaceTemp(root, f.Source, f.Temp)
		if err != nil {
			return fail(fmt.Errorf("%s: %w", filepath.Base(f.Source), err))
		}
		if f.Method != "existing" && method != f.Method {
			if err := s.Store.SetSwapFileMethod(ctx, swapID, f.Dest, method); err != nil {
				return fail(err)
			}
		}
		if err := s.step("temp", i); err != nil {
			return fail(err)
		}
	}
	for _, f := range files {
		dev, ino, err := library.FileID(f.Temp)
		if err != nil {
			return fail(fmt.Errorf("device and inode of %s: %w", f.Temp, err))
		}
		idents[f.Dest] = store.FileIdent{Dev: dev, Ino: ino}
	}
	methods := map[string]int{}
	done := g
	oldIDList := make([]int64, len(old))
	for i, o := range old {
		oldIDList[i] = o.ID
	}
	sw, err := s.Store.Swap(ctx, swapID)
	if err != nil {
		return fail(err)
	}
	for _, f := range sw.Files {
		methods[f.Method]++
	}
	done.State, done.Note = store.GrabImported, importNote(len(files), methods)
	if opts.state != "" {
		done.State = opts.state
	}
	done.Note += opts.note
	kind := EventImported
	if opts.event != "" {
		kind = opts.event
	}
	err = s.Store.CommitSwap(ctx, swapID, idents, oldIDList, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, done); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: kind, Message: "importato: " + g.Title + " (" + done.Note + ")"}); err != nil {
			return err
		}
		if opts.extra != nil {
			return opts.extra(tx)
		}
		return nil
	})
	if err != nil {
		return fail(err)
	}
	g = done
	if err := s.step("commit", 0); err != nil {
		return g, "scambio interrotto"
	}

	// After the point of no return: nothing is undone; what fails here is
	// finished by recoverSwaps at the next round.
	sw, err = s.Store.Swap(ctx, swapID)
	if err == nil {
		err = s.swapForward(ctx, sw, log)
	}
	var st *swapStopped
	switch {
	case err == nil:
	case errors.As(err, &st):
		return g, "scambio interrotto"
	default:
		log.Error("swap committed but not finished: the next round goes on", "err", err)
		g = s.grabNow(ctx, g)
	}
	if err == nil && len(oldIDList) > 0 {
		log.Info("library swap done", "grab", g.ID, "old_grabs", oldIDList, "files", len(files), "removed", len(removalOf(sw)))
	}
	for _, f := range files {
		log.Info("file imported", "source", f.Source, "dest", f.Dest, "method", f.Method)
	}
	return g, g.Note
}

// grabNow reads g from the database (it may have changed under a swap).
func (s *Service) grabNow(ctx context.Context, g store.Grab) store.Grab {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return g
	}
	for _, n := range grabs {
		if n.ID == g.ID {
			return n
		}
	}
	return g
}

// undoPlacing goes back on a swap in state placing: the temporary files and
// their ".partial" go, then the journal. Safe to run twice. committed is true
// when the journal turned out to be committed: nothing is touched then.
func (s *Service) undoPlacing(ctx context.Context, swapID int64, log *slog.Logger) (committed bool, err error) {
	sw, err := s.Store.Swap(ctx, swapID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if sw.State != store.SwapPlacing {
		return true, nil
	}
	for i, f := range sw.Files {
		root := s.rootOf(f.Dest)
		if root == "" {
			return false, fmt.Errorf("%s: fuori dalla libreria", f.Dest)
		}
		if err := library.RemoveTemp(root, f.Temp); err != nil {
			return false, err
		}
		if err := s.step("back", i); err != nil {
			return false, err
		}
	}
	if err := s.Store.FinishSwap(ctx, swapID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	return false, s.step("backfinish", 0)
}

// removalOf is the old files of a swap to remove: the old ones minus every
// new dest, never the reverse.
func removalOf(sw store.Swap) []string {
	var out []string
	for _, o := range sw.Old {
		if !slices.ContainsFunc(sw.Files, func(f store.SwapFile) bool { return filepath.Clean(f.Dest) == filepath.Clean(o) }) && !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	return out
}

// swapForward completes a committed swap: each temporary file onto its dest,
// then the old files that are no longer wanted, then the journal. Every step
// can be redone; files are told apart by device and inode, never by name.
func (s *Service) swapForward(ctx context.Context, sw store.Swap, log *slog.Logger) error {
	for i, f := range sw.Files {
		root := s.rootOf(f.Dest)
		if root == "" || !library.Inside(root, f.Temp) {
			return fmt.Errorf("%s: fuori dalla libreria", f.Dest)
		}
		if err := s.placeNew(ctx, sw, f, root, log); err != nil {
			return err
		}
		if err := s.step("swap", i); err != nil {
			return err
		}
	}
	for i, p := range removalOf(sw) {
		root := s.rootOf(p)
		if root == "" {
			return fmt.Errorf("%s: fuori dalla libreria", p)
		}
		if err := library.Remove(root, p); err != nil {
			return err
		}
		library.PruneDirs(root, filepath.Dir(p))
		if err := s.step("remove", i); err != nil {
			return err
		}
	}
	if err := s.Store.FinishSwap(ctx, sw.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return s.step("finish", 0)
}

// placeNew puts one new file of a committed swap at its dest.
func (s *Service) placeNew(ctx context.Context, sw store.Swap, f store.SwapFile, root string, log *slog.Logger) error {
	// A temporary file that is there is the new one: the journal says so
	// from now on, so that the dest can be recognised once it is renamed.
	if dev, ino, err := library.FileID(f.Temp); err == nil && (dev != f.Dev || ino != f.Ino) {
		if err := s.Store.SetSwapFileIdent(ctx, sw.ID, f.Dest, store.FileIdent{Dev: dev, Ino: ino}); err != nil {
			return err
		}
		f.Dev, f.Ino = dev, ino
	}
	err := library.Swap(root, f.Temp, f.Dest, sw.Old)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, library.ErrExists):
		return s.swapStuck(ctx, sw, fmt.Sprintf("%s è occupato da un altro file", f.Dest), log)
	case !errors.Is(err, library.ErrTempMissing):
		return err
	}
	// No temporary file: already renamed (the dest is the file of the
	// journal), or lost.
	same, err := library.SameFileID(f.Dest, f.Dev, f.Ino)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if same {
		return nil
	}
	if _, err := os.Stat(f.Source); err != nil {
		return s.swapStuck(ctx, sw, fmt.Sprintf("manca il file da mettere in %s e anche il suo originale", f.Dest), log)
	}
	if _, err := s.Library.PlaceTemp(root, f.Source, f.Temp); err != nil {
		return err
	}
	dev, ino, err := library.FileID(f.Temp)
	if err != nil {
		return err
	}
	if err := s.Store.SetSwapFileIdent(ctx, sw.ID, f.Dest, store.FileIdent{Dev: dev, Ino: ino}); err != nil {
		return err
	}
	if err := library.Swap(root, f.Temp, f.Dest, sw.Old); err != nil {
		if errors.Is(err, library.ErrExists) {
			return s.swapStuck(ctx, sw, fmt.Sprintf("%s è occupato da un altro file", f.Dest), log)
		}
		return err
	}
	return nil
}

// swapStuck marks the new grab of a committed swap that cannot go on:
// import_failed with a note and an event (once), the journal stays, and the
// swap is looked at again at every round.
func (s *Service) swapStuck(ctx context.Context, sw store.Swap, why string, log *slog.Logger) error {
	grabs, err := s.Store.Grabs(ctx, sw.RequestID)
	if err != nil {
		return err
	}
	for _, g := range grabs {
		if g.ID != sw.NewGrabID || g.State == store.GrabImportFailed {
			continue
		}
		g.State, g.Note = store.GrabImportFailed, swapStuckNote+" ("+why+")"
		log.Error("swap stuck", "grab", g.ID, "why", why)
		if err := s.Store.UpdateGrab(ctx, g); err != nil {
			return err
		}
		s.event(ctx, g, EventImportErr, g.Note+": "+g.Title, false)
	}
	return errSwapStuck
}

// recoverSwaps resumes, at every round of the monitor before anything else,
// the swaps cut halfway: a journal in state placing goes back (temporary
// files away, old files untouched, the new grab left to be imported again),
// one in state committed goes forward. Each is taken under the lock of its
// request (one held: the next round); no network. A failure is logged and
// the journal stays for the next round; only a database error or a test cut
// is returned.
func (s *Service) recoverSwaps(ctx context.Context) error {
	if s.Library == nil {
		return nil
	}
	sws, err := s.Store.ListSwaps(ctx)
	if err != nil {
		return err
	}
	for _, sw := range sws {
		unlock, ok := s.Store.RequestLocks().TryLock(sw.RequestID)
		if !ok {
			continue
		}
		err := s.recoverSwap(ctx, sw.ID)
		unlock()
		var st *swapStopped
		if errors.As(err, &st) {
			return err
		}
	}
	return nil
}

// recoverSwap resumes one swap, read again under the lock.
func (s *Service) recoverSwap(ctx context.Context, id int64) error {
	sw, err := s.Store.Swap(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	log := s.log().With("request", sw.RequestID, "grab", sw.NewGrabID, "swap", id)
	if err != nil {
		log.Warn("swap journal not read: tried again at the next round", "err", err)
		return nil
	}
	switch sw.State {
	case store.SwapPlacing:
		log.Warn("swap cut before its commit: going back")
		_, err = s.undoPlacing(ctx, id, log)
	case store.SwapCommitted:
		log.Warn("swap cut after its commit: going on")
		err = s.swapForward(ctx, sw, log)
	}
	var st *swapStopped
	switch {
	case err == nil, errors.Is(err, errSwapStuck):
	case errors.As(err, &st):
		return err
	default:
		log.Warn("swap not resumed: tried again at the next round", "err", err)
	}
	return nil
}
