package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A magnet says its files only once it is sent (message 552, 3). At the first
// round that knows them what looksInside decides for a .torrent is decided for
// it: one that gives nothing goes at once and the next release is tried. It is
// not discarded, since the other download may go; its files are remembered, and
// until a restart it is judged without being sent again. So goes a .torrent too,
// when its files have numbers only and TMDB does not say them (matchComing).

// EventMagnetLeft is the event of a magnet that went for what its files are.
const EventMagnetLeft = "magnet_left"

// EventLastChoice is the event of a pack sent as the last choice (Pick.last), or
// of a magnet kept because enough of them were left: it is not judged any more.
const EventLastChoice = "last_choice"

// lastChoiceText is its message.
func lastChoiceText(p *Pick) string {
	return "non si trova altro: prendo un pacchetto con " + lastWhy(p)
}

// keptMagnetText is the message of a magnet kept for the limit.
const keptMagnetText = "ne ho già lasciati altri, in un giorno, per i nomi dei file: questo pacchetto resta"

// lastWhy is what is wrong with the files of the last choice.
func lastWhy(p *Pick) string {
	if p.apart {
		return "numeri e titoli dei file di puntate diverse"
	}
	return "i nomi dei file che non dicono le puntate"
}

// magnetLeftNote begins the note of such a download.
const magnetLeftNote = "lasciato dopo aver visto i suoi file: "

// magnetsLeftLimit is how many magnets of a season are sent and left in
// magnetsLeftTime: after them none is sent whose files would have to be judged.
const (
	magnetsLeftLimit = 3
	magnetsLeftTime  = 24 * time.Hour
)

// leftMagnets are the events of the magnets of a request that went for what
// their files are, by grab: their releases may be sent again.
func (s *Service) leftMagnets(ctx context.Context, requestID int64) (map[int64][]store.Event, error) {
	events, err := s.Store.Events(ctx, requestID)
	if err != nil {
		return nil, err
	}
	out := map[int64][]store.Event{}
	for _, e := range events {
		if e.Kind == EventMagnetLeft {
			out[e.GrabID] = append(out[e.GrabID], e)
		}
	}
	return out, nil
}

// sentLast reports whether g was sent, this time, as the last choice: its files
// were known then, and nothing else was found. The memory of them goes with a
// restart (keepLayout), and this does not.
func (s *Service) sentLast(ctx context.Context, g store.Grab) (bool, error) {
	events, err := s.Store.Events(ctx, g.RequestID)
	return slices.ContainsFunc(events, func(e store.Event) bool {
		return e.Kind == EventLastChoice && e.GrabID == g.ID && !e.At.Before(g.SentAt)
	}), err
}

// magnetsLeft reports whether enough magnets of a season were sent and left
// lately.
func (s *Service) magnetsLeft(ctx context.Context, requestID int64, season int) (enough bool, err error) {
	left, err := s.leftMagnets(ctx, requestID)
	if err != nil || len(left) == 0 {
		return false, err
	}
	grabs, err := s.Store.Grabs(ctx, requestID)
	if err != nil {
		return false, err
	}
	n, since := 0, s.now().Add(-magnetsLeftTime)
	for _, g := range grabs {
		for _, e := range left[g.ID] {
			if g.Season == season && e.At.After(since) {
				n++
			}
		}
	}
	return n >= magnetsLeftLimit, nil
}

