package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Chooser is who chose the release that is about to be sent. The zero value is
// the program: a caller that says nothing is refused on a title by hand.
type Chooser int

const (
	ByProgram Chooser = iota
	ByPerson
)

// ErrChoiceByHand refuses a release chosen by the program for a title whose
// releases the person chooses (message 684).
var ErrChoiceByHand = &UserError{errors.New("per questo titolo la release la scegli tu: Eminenza non ne manda una da sola")}

// ResultToChoose is the last result of a search that found something for the
// person to choose: the next one is after ToChooseEvery at least.
const (
	ResultToChoose = "to_choose"
	ToChooseEvery  = 24 * time.Hour
)

// missingByHandNote is the note of a download of a title by hand whose torrent
// is gone: its release can be chosen again too (canComeBack, AsksToChooseAgain).
const missingByHandNote = "non è più fra i download: la scelta è tua, puoi scegliere di nuovo questa release o un'altra"

// byHandAltWhy is why a blocked download of a title by hand is not replaced.
const byHandAltWhy = "la scelta è tua: puoi scegliere un'altra release"

// mayChoose reports whether by may choose a release for a request, as the
// database says it now: the caller holds the lock of the request.
func (s *Service) mayChoose(ctx context.Context, requestID int64, by Chooser) error {
	if by == ByPerson {
		return nil
	}
	req, err := s.Store.Request(ctx, requestID)
	if err != nil {
		return fmt.Errorf("read who chooses the releases of request %d: %w", requestID, err)
	}
	if req.ByHand {
		return ErrChoiceByHand
	}
	return nil
}

// handOver is the one place that gives a torrent to the downloader
// (TestOnePlaceSendsTorrents), after mayChoose.
func (s *Service) handOver(ctx context.Context, requestID int64, by Chooser, opts download.AddOptions) error {
	if err := s.mayChoose(ctx, requestID, by); err != nil {
		return err
	}
	return s.Torrents.Add(ctx, opts)
}

// WithChoice says who chooses the releases of a new request, instead of the
// settings; SetByHand changes it after.
func WithChoice(byHand bool) CreateOption {
	return func(f *createFlags) { f.byHand = &byHand }
}

// choiceOfNew is who chooses the releases of a request made now.
func (s *Service) choiceOfNew(ctx context.Context, flags createFlags) (bool, error) {
	switch {
	case flags.byHand != nil:
		return *flags.byHand, nil
	case s.ReleaseByHand == nil:
		return false, nil
	}
	byHand, err := s.ReleaseByHand(ctx)
	if err != nil {
		return false, fmt.Errorf("read who chooses the releases: %w", err)
	}
	return byHand, nil
}

