package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A release larger than what is searched (message 540): the search of an
// episode may find the pack of its season, and the pack is a download of the
// season, not of that episode. What a pack turns out not to hold is searched
// again once it is imported.

// errGivesNothing is why a release is not sent: its torrent is a download of
// the request already, and that download does not give the item searched (a
// held pack, or one imported without this episode).
var errGivesNothing = errors.New("the release is a download that does not give the item")

// errSeasonNotOver is why the pack of a season not over is not sent for one
// of its episodes: what it holds is not known.
var errSeasonNotOver = errors.New("the pack of a season not over")

const (
	givesNothingNote  = "le release trovate sono già fra i download, ma non danno questa puntata: si riprova alla prossima ricerca"
	seasonNotOverNote = "c'è solo nel pacchetto della stagione, che non è ancora finita: si riprova alla prossima ricerca"
	// notGivenNote is the note of an episode searched again because the
	// download imported for it does not have it.
	notGivenNote = "da cercare di nuovo: il download importato non ha questa puntata"
)

// EventNotGiven is the event of the episodes a pack turned out not to have.
const EventNotGiven = "pack_lacks_episodes"

// leftForNow reports whether err leaves a release for this search only: it is
// not at fault, and the next one is tried.
func leftForNow(err error) bool {
	var space *spaceError
	return errors.As(err, &space) || slices.ContainsFunc([]error{errOtherEpisode, errGivesNothing, errSeasonNotOver, errTooLarge,
		errOneFileRelease, errFilesUnknown, errNotInside, errNamesUnread, errManyForOne}, func(why error) bool { return errors.Is(err, why) })
}

// isSeasonPack reports whether a release is the pack of one season.
func isSeasonPack(title string) bool {
	info := release.Parse(title)
	return info.SeasonPack() && !info.MultiSeason() && info.Season > 0
}

// byHand reports whether a person chose the download.
func byHand(g store.Grab) bool { return g.Method == MethodAdopted || g.Method == MethodManual }

// episodeOf is the episode a release found for the item (season, episode) is a
// download of: 0, the season, when it is the pack of the season.
func episodeOf(season, episode int, title string) int {
	if season > 0 && episode > 0 && isSeasonPack(title) {
		return 0
	}
	return episode
}

// sameRelease returns the download of the release r in the season, not
// replaced, by its ID or by its hash.
func sameRelease(grabs []store.Grab, season int, releaseID, hash string) *store.Grab {
	hash = strings.ToLower(hash)
	for i, g := range grabs {
		if g.Season == season && g.State != store.GrabReplaced && (g.ReleaseID == releaseID || hash != "" && grabHas(g, hash)) {
			return &grabs[i]
		}
	}
	return nil
}

// wrongItem reports whether g is a pack recorded as the download of one
// episode, as a search made it before message 540.
func wrongItem(g store.Grab) bool {
	return g.Season > 0 && g.Episode > 0 && !byHand(g) && g.State.Active() && g.State != store.GrabHeld && isSeasonPack(g.Title)
}

// rightItem records g, a pack still in download recorded as an episode, as
// the pack it is, with its season sent. The other downloads of the season are
// decided when it is complete (importOverlap).
func (s *Service) rightItem(ctx context.Context, g store.Grab, log *slog.Logger) (store.Grab, error) {
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.SetGrabEpisode(ctx, g.ID, 0); err != nil {
			return err
		}
		if err := tx.SetItem(ctx, g.RequestID, g.Season, 0, store.StateSent, "pacchetto stagione"); err != nil {
			return err
		}
		return tx.DropUnsentEpisodes(ctx, g.RequestID, g.Season)
	})
	if err != nil {
		return g, err
	}
	log.Info("pack recorded as the download of one episode: it is the one of the season", "episode", g.Episode)
	g.Episode = 0
	return g, nil
}

// lack is what a download was to give and does not have.
type lack struct {
	// short are the episodes no file of it holds: for a pack those still to
	// come out too, since it may be taken while the season is on the air; for a release that names its
	// episodes all of them, for it would hold by its title one still to come.
	short []int
	// lacked are those of short that no other download covers and nobody
	// searches yet, and coming those of the same that have not aired: not
	// searched now, but when they do.
	lacked, coming []int
}

