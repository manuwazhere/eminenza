package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A season asked for again whose pack of several seasons is still the
// download of another season of the request (message 388 §7, G2-7): the
// season was deleted, its grab with it, and the torrent stayed because the
// other seasons have it («tenuto: serve anche alla stagione …»). The season
// gets its grab on that torrent at once (method "existing"), with no search
// and nothing sent, and the monitor imports it as the other seasons: from
// the absolute map when the torrent has one.

// sharedPackStates are the states of a grab whose torrent a season asked
// for again can share: in the downloader and not blocked.
var sharedPackStates = []store.GrabState{store.GrabDownloading, store.GrabCompleted, store.GrabImported, store.GrabImportFailed}

// sharedPackOf returns a grab of another season of the request whose pack of
// several seasons holds season number too (by its name, or by the rows of
// the absolute map of its torrent).
func (r *run) sharedPackOf(ctx context.Context, number int) (store.Grab, bool, error) {
	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		return store.Grab{}, false, err
	}
	imports, err := r.Store.Imports(ctx, r.req.ID)
	if err != nil {
		return store.Grab{}, false, err
	}
	// By itself only a season with nothing is linked: one that has something
	// is, by hand (ownPacks).
	if slices.ContainsFunc(imports, func(im store.Import) bool { return im.Season == number }) ||
		slices.ContainsFunc(grabs, func(g store.Grab) bool { return g.Season == number && g.State != store.GrabReplaced }) {
		return store.Grab{}, false, nil
	}
	most, err := r.maxFor(ctx, r.req)
	if err != nil {
		return store.Grab{}, false, err
	}
	for _, g := range grabs {
		if r.req.ByHand && !ofThePerson(grabs, g) {
			continue // not a choice of theirs: offered in the list (ownPacks)
		}
		if most > 0 && int(release.Parse(g.Title).Quality.Resolution) > most {
			continue // not by itself: by hand, from the list
		}
		if g.Season == number || g.Season <= 0 || g.Episode != 0 || !slices.Contains(sharedPackStates, g.State) || seasonHadTorrent(grabs, number, g) {
			continue
		}
		if info := release.Parse(g.Title); info.MultiSeason() && slices.Contains(search.PackSeasons(info, regularSeasons(r.show)), number) {
			return g, true, nil
		}
		rows, _, err := r.Store.AbsoluteMap(ctx, r.req.ID, g.InfoHash)
		if err != nil {
			return store.Grab{}, false, err
		}
		if slices.ContainsFunc(rows, func(m store.MapRow) bool { return m.Season == number }) {
			return g, true, nil
		}
	}
	return store.Grab{}, false, nil
}

// ofThePerson reports whether a person chose the torrent of g, for its season or
// for another one.
func ofThePerson(grabs []store.Grab, g store.Grab) bool {
	return slices.ContainsFunc(grabs, func(o store.Grab) bool {
		return byHand(o) && o.State != store.GrabReplaced && grabHas(o, g.InfoHash)
	})
}