// looksAlone is looksInside for the pack of a season of which it touches
// nothing: what it has must be missing, and an import that would fail for the
// names of its files leaves the place to the next release, unless it is the
// last choice.
func (r *run) looksAlone(ctx context.Context, p *Pick, files []download.File) error {
	if p.Episode > 0 && files != nil && r.Library != nil && sameRelease(p.view.grabs, p.Season, p.Release.ID(), p.Release.InfoHash) == nil {
		// Of one alone only that its file has not the title of another.
		g := p.asGrab()
		g.RequestID, g.Quality = r.req.ID, p.Decision.Quality
		items, _, err := r.readItems(ctx, r.req, g, r.SavePath, files, false)
		if _, apart := isTitles(err); apart {
			return fmt.Errorf("%w: %w", errNamesUnread, err)
		}
		if err == nil && r.auto && slices.Contains(itemEpisodes(items), p.Episode) {
			if items, err = r.withoutComing(ctx, r.req.ID, p.Season, items); err != nil {
				return err
			}
			if !slices.Contains(itemEpisodes(items), p.Episode) {
				return errNotInside // in one file with one still to come: its import leaves it out
			}
		}
	}
	if p.Episode != 0 || files == nil || r.Library == nil || release.Parse(p.Release.Title).MultiSeason() ||
		sameRelease(p.view.grabs, p.Season, p.Release.ID(), p.Release.InfoHash) != nil {
		return nil
	}
	g := p.asGrab()
	g.RequestID, g.Quality = r.req.ID, p.Decision.Quality
	items, unread, err := r.readItems(ctx, r.req, g, r.SavePath, files, false)
	switch {
	case r.namesUnread(p, err) && !p.last:
		return fmt.Errorf("%w: %w", errNamesUnread, err)
	case err != nil, len(unread) > 0, len(p.view.out) == 0:
		return nil // absolute numbers, or a file that may be what is missing
	}
	if r.auto {
		if items, err = r.withoutComing(ctx, r.req.ID, p.Season, items); err != nil {
			return err
		}
	}
	if firstFree(p.view, slices.DeleteFunc(itemEpisodes(items), func(e int) bool { return !slices.Contains(p.view.out, e) })) == 0 {
		return errNotInside
	}
	return nil
}

// judgeMagnet takes the decision of looksInside for g, a magnet whose files t
// has just told: left reports whether it goes, and then g is closed. After a
// failure, or with no files yet, it is judged at the next round (again): what
// it has inside must not be written before.
func (s *Service) judgeMagnet(ctx context.Context, g store.Grab, t *download.Torrent, log *slog.Logger) (_ store.Grab, left, again bool) {
	if s.Library == nil || t == nil || t.Progress >= 1 || t.Invalid || t.Conflict || t.State == download.StateError ||
		g.Method != "magnet" && (g.Method != "torrent" || !s.notMatched(g.ReleaseID, g.InfoHash, nil)) ||
		len(g.Gives) > 0 || !onlyItsFiles(g) || g.State == store.GrabHeld || !g.State.Active() || g.Episode > 0 && len(GrabEpisodes(g)) < 2 || s.lookedInside(g, "") != "" {
		return g, false, false
	}
	switch err := s.mayChoose(ctx, g.RequestID, ByProgram); {
	case errors.Is(err, ErrChoiceByHand):
		return g, false, false // sent before the title was by hand: what is on its way stays
	case err != nil:
		log.Warn("who chooses the releases not read: the magnet is judged at the next round", "err", err)
		return g, false, true
	}
	files, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil {
		log.Warn("files of a magnet not read: it is judged at the next round", "err", err)
	}
	if err != nil || len(files) == 0 {
		return g, false, true
	}
	last, err := s.sentLast(ctx, g)
	if last {
		return g, false, false // judged before it was sent
	}
	var why error
	if err == nil {
		why, err = s.magnetFits(ctx, g, files, log)
	}
	if err == nil && why != nil {
		err = s.leaveMagnet(ctx, g, why, log)
	}
	if err != nil {
		log.Warn("files of a magnet not judged: they are looked at at the next round", "err", err)
		return g, false, true
	}
	if why == nil {
		return g, false, false
	}
	g.State, g.Note, g.RemovePending = store.GrabReplaced, magnetNote(why), true
	return g, true, false
}