// lackedBy is what the download g was to give that no file of items holds. The
// downloads of gone, about to go, cover nothing.
func lackedBy(ctx context.Context, st *store.Store, g store.Grab, items []library.Item, now time.Time, gone []store.Grab) (l lack, err error) {
	req, err := st.Request(ctx, g.RequestID)
	if err != nil {
		return l, err
	}
	eps, err := st.Episodes(ctx, g.RequestID)
	if err != nil {
		return l, err
	}
	grabs, err := st.Grabs(ctx, g.RequestID)
	if err != nil {
		return l, err
	}
	asked, err := st.Items(ctx, g.RequestID)
	if err != nil {
		return l, err
	}
	others := slices.DeleteFunc(grabs, func(o store.Grab) bool {
		return o.ID == g.ID || slices.ContainsFunc(gone, func(x store.Grab) bool { return x.ID == o.ID })
	})
	imports, err := importsIfPartial(ctx, st, others)
	if err != nil {
		return l, err
	}
	mine, cutoff := holdingOf(g), AiredCutoff(req, now)
	for _, e := range eps {
		coming := mine.whole && !EpisodeAired(e, cutoff) || stillToCome(eps, e, now)
		if e.Season != g.Season || e.Episode <= 0 || !mine.whole && !slices.Contains(mine.eps, e.Episode) ||
			slices.ContainsFunc(items, func(it library.Item) bool { return slices.Contains(it.Episodes, e.Episode) }) {
			continue
		}
		l.short = append(l.short, e.Episode)
		switch {
		case len(coveringGrabs(others, imports, targetOf(true, g.Season, []int{e.Episode}), "")) > 0:
		case searchedAlready(asked, g.Season, e.Episode):
			// Since its files were known (inside.go): told once.
		case coming && !seasonIsSent(asked, g.Season) && !sentAlone(asked, g.Season, e.Episode):
			// Searched when it airs, as the season is.
		case coming:
			l.coming = append(l.coming, e.Episode)
		default:
			l.lacked = append(l.lacked, e.Episode)
		}
	}
	return l, nil
}

// searchedAlready reports whether an episode has an item of its own that is
// searched: not sent, nor under a season that is.
func searchedAlready(items []store.Item, season, episode int) bool {
	return !seasonIsSent(items, season) && slices.ContainsFunc(items, func(it store.Item) bool {
		return it.Season == season && it.Episode == episode && it.State != store.StateSent
	})
}

// onlyItsFiles reports whether a download imported counts for the episodes of
// its files and for nothing else: any of a season, chosen by hand too (decided
// by the user, message 550). A pack of several seasons only when its files said
// those of this season (message 591): the other seasons are downloads of their
// own, and with names that do not say it the title counts.
func onlyItsFiles(g store.Grab) bool {
	return g.Season > 0 && (len(g.Gives) > 0 || !release.Parse(g.Title).MultiSeason())
}

// searchLacked makes partial a download just imported that does not hold every
// episode it was to give, and puts those nothing else holds back to search
// (searchLackedIn). A failure leaves it imported, as if it held them all.
func (s *Service) searchLacked(ctx context.Context, g store.Grab, items []library.Item, log *slog.Logger) store.Grab {
	l, err := lackedBy(ctx, s.Store, g, items, s.now(), nil)
	if err != nil {
		log.Error("episodes a pack does not have not read", "err", err)
		return g
	}
	if len(l.short) == 0 {
		return g
	}
	part := g
	part.State = store.GrabPartial
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if err := tx.UpdateGrab(ctx, part); err != nil {
			return err
		}
		return searchLackIn(ctx, tx, log, part, l, s.now())
	})
	if err != nil {
		log.Error("episodes a pack does not have not put back to search", "episodes", l.lacked, "err", err)
		return g
	}
	log.Info("the download imported does not have some episodes", "episodes", l.short, "searched_again", l.lacked, "when_they_air", l.coming)
	return part
}

// searchLackIn puts what the imported download g does not have back to search,
// in the transaction that saves it as partial. With only episodes still to
// come out the season is no more sent, so that they are searched as they air.
func searchLackIn(ctx context.Context, tx *store.Store, log *slog.Logger, g store.Grab, l lack, now time.Time) error {
	if err := reopenComing(ctx, tx, g, l.coming); err != nil {
		return err
	}
	switch {
	case len(l.lacked) > 0:
		return searchLackedIn(ctx, tx, log, g, l.lacked, now)
	case len(l.coming) > 0:
		return searchAgainIn(ctx, tx, log, g, nil, "", now)
	}
	return nil
}