// sharedPack links season number to the pack of another season that holds
// it, when there is one and its torrent is still in the downloader. linked
// is false when there is none: the season is searched as always. The
// downloader is read with the lock of the request let go, as a search.
func (r *run) sharedPack(ctx context.Context, o Outcome, number int) (_ Outcome, linked bool, _ error) {
	if r.dry {
		return o, false, nil
	}
	g, ok, err := r.sharedPackOf(ctx, number)
	if err != nil || !ok {
		return o, false, err
	}
	if r.held.stopped() {
		return o, false, ErrSearchStopped
	}
	r.held.release()
	t, gerr := getTorrent(ctx, r.Torrents, g.IDs()...)
	var eps []int
	known := false
	if gerr == nil {
		eps, known = r.packGives(ctx, g, number, t)
	}
	if err := r.held.retake(context.WithoutCancel(ctx)); err != nil {
		return o, false, err
	}
	if r.held.stopped() {
		return o, false, ErrSearchStopped
	}
	if errors.Is(gerr, download.ErrNoTorrent) || errors.Is(gerr, download.ErrNotOurs) {
		r.log().Info("pack of another season no longer in the downloader: searching the season", "request", r.req.ID, "season", number, "hash", g.InfoHash)
		return o, false, nil
	}
	if gerr != nil {
		return o, false, fmt.Errorf("controllare il torrent del pacchetto %s: %w", g.Title, gerr)
	}
	if known && len(eps) == 0 {
		r.log().Info("the pack of another season does not have this one: searching it", "request", r.req.ID, "season", number, "hash", g.InfoHash)
		return o, false, nil
	}
	// What the run knew may have changed while the lock was let go.
	if err := r.reload(ctx); err != nil {
		return o, false, err
	}
	if r.seasonSent(number) {
		return o, false, ErrItemCovered
	}
	if _, still, err := r.sharedPackOf(ctx, number); err != nil {
		return o, false, err
	} else if !still {
		return o, false, nil
	}
	want := store.Grab{
		RequestID: r.req.ID, Season: number, ReleaseID: g.ReleaseID, InfoHash: g.InfoHash, ExtraHashes: g.ExtraHashes,
		Title: g.Title, Indexer: g.Indexer, Size: g.Size, Score: g.Score, Quality: g.Quality, Method: "existing",
	}
	ng, err := r.reserveGrab(ctx, want, targetOf(true, number, nil), func(ctx context.Context, tx *store.Store, ng store.Grab) error {
		if len(eps) == 0 {
			return nil // of a magnet, or names that do not say it: the title counts
		}
		return tx.SetGrabGives(ctx, ng.ID, eps)
	})
	if err != nil {
		return o, false, err
	}
	if err := r.Store.SetGrabState(ctx, ng.ID, store.GrabDownloading); err != nil {
		return o, false, err
	}
	note := "pacchetto serie già scaricato: " + g.Title
	if info := release.Parse(g.Title); info.MultiSeason() {
		note = PackNote(search.PackSeasons(info, regularSeasons(r.show))) + ", già fra i download"
	}
	if err := r.Store.DropUnsentEpisodes(ctx, r.req.ID, number); err != nil {
		r.log().Error("drop the episodes not sent under a pack", "request", r.req.ID, "season", number, "err", err)
	}
	r.Wake()
	r.log().Info("season linked to the pack another season has", "request", r.req.ID, "season", number, "grab", ng.ID, "hash", g.InfoHash)
	return r.finish(ctx, o, number, store.StateSent, note), true, nil
}

// seasonHadTorrent reports whether the season has, or had, the torrent of g as
// a download of its own: one that went for it is not taken again by itself.
func seasonHadTorrent(grabs []store.Grab, season int, g store.Grab) bool {
	return slices.ContainsFunc(grabs, func(o store.Grab) bool {
		return o.Season == season && (o.ReleaseID == g.ReleaseID || slices.ContainsFunc(o.IDs(), func(id string) bool { return grabHas(g, id) }))
	})
}

// packGives are the episodes of a season that the torrent t of g, the pack of
// another season, has inside. known is false when its files are not there yet
// or do not say it for sure: then the title counts.
func (s *Service) packGives(ctx context.Context, g store.Grab, season int, t download.Torrent) (eps []int, known bool) {
	if s.Library == nil {
		return nil, false
	}
	files, err := s.Torrents.Files(ctx, t.Hash)
	if err != nil || len(files) == 0 {
		return nil, false
	}
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return nil, false
	}
	g.Season, g.Episode, g.Gives = season, 0, nil
	return s.seasonInside(ctx, req, g, t.SavePath, files)
}

// seasonInside are the episodes the files have of the season of g, a pack of
// several seasons. None, and known, when every video says another season.
func (s *Service) seasonInside(ctx context.Context, req store.Request, g store.Grab, savePath string, files []download.File) (eps []int, known bool) {
	if _, how, err := s.mappedFiles(ctx, req.ID, g.InfoHash, savePath); err != nil || how != "" {
		return nil, false
	}
	if eps, why, err := s.episodesInside(ctx, req, g, savePath, files); err != nil {
		return nil, false
	} else if why == "" && len(eps) > 0 {
		return eps, true
	}
	all, err := libraryFiles(savePath, files, false)
	if err != nil {
		return nil, false
	}
	videos := library.Videos(all)
	for _, v := range videos {
		info := release.Parse(filepath.Base(v.Path))
		if info.Season <= 0 || info.Season == g.Season || info.MultiSeason() || len(info.Episodes) == 0 {
			return nil, false
		}
	}
	return nil, len(videos) > 0
}