// magnetNote is the note of a magnet left: what its files are, not that an
// episode is not found (leftNote).
func magnetNote(why error) string {
	text := "non serve per le puntate che mancano"
	_, apart := isTitles(why)
	switch {
	case apart:
		text = "i numeri e i titoli dei file sono di puntate diverse"
	case errors.Is(why, errNotInside):
		text = "non ha le puntate che mancano"
	case errors.Is(why, errNamesUnread), errors.Is(why, errFilesUnknown):
		text = "i nomi dei file non dicono le puntate"
	case errors.Is(why, errOtherEpisode):
		text = "ha puntate di un altro pacchetto in corso"
	case errors.Is(why, errOneFileRelease):
		text = "la puntata che manca è in un file solo con una da tenere"
	case errors.Is(why, errSeasonNotOver):
		text = "ha puntate non ancora uscite"
	case errors.Is(why, errManyForOne):
		text = "un suo file prenderebbe il posto di più file della libreria"
	}
	return magnetLeftNote + text
}

// magnetFits is why the magnet g, with files, is to go (leftForNow), nil when
// it stays.
func (s *Service) magnetFits(ctx context.Context, g store.Grab, files []download.File, log *slog.Logger) (why, err error) {
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	r := &run{Service: s, req: req, auto: true}
	v, err := r.viewOf(ctx, g.Season, g.ID)
	if err != nil {
		return nil, err
	}
	// What it is for is any missing episode of those its files say, whichever
	// one it gives; with none, one that it does not have.
	missing := func(eps []int) []int {
		return slices.DeleteFunc(slices.Clone(eps), func(e int) bool { return !slices.Contains(v.out, e) || len(v.holders([]int{e}, "")) > 0 })
	}
	var wants []int
	if items, _, err := s.readItems(ctx, req, g, s.SavePath, files, false); err == nil {
		wants = missing(itemEpisodes(items))
	}
	if len(wants) == 0 {
		if wants = missing(v.out); len(wants) == 0 {
			wants = []int{0}
			if len(v.out) > 0 {
				s.keepLayout(g.ReleaseID, g.InfoHash, files)
				return errNotInside, nil
			}
		}
		wants = wants[:1]
	}
	var p *Pick
	for _, want := range wants {
		p = &Pick{Season: g.Season, Episode: g.Episode, Decision: scoring.Decision{Quality: g.Quality},
			Release: indexer.Release{Title: g.Title, InfoHash: g.InfoHash, Size: g.Size, Indexer: g.Indexer}}
		if g.Episode == 0 {
			p.For = want
		} else if slices.Contains(GrabEpisodes(g), want) {
			p.Episode = want
		}
		if err := p.fitIn(v); errors.Is(err, errOtherEpisode) || errors.Is(err, errGivesNothing) {
			return nil, nil // what is there changed since it was sent: decided when it is complete
		}
		if why = r.looksInside(ctx, p, files); why == nil {
			return nil, nil
		}
	}
	switch {
	case !leftForNow(why):
		return nil, why
	case !p.fit.looks():
		if enough, err := s.magnetsLeft(ctx, g.RequestID, g.Season); err != nil {
			return nil, err
		} else if enough {
			// It stays, and waits for a person: written, or after a restart it
			// would be judged again and go, nearly complete maybe.
			return nil, s.Store.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventLastChoice, Message: keptMagnetText + ": " + g.Title})
		}
	}
	s.keepLayout(g.ReleaseID, g.InfoHash, files)
	return why, nil
}

// leaveMagnet closes g, whose files are not what is needed: its torrent goes as
// any replaced one, its release is not discarded, and what it was to give is
// searched again.
func (s *Service) leaveMagnet(ctx context.Context, g store.Grab, why error, log *slog.Logger) error {
	note := magnetNote(why)
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		o := g
		o.State, o.Note = store.GrabReplaced, note
		if err := tx.UpdateGrab(ctx, o); err != nil {
			return err
		}
		if err := tx.SetRemovePending(ctx, g.ID, true); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventMagnetLeft, Message: note + ": " + g.Title}); err != nil {
			return err
		}
		return searchGoneIn(ctx, tx, log, o, note, s.now())
	})
	if err != nil {
		return fmt.Errorf("close the magnet: %w", err)
	}
	log.Info("magnet left for what its files are, the next release is tried", "reason", why.Error())
	s.touch(g)
	return nil
}
