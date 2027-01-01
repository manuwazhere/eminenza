package requests

import (
	"context"
	"errors"
	"fmt"
)

// A release found for an item still to be found may not be sendable now,
// because of what other downloads hold: that is not ErrItemCovered, which says
// that the item searched is done (message 531, 3). The release is left for
// this time only, never discarded, since the other download may go; the next
// one is tried. What can be sent, and in which order, is in choice.go.

// errOtherEpisode is why a pack is not sent: the season has another one, still
// to be decided.
var errOtherEpisode = errors.New("the season has another pack")

// otherEpisodeNote is the note of an item whose only releases are packs of a
// season that has one.
const otherEpisodeNote = "c'è solo in un pacchetto, e la stagione ne ha già uno da decidere: si riprova alla prossima ricerca"

// The notes of an episode found only in a larger release that is not taken.
const (
	tooLargeNote = "c'è solo in una release più grande, sopra il limite di dimensione: puoi sceglierla a mano"
	noSpaceNote  = "c'è solo in una release più grande (%s): non c'è abbastanza spazio, si riprova alla prossima ricerca"
)

// otherEpisodeAltNote is the same for the alternatives of a blocked download.
const otherEpisodeAltNote = "le alternative trovate non si possono prendere ora, per le puntate che ci sono già"

// leftNote is the note of an item whose releases were all left for this
// search (leftForNow), for the reason of the first.
func leftNote(why error) string {
	if e, ok := isTitles(why); ok {
		return fmt.Sprintf("c'è solo una release in cui il numero e il titolo sono di due puntate diverse (la %s ha il titolo della %s): puoi sceglierla a mano", numberLabel(e.out[0]), e.out[0].Label())
	}
	switch {
	case errors.Is(why, errGivesNothing):
		return givesNothingNote
	case errors.Is(why, errSeasonNotOver):
		return seasonNotOverNote
	case errors.Is(why, errTooLarge):
		return tooLargeNote
	case errors.Is(why, errOneFileRelease):
		return oneFileNote
	case errors.Is(why, errFilesUnknown):
		return filesUnknownNote
	case errors.Is(why, errNamesUnread):
		return namesUnreadNote
	case errors.Is(why, errManyForOne):
		return oneForManyNote
	case errors.Is(why, errNotInside):
		return notInsideNote
	}
	var space *spaceError
	if errors.As(why, &space) {
		return fmt.Sprintf(noSpaceNote, SizeText(space.size))
	}
	return otherEpisodeNote
}

// sendable returns how a pick fits its season (choice.go), and why it is to be
// left for this search (leftForNow) when it is, before its file is asked for.
// reserveFor looks again, in the transaction that records the grab.
func (r *run) sendable(ctx context.Context, p *Pick) error {
	if p.Season <= 0 {
		return nil
	}
	v, err := r.viewOf(ctx, p.Season, 0)
	if err != nil {
		return err
	}
	return r.fits(ctx, p, v)
}

// fits looks at the pick in v, with its files when they were read before.
func (r *run) fits(ctx context.Context, p *Pick, v *seasonView) error {
	if err := p.fitIn(v); err != nil {
		return err
	}
	if files, had := r.layoutKnown(p); had {
		return r.looksInside(ctx, p, files)
	}
	return nil
}

// fitIn looks at the pick in v.
func (p *Pick) fitIn(v *seasonView) (err error) {
	if p.overGap {
		over := *v
		over.overOK = true
		v = &over
	}
	p.view = v
	p.fit, err = v.fitOf(p.asGrab(), max(p.Episode, p.For))
	if err == nil && !p.overGap && (p.fit.overlaps || p.fit.apart || p.fit.airing) && p.Decision.OverLimit {
		err = errTooLarge // the limit of the search, lower for an animation
	}
	return err
}

// seasonOver reports whether every episode of a season has aired: as TMDB
// said in this run, else as saved.
func (r *run) seasonOver(ctx context.Context, season int) bool {
	sd, ok := r.seasons[season]
	if !ok {
		sd, ok = r.seasonFromDB(ctx, season)
	}
	return ok && sd.Complete(r.now())
}