// packLacksSeason is the note of the download of a season whose pack turned
// out not to have it.
const packLacksSeason = "il pacchetto non ha questa stagione: il torrent resta per le altre"

// saysItsNames reports whether g is a pack of several seasons, by its title or
// as the download of more than one, read by the names of its files and not by
// absolute numbers: what its season does not have is known, for a pack used for
// one season only too (message 593, 4).
func (s *Service) saysItsNames(ctx context.Context, g store.Grab, savePath string) bool {
	if g.Season <= 0 || g.Episode != 0 || !s.sharesTorrent(ctx, g) && !IsSeriesPack(g.Title) {
		return false
	}
	_, how, err := s.mappedFiles(ctx, g.RequestID, g.InfoHash, savePath)
	return err == nil && how == ""
}

// sharesTorrent reports whether the torrent of g is the download of another
// season of the request too.
func (s *Service) sharesTorrent(ctx context.Context, g store.Grab) bool {
	grabs, err := s.Store.Grabs(ctx, g.RequestID)
	return err == nil && slices.ContainsFunc(grabs, func(o store.Grab) bool {
		return o.Season > 0 && o.Season != g.Season && o.State != store.GrabReplaced && grabHas(o, g.InfoHash)
	})
}

// dropSeason ends g, the download of a season its pack does not have, while
// another season has something of the same torrent, which stays for that one.
// The season is searched again at once.
func (s *Service) dropSeason(ctx context.Context, g store.Grab, log *slog.Logger) store.Grab {
	done := false
	gone := g
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		grabs, err := tx.Grabs(ctx, g.RequestID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(grabs, func(o store.Grab) bool {
			return o.Season != g.Season && o.State != store.GrabReplaced && grabHas(o, g.InfoHash)
		}) {
			return nil // nobody else has it: the title counts, as before
		}
		done = true
		gone.State, gone.Note = store.GrabReplaced, packLacksSeason
		if err := tx.UpdateGrab(ctx, gone); err != nil {
			return err
		}
		if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: EventNotGiven,
			Message: fmt.Sprintf("il pacchetto non ha la stagione %d, che torna da cercare: %s", g.Season, g.Title)}); err != nil {
			return err
		}
		return settleSeasonIn(ctx, tx, log, g.RequestID, g.Season, notGivenNote, s.now())
	})
	if err != nil {
		log.Error("season its pack does not have not put back to search: tried again at the next round", "err", err)
		return g
	}
	if !done {
		return g
	}
	log.Info("the pack does not have the season: it is searched again")
	s.Wake()
	return gone
}

// linkItem links the season of res to the pack the request has, before it is
// searched or an earlier release is sent again (message 591, 2).
func (r *run) linkItem(ctx context.Context, res ItemResult) (ItemResult, bool, error) {
	if r.dry || !slices.ContainsFunc(r.items, func(it store.Item) bool { return it.Season == res.Season && it.Episode == 0 }) {
		return res, false, nil // of a request of some episodes, the season is not asked for
	}
	grabs, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		return res, false, err
	}
	if !slices.ContainsFunc(grabs, func(g store.Grab) bool {
		return g.Season > 0 && g.Season != res.Season && g.Episode == 0 && slices.Contains(sharedPackStates, g.State)
	}) {
		return res, false, nil // nothing to read TMDB for
	}
	if err := r.readShow(ctx); err != nil {
		return res, false, nil // the search tells it
	}
	_, linked, err := r.sharedPack(ctx, Outcome{Season: res.Season}, res.Season)
	if err != nil || !linked {
		return res, false, err
	}
	if grabs, err = r.Store.Grabs(ctx, r.req.ID); err != nil {
		return res, true, err
	}
	res.Status = ItemSent
	for i, g := range grabs {
		if g.Season == res.Season && g.State != store.GrabReplaced {
			res.Pick = &Pick{Season: res.Season, For: res.Episode, Grab: &grabs[i],
				Decision: scoring.Decision{ID: g.ReleaseID, Quality: g.Quality, Result: scoring.Result{Score: g.Score}},
				Release:  indexer.Release{Title: g.Title, Indexer: g.Indexer, Size: g.Size, InfoHash: g.InfoHash}}
		}
	}
	return res, true, nil
}

