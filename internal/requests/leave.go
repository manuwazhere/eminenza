package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// An import that stops for what the files of its torrent are waits for a
// person, and its episodes do not wait with it (message 614). A download of a
// season chosen by the program is set aside (store.Grab.SetAside): it holds no
// episode any more, what nobody else has is searched at once, and its torrent
// stays where it is, with «Risolvi…». The brakes on what takes its place are in
// fitOf:
//
//   - never the same release, nor the same torrent from another site;
//   - a release of several episodes only once its files say which they are, so
//     that one that cannot be read is not followed by another;
//   - with setAsideLimit packs of the season set aside, no other pack.
//
// Of one episode setAsideLimit downloads are set aside too: the next one that
// stops keeps it and waits (message 616). One that a person chose again is
// theirs, and is never set aside.

// setAsideLimit is how many packs of a season may be set aside, after which only
// its episodes are searched, and how many downloads of the same episode.
const setAsideLimit = 2

const (
	// setAsideItemNote is the note of the episodes that are searched again.
	setAsideItemNote = "il download non si importa da solo: ne cerco un altro"
	// setAsideText is the message of the event (store.EventImportSetAside).
	setAsideText = "l'import è fermo per i suoi file: intanto le sue puntate si cercano"
	// allThereNote begins the note of one whose episodes have all come from
	// others, with the reason of the import after it.
	allThereNote = "le sue puntate ci sono già: puoi scartarlo"
)

// setAsidePacks counts the packs of a season that are set aside.
func setAsidePacks(grabs []store.Grab, season int) (n int) {
	for _, g := range grabs {
		if g.SetAside && g.Season == season && g.Episode == 0 {
			n++
		}
	}
	return n
}

// fullAside reports whether an episode of g, not a pack, has setAsideLimit
// downloads set aside already; one of several episodes counts for each of them.
func fullAside(grabs []store.Grab, g store.Grab) bool {
	return slices.ContainsFunc(GrabEpisodes(g), func(e int) bool {
		n := 0
		for _, o := range grabs {
			if o.SetAside && o.ID != g.ID && o.Season == g.Season && slices.Contains(GrabEpisodes(o), e) {
				n++
			}
		}
		return n >= setAsideLimit
	})
}

// OnlyEpisodes reports whether the episodes of a season are searched one by one
// and no pack: there is one they are searched under (EpisodesUnder), or
// setAsideLimit were set aside.
func OnlyEpisodes(grabs []store.Grab, season int) bool {
	return setAsidePacks(grabs, season) >= setAsideLimit ||
		slices.ContainsFunc(grabs, func(g store.Grab) bool { return g.Season == season && EpisodesUnder(g) })
}

// refuseSetAside is the error of a pick whose torrent, known only now that its
// file is here, is one set aside for its season.
func (r *run) refuseSetAside(ctx context.Context, p *Pick, rel indexer.Release, ids []string) error {
	if p.view == nil || p.Season <= 0 {
		return nil
	}
	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		return err
	}
	for _, g := range grabs {
		if g.SetAside && g.Season == p.Season && grabHas(g, ids...) {
			return fmt.Errorf("%w (%q is the torrent of %s, set aside)", errGivesNothing, rel.Title, g.Title)
		}
	}
	return nil
}

// ofItsFiles reports whether err, of the plan of the import of g, is of what the
// files of the torrent are: by its type, never by its text. Numbers with no
// season count once TMDB does not say them; seasons outside the request do not,
// they are a question and not a name that cannot be read.
func (s *Service) ofItsFiles(g store.Grab, err error) bool {
	var names *library.FilesError
	var match *library.MatchError
	if _, apart := isTitles(err); apart || errors.As(err, &names) || errors.As(err, &match) {
		return true
	}
	return err != nil && awaitsMatching(err.Error()) && awaitsConfirmation(g.Note)
}

// setAsideStuck is a step of every round: it sets aside the failed imports that
// are stopped for their files, those of before this rule too, and keeps the
// notes of those set aside. torrents are the ones of the round. What fails is
// for the next round.
func (s *Service) setAsideStuck(ctx context.Context, torrents []download.Torrent) {
	if s.Library == nil {
		return
	}
	failed, err := s.Store.FailedGrabs(ctx)
	if err != nil {
		s.log().Warn("failed imports not read: looked at at the next round", "err", err)
		return
	}
	for _, g := range failed {
		if g.Season <= 0 || byHand(g) || g.Method == MethodUpgrade {
			continue
		}
		step := s.setAside
		if g.SetAside {
			step = func(ctx context.Context, g store.Grab, _ []download.Torrent) error { return s.noteAllThere(ctx, g) }
		}
		if err := step(ctx, g, torrents); err != nil {
			s.log().Warn("failed import not looked at: tried again at the next round", "request", g.RequestID, "grab", g.ID, "err", err)
		}
	}
}