// SetByHand changes who chooses the releases of a request, under its lock (ctx
// limits the wait). To the person nothing stops and nothing goes; back to the
// program what was to be chosen is searched at the next round.
func (s *Service) SetByHand(ctx context.Context, id int64, byHand bool) (store.Request, error) {
	unlock, err := s.Store.RequestLocks().Lock(ctx, id)
	if err != nil {
		return store.Request{}, err
	}
	defer unlock()
	req, err := s.Store.Request(ctx, id)
	if err != nil {
		return req, err
	}
	// What there is to choose now, whatever its last search was: one of the
	// person (ResearchItem) leaves the row of the schedule as it is.
	toChoose, err := s.ToChoose(ctx, req)
	if err != nil {
		return req, err
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		req, err := tx.Request(ctx, id)
		if err != nil || req.ByHand == byHand {
			return err
		}
		if err := tx.SetByHand(ctx, id, byHand); err != nil {
			return err
		}
		if !byHand {
			if err := tx.DueAgain(ctx, id, s.now(), func(sc store.Schedule) bool {
				_, choose := toChoose[ItemKey{sc.Season, sc.Episode}]
				return choose || sc.LastResult == ResultToChoose
			}); err != nil {
				return err
			}
			if err := choiceNotesGone(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return req, err
	}
	req, err = s.Store.Request(ctx, id)
	s.Wake() // the monitor says again what a blocked download waits for
	return req, err
}

// backToProgramNote is the note of an item that was to be chosen, when the
// program chooses again.
const backToProgramNote = "scelta di nuovo automatica: si cerca al prossimo giro"

// choiceNotesGone rewrites the notes that ask to choose a release.
func choiceNotesGone(ctx context.Context, tx *store.Store, id int64) error {
	items, err := tx.Items(ctx, id)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.State == store.StateSent || !strings.Contains(it.Note, chooseOne) && !strings.Contains(it.Note, episodesToChooseText) {
			continue
		}
		if err := tx.SetItem(ctx, id, it.Season, it.Episode, it.State, backToProgramNote); err != nil {
			return err
		}
	}
	return nil
}

// What the notes of an item to choose have in common (choiceNotesGone).
const (
	chooseOne            = ": scegline una"
	episodesToChooseText = " da scegliere, "
)

// episodesToChooseNote is the note of a season with n episodes to choose.
func episodesToChooseNote(n, have, all int) string {
	return fmt.Sprintf("%d puntat%s%s%d di %d inviate", n, plural(n, "a", "e"), episodesToChooseText, have, all)
}

// toChooseNote is the note of a season not all sent with something to choose: its
// episodes, by their last searches, or else its pack; "" when there is nothing,
// as for a title of the program.
func (r *run) toChooseNote(ctx context.Context, season, have, all int) string {
	if !r.req.ByHand {
		return ""
	}
	m, err := r.ToChoose(ctx, r.req)
	if err != nil {
		r.log().Error("releases to choose not counted", "request", r.req.ID, "season", season, "err", err)
	}
	n := 0
	for k := range m {
		if k.Season == season && k.Episode > 0 {
			n++
		}
	}
	if n > 0 {
		return episodesToChooseNote(n, have, all)
	}
	if c, ok := m[ItemKey{season, 0}]; ok {
		return c.Note()
	}
	return ""
}

// ItemKey is an item of a request: (0, 0) a movie, (n, 0) a season.
type ItemKey struct{ Season, Episode int }

// Choice is what the last search of an item left to choose from.
type Choice struct {
	Found, Fit int
	At         time.Time
}

// ToChoose are the items of a request to choose a release for («Da
// scegliere»): of a title by hand, not sent, with a release that fits in the
// last search. Never saved: it is true at once when the choice changes.
func (s *Service) ToChoose(ctx context.Context, req store.Request) (map[ItemKey]Choice, error) {
	out := map[ItemKey]Choice{}
	if !req.ByHand {
		return out, nil
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	sent := map[ItemKey]bool{}
	for _, it := range items {
		if it.State == store.StateSent {
			sent[ItemKey{it.Season, it.Episode}] = true
		}
	}
	gone := goneFor{req: req} // read once for the request: the library asks every few seconds
	for _, it := range items {
		k := ItemKey{it.Season, it.Episode}
		if sent[k] || it.Season > 0 && sent[ItemKey{it.Season, 0}] {
			continue
		}
		c, err := s.choiceWith(ctx, req.ID, it.Season, it.Episode, &gone)
		if err != nil {
			return nil, err
		}
		if c.Fit > 0 {
			out[k] = c
		}
	}
	return out, nil
}

// ToChooseTotal adds up the items of ToChoose.
func ToChooseTotal(m map[ItemKey]Choice) (total Choice) {
	for _, c := range m {
		total.Found, total.Fit = total.Found+c.Found, total.Fit+c.Fit
		if c.At.After(total.At) {
			total.At = c.At
		}
	}
	return total
}

// choiceOf counts the releases of the saved search of an item: those that fit
// are accepted, not discarded and not of a download already.
func (s *Service) choiceOf(ctx context.Context, id int64, season, episode int) (c Choice, err error) {
	req, err := s.Store.Request(ctx, id)
	if err != nil {
		return c, err
	}
	return s.choiceWith(ctx, id, season, episode, &goneFor{req: req})
}

// goneFor are the releases of req that are not to be chosen: discarded, and of a
// download already, unless its torrent is gone (it can be chosen again). most is
// its maximum resolution. Read at the first item.
type goneFor struct {
	req            store.Request
	most           int
	grabs          []store.Grab
	known, grabbed map[string]bool
}

func (g *goneFor) read(ctx context.Context, s *Service) error {
	if g.grabbed != nil {
		return nil
	}
	most, err := s.maxFor(ctx, g.req)
	if err != nil {
		return err
	}
	known, err := s.Store.Discarded(ctx, g.req.ID)
	if err != nil {
		return err
	}
	grabs, err := s.Store.Grabs(ctx, g.req.ID)
	if err != nil {
		return err
	}
	g.most, g.grabs, g.known, g.grabbed = most, grabs, known, map[string]bool{}
	for _, gr := range grabs {
		if gr.State == store.GrabMissing {
			continue
		}
		g.grabbed[gr.ReleaseID] = true
		for _, h := range gr.IDs() {
			g.grabbed[h] = true
		}
	}
	return nil
}

func (s *Service) choiceWith(ctx context.Context, id int64, season, episode int, gone *goneFor) (c Choice, err error) {
	found, err := s.Store.Found(ctx, id, season, episode)
	if err != nil {
		return c, err
	}
	if err := gone.read(ctx, s); err != nil {
		return c, err
	}
	// The packs of other seasons that a season with nothing can take: the list
	// has them first (FoundWithOwn).
	var own []store.FoundRelease
	if season > 0 && episode == 0 && !slices.ContainsFunc(gone.grabs, func(g store.Grab) bool { return g.Season == season && g.State != store.GrabReplaced }) {
		own = slices.DeleteFunc(ownPacks(gone.grabs, id, season), func(f store.FoundRelease) bool {
			return seasonHadTorrent(gone.grabs, season, store.Grab{ReleaseID: f.ReleaseID, InfoHash: f.InfoHash}) // it went for it
		})
		found = withOwn(own, found)
	}
	if len(found) == 0 {
		return c, nil
	}
	found = OverMax(found, gone.most, gone.req)
	c.Found, c.At = len(found), found[0].FoundAt
	for i, f := range found {
		if f.Status == store.FoundAccepted && !knownRelease(gone.known, f) && (i < len(own) || !knownRelease(gone.grabbed, f)) {
			c.Fit++
		}
	}
	return c, nil
}

// Note says what there is to choose from.
func (c Choice) Note() string {
	return fmt.Sprintf("%d release trovat%s, %d adatt%s"+chooseOne, c.Found, plural(c.Found, "a", "e"), c.Fit, plural(c.Fit, "a", "e"))
}

// leftToChoose is the lookup of an item whose release the person chooses:
// nothing is picked, dry run or not.
func (r *run) leftToChoose(ctx context.Context, l lookup, season, episode int) lookup {
	c, err := r.choiceOf(ctx, r.req.ID, season, episode)
	if err != nil {
		l.searchErr = err
		return l
	}
	l.pick, l.sendErr, l.tries, l.byHand, l.choice = nil, nil, sendTries{}, true, c
	return l
}

// seasonToChoose writes the state of a season with a pack to choose.
func (r *run) seasonToChoose(ctx context.Context, o Outcome, number int, c Choice) (Outcome, error) {
	state := store.StateNotFound
	if len(r.sentEpisodes(number)) > 0 {
		state = store.StatePartial
	}
	o = r.finish(ctx, o, number, state, c.Note())
	o.ToChoose = c.Fit
	return o, nil
}

// seasonTurnedByHand is the outcome of a season whose title became by hand while
// the file of a release of the program was fetched: nothing was sent.
func (r *run) seasonTurnedByHand(ctx context.Context, number int) (Outcome, error) {
	o := Outcome{Season: number}
	c, err := r.choiceOf(ctx, r.req.ID, number, 0)
	if err != nil {
		return o, err
	}
	if c.Fit > 0 {
		return r.seasonToChoose(ctx, o, number, c)
	}
	o.State, o.Note = store.StateNotFound, ErrChoiceByHand.Error()
	for _, it := range r.items {
		if it.Season == number && it.Episode == 0 {
			o.State = it.State // as it was
		}
	}
	return o, nil
}

// refusedByHand turns the refusal of a release of the program, for a title that
// became by hand while it was searched, into what a search by hand gives.
func (s *Service) refusedByHand(ctx context.Context, res ItemResult, err error) (ItemResult, error) {
	if !errors.Is(err, ErrChoiceByHand) {
		return res, err
	}
	c, cerr := s.choiceOf(ctx, res.Request.ID, res.Season, res.Episode)
	if cerr != nil {
		return res, cerr
	}
	res.Request.ByHand = true
	res.Status, res.Pick, res.Err, res.Silence, res.ToChoose = ItemNotFound, nil, nil, nil, c.Fit
	res.Note = cmp.Or(map[bool]string{true: c.Note()}[c.Fit > 0], ErrChoiceByHand.Error())
	return res, nil
}