// OwnPackNote begins the note of a pack ownPacks offers to a season.
const OwnPackNote = "già fra i download, per "

// ownPacks are the packs the request has, by its grabs, for other seasons that say
// they have this one: the first of its releases, found by the search or not
// (message 591, 2). Those the season has already are not listed.
func ownPacks(grabs []store.Grab, requestID int64, season int) []store.FoundRelease {
	if season <= 0 {
		return nil
	}
	var out []store.FoundRelease
	for _, g := range grabs {
		info := release.Parse(g.Title)
		if g.Season <= 0 || g.Season == season || g.Episode != 0 || !slices.Contains(sharedPackStates, g.State) || !info.MultiSeason() ||
			!info.CompleteSeries && !slices.Contains(info.Seasons, season) ||
			slices.ContainsFunc(grabs, func(o store.Grab) bool {
				return o.Season == season && o.State != store.GrabReplaced && grabHas(o, g.InfoHash)
			}) {
			continue
		}
		if i := slices.IndexFunc(out, func(f store.FoundRelease) bool { return f.InfoHash == g.InfoHash }); i >= 0 {
			continue
		}
		var of []int
		for _, o := range grabs {
			if o.Season != season && o.State != store.GrabReplaced && grabHas(o, g.InfoHash) && !slices.Contains(of, o.Season) {
				of = append(of, o.Season)
			}
		}
		slices.Sort(of)
		out = append(out, store.FoundRelease{RequestID: requestID, Season: season, ReleaseID: g.ReleaseID, InfoHash: g.InfoHash, Title: g.Title,
			Indexers: g.Indexer, Size: g.Size, Score: g.Score, Quality: g.Quality, Status: store.FoundAccepted, FoundAt: g.SentAt,
			Note: OwnPackNote + search.UseLabel(of)})
	}
	return out
}

// FoundWithOwn is the saved search of an item with, before the others and for a
// season, the packs the request has that say they have it.
func FoundWithOwn(ctx context.Context, st *store.Store, requestID int64, season, episode int) ([]store.FoundRelease, error) {
	found, err := st.Found(ctx, requestID, season, episode)
	if err != nil || episode != 0 {
		return found, err
	}
	grabs, err := st.Grabs(ctx, requestID)
	if err != nil {
		return found, err
	}
	return withOwn(ownPacks(grabs, requestID, season), found), nil
}

// withOwn puts own, the packs of ownPacks, before the others of a saved search.
func withOwn(own, found []store.FoundRelease) []store.FoundRelease {
	if len(own) == 0 {
		return found
	}
	for i := range own {
		if len(found) > 0 {
			own[i].FoundAt = found[0].FoundAt // of the search, not of the download
		}
	}
	return append(slices.Clone(own), slices.DeleteFunc(found, func(f store.FoundRelease) bool {
		return slices.ContainsFunc(own, func(o store.FoundRelease) bool {
			return o.ReleaseID == f.ReleaseID || f.InfoHash != "" && strings.EqualFold(o.InfoHash, f.InfoHash)
		})
	})...)
}

// linkedElsewhere reports whether the request has a torrent for other seasons
// only: a pack of several seasons that tg may take too.
func linkedElsewhere(grabs []store.Grab, ids []string, tg AdoptTarget, except int64) (title string, ok bool) {
	if !tg.Pack() {
		return "", false
	}
	for _, g := range grabs {
		if g.ID == except || !slices.ContainsFunc(ids, func(id string) bool { return grabHas(g, strings.ToLower(id)) }) {
			continue
		}
		if g.Season == tg.Season || g.Season <= 0 || g.Episode != 0 || !release.Parse(g.Title).MultiSeason() {
			return "", false
		}
		title = g.Title
	}
	return title, title != ""
}