// searchLackedIn puts the episodes the imported download g does not have back
// to search, in the transaction that saves it: g is partial (it holds the
// episodes of its files only), the season goes back to partial, and a request
// completed under it is open again. The episodes a download holds are sent, or
// they would be searched too.
func searchLackedIn(ctx context.Context, tx *store.Store, log *slog.Logger, g store.Grab, lacked []int, now time.Time) error {
	msg := fmt.Sprintf("il download non ha %s: %s da cercare: %s", episodesLabel(lacked), plural(len(lacked), "torna", "tornano"), g.Title)
	if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventNotGiven, Message: msg}); err != nil {
		return err
	}
	return searchAgainIn(ctx, tx, log, g, lacked, notGivenNote, now)
}

// searchGoneIn is searchLackedIn for a download that goes, already replaced in
// tx: its episodes that nothing holds now, none when it is of no show.
func searchGoneIn(ctx context.Context, tx *store.Store, log *slog.Logger, g store.Grab, note string, now time.Time) error {
	if g.Season <= 0 {
		return nil
	}
	l, err := lackedBy(ctx, tx, g, nil, now, nil)
	if err != nil {
		return err
	}
	if l.lacked, err = notInLibrary(ctx, tx, g, l.lacked); err != nil || len(l.lacked)+len(l.coming) == 0 {
		return err // with only some still to come the season is no more sent
	}
	if err := reopenComing(ctx, tx, g, l.coming); err != nil {
		return err
	}
	return searchAgainIn(ctx, tx, log, g, l.lacked, note, now)
}

// notInLibrary are the episodes eps of the season of g that no file of the
// library has: one that waits for the swap of its download has its own still.
func notInLibrary(ctx context.Context, st *store.Store, g store.Grab, eps []int) ([]int, error) {
	if len(eps) == 0 {
		return nil, nil
	}
	imports, err := st.Imports(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(eps), func(e int) bool {
		return slices.ContainsFunc(imports, func(im store.Import) bool {
			return im.Season == g.Season && slices.Contains(ImportedEpisodes(im), e)
		})
	}), nil
}

// searchAgainIn puts the episodes lacked of the season of g back to search,
// with note, and the ones a download holds to sent. Of a request that does not
// have the whole season only the episodes it asks for are touched.
func searchAgainIn(ctx context.Context, tx *store.Store, log *slog.Logger, g store.Grab, lacked []int, why string, now time.Time) error {
	items, err := tx.Items(ctx, g.RequestID)
	if err != nil {
		return err
	}
	asked := func(episode int) bool {
		return slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == g.Season && it.Episode == episode })
	}
	if !asked(0) {
		for _, e := range lacked {
			if !asked(e) {
				continue
			}
			if err := tx.SetItem(ctx, g.RequestID, g.Season, e, store.StateRequested, why); err != nil {
				return err
			}
		}
		return nil
	}
	req, err := tx.Request(ctx, g.RequestID)
	if err != nil {
		return err
	}
	eps, err := tx.Episodes(ctx, g.RequestID)
	if err != nil {
		return err
	}
	grabs, err := tx.Grabs(ctx, g.RequestID)
	if err != nil {
		return err
	}
	imports, err := tx.Imports(ctx, g.RequestID)
	if err != nil {
		return err
	}
	total, have := 0, 0
	for _, e := range eps {
		if e.Season != g.Season || e.Episode <= 0 {
			continue
		}
		total++
		state, note := store.StateRequested, why
		if !slices.Contains(lacked, e.Episode) {
			if !heldNow(grabs, imports, g.Season, e.Episode) {
				continue
			}
			state, note = store.StateSent, ""
			have++
		}
		if err := tx.SetItem(ctx, g.RequestID, g.Season, e.Episode, state, note); err != nil {
			return err
		}
	}
	state, text := store.StatePartial, fmt.Sprintf("%d di %d episodi inviati", have, total)
	if have == total {
		state, text = store.StateSent, "tutti gli episodi inviati"
	}
	if err := tx.SetItem(ctx, g.RequestID, g.Season, 0, state, text); err != nil || have == total {
		return err // all there: nothing to open the request again for
	}
	_, err = SettleCompleted(ctx, tx, log, req, now)
	return err
}

// episodesLabel is «la puntata 2», «le puntate 1-3 e 5».
func episodesLabel(eps []int) string {
	if len(eps) == 1 {
		return fmt.Sprintf("la puntata %d", eps[0])
	}
	text := episodeRanges(eps)
	if i := strings.LastIndex(text, ", "); i >= 0 {
		text = text[:i] + " e " + text[i+2:]
	}
	return "le puntate " + text
}