// setAside sets g aside when its import is stopped for its files. They are read
// without the lock of the request, and g again under it.
func (s *Service) setAside(ctx context.Context, g store.Grab, torrents []download.Torrent) error {
	t := findTorrent(torrents, g.IDs()...)
	if t == nil || t.Progress < 1 {
		return nil
	}
	if again, err := s.againByHand(ctx, g); err != nil || again {
		return err
	}
	if _, err := s.planImport(ctx, g, t); !s.ofItsFiles(g, err) {
		return nil
	}
	unlock, ok := s.Store.RequestLocks().TryLock(g.RequestID)
	if !ok {
		return nil // busy: at the next round
	}
	defer unlock()
	log := s.log().With("request", g.RequestID, "grab", g.ID, "title", g.Title)
	set := false
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		cur, err := tx.Grab(ctx, g.ID)
		if errors.Is(err, store.ErrNotFound) || err == nil && (cur.State != store.GrabImportFailed || cur.SetAside || !sameGrabRow(cur, g)) {
			return nil
		}
		if err != nil {
			return err
		}
		grabs, err := tx.Grabs(ctx, g.RequestID)
		if err != nil || fullAside(grabs, cur) {
			return err
		}
		// One that is to take the place of others, or has files in the library
		// already, is for a person as it is.
		saved, err := tx.Replacements(ctx, g.ID)
		if err != nil || len(saved) > 0 {
			return err
		}
		if has, err := tx.HasSwapForGrab(ctx, g.ID); err != nil || has {
			return err
		}
		imports, err := tx.Imports(ctx, g.RequestID)
		if err != nil || slices.ContainsFunc(imports, func(im store.Import) bool { return im.GrabID == g.ID }) {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: store.EventImportSetAside, Message: setAsideText + ": " + g.Title}); err != nil {
			return err
		}
		set = true
		return settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, setAsideItemNote, s.now())
	})
	if err == nil && set {
		log.Info("import stopped for its files: its episodes are searched, the torrent stays")
	}
	return err
}

// heldAgainIn sees to the episodes of g, no more a failed import, when it was set
// aside before: it holds them again, and they are not to be searched.
func heldAgainIn(ctx context.Context, tx *store.Store, log *slog.Logger, g store.Grab, now time.Time) error {
	if g.Season <= 0 {
		return nil
	}
	events, err := tx.Events(ctx, g.RequestID)
	if err != nil || !slices.ContainsFunc(events, func(e store.Event) bool {
		return e.GrabID == g.ID && e.Kind == store.EventImportSetAside
	}) {
		return err
	}
	return settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, setAsideItemNote, now)
}

// allThere reports whether the library has, from other downloads, every episode
// g is for: those that came out, for a pack.
func (s *Service) allThere(ctx context.Context, g store.Grab) (bool, error) {
	want := GrabEpisodes(g)
	if len(want) == 0 {
		eps, err := s.Store.Episodes(ctx, g.RequestID)
		if err != nil {
			return false, err
		}
		for _, e := range eps {
			if e.Season == g.Season && e.Episode > 0 && EpisodeAired(e, s.now()) {
				want = append(want, e.Episode)
			}
		}
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	return len(want) > 0 && !slices.ContainsFunc(want, func(e int) bool {
		return !slices.ContainsFunc(imports, func(im store.Import) bool {
			return im.GrabID != g.ID && im.Season == g.Season && slices.Contains(ImportedEpisodes(im), e)
		})
	}), nil
}

// noteAllThere keeps the note of g, set aside, with what the library has now.
func (s *Service) noteAllThere(ctx context.Context, g store.Grab) error {
	unlock, ok := s.Store.RequestLocks().TryLock(g.RequestID)
	if !ok {
		return nil
	}
	defer unlock()
	cur, err := s.Store.Grab(ctx, g.ID)
	if err != nil || !cur.SetAside {
		return err
	}
	there, err := s.allThere(ctx, cur)
	if err != nil {
		return err
	}
	note := cur.Note
	if why, ok := strings.CutPrefix(note, allThereNote+" ("); ok {
		note = strings.TrimSuffix(why, ")")
	}
	if there {
		note = allThereNote + " (" + note + ")"
	}
	if note == cur.Note {
		return nil
	}
	cur.Note = note
	return s.Store.UpdateGrab(ctx, cur)
}

// asideNow is what «Risolvi…» tells of g besides what its plan does, nothing for
// one that is not set aside.
func (s *Service) asideNow(ctx context.Context, g store.Grab) (a aside, err error) {
	if !g.SetAside {
		return a, nil
	}
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	if err != nil {
		return a, err
	}
	for _, o := range coveringGrabs(grabs, nil, targetOf(true, g.Season, GrabEpisodes(g)), g.ReleaseID) {
		if o.State.Active() {
			a.Coming = append(a.Coming, o)
		}
	}
	a.AllThere, err = s.allThere(ctx, g)
	return a, err
}
