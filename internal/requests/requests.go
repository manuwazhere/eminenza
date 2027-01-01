// Package requests runs the flow of a request: look the title up on TMDB,
// search the indexers, choose the best release and send it to qBittorrent.
//
// A movie is one search. A season of a show is downloaded as a season pack
// when the season is over and a pack within the size limit exists; otherwise
// episode by episode, for the episodes already aired. State is kept per
// season, and per episode when a season is downloaded episode by episode.
package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/keylock"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/runs"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/search"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Metadata is the part of the TMDB client the flow uses.
type Metadata interface {
	Movie(ctx context.Context, id int) (tmdb.Movie, error)
	Show(ctx context.Context, id int) (tmdb.Show, error)
	Season(ctx context.Context, id, number int) (tmdb.Season, error)
}

// Torrents is the part of the qBittorrent client the flow uses. The client
// is bound to the app's category: it only adds to it and lists it, and Get
// and Delete refuse torrents of other categories.
type Torrents interface {
	Add(ctx context.Context, opts download.AddOptions) error
	List(ctx context.Context) ([]download.Torrent, error)
	Files(ctx context.Context, hash string) ([]download.File, error)
	TorrentRemover
}

// Service runs requests. Everything about one request (deciding and
// sending, checking and importing, adopting) happens under the lock of that
// request; the searches on the indexers, the files fetched from them and the
// reads of TMDB of a run happen under no lock (run.search, run.unlocked).
type Service struct {
	Store      *store.Store
	TMDB       Metadata
	Indexer    indexer.Indexer
	Embedded   bool // only the integrated indexers search (INDEXERS=embedded): no error is of Prowlarr
	Torrents   Torrents
	Profile    *scoring.Profile
	NoYear     string            // ALLOW_NO_YEAR
	StallAfter time.Duration     // STALL_HOURS; DefaultStallAfter when 0
	CheckEvery time.Duration     // MONITOR_INTERVAL, to tell a restart from a time off (notLooked); DefaultCheckEvery when 0
	SendMaxAge time.Duration     // RETRY_SEND_MAX_AGE_HOURS: see resend; 0 = always search
	Library    *library.Importer // nil: completed downloads are not imported
	// SavePath is the downloader's SaveRoot (QBT_SAVE_PATH, the path as
	// qBittorrent sees it, or DOWNLOAD_DIR). It is compared with the save
	// path qBittorrent reports after a send, and is the root of the files a
	// replacement may delete; paths of downloaded files always come from
	// the downloader.
	SavePath string
	// AddedWait is how long to wait between reads of a just-sent torrent
	// that qBittorrent does not list yet; addedWait when nil.
	AddedWait []time.Duration
	Now       func() time.Time // time.Now when nil
	// Pace spaces the searches on the indexers (SEARCH_PAUSE); nil: no pause.
	Pace *Pacer
	// SendFailed is told of a send that failed after the grab (a torrent
	// whose files would land on another torrent's, found by the monitor):
	// the scheduler makes it a search that could not be done, for the items
	// of a season (episodes; 0 for the season pack or a film). Nil: none.
	SendFailed func(ctx context.Context, requestID int64, season int, episodes []int, note string)
	// PackNotFetched is told that the accepted packs of a season were found
	// and none could be fetched (the scheduler: Scheduler.PackNotFetched).
	// retrying: the pack is tried again at retryAt, from the saved list,
	// and the episodes wait; false: the tries are over (or there is no
	// scheduler), and the episodes are searched, as before.
	PackNotFetched func(ctx context.Context, requestID int64, season int, note string) (retryAt time.Time, retrying bool)
	Log            *slog.Logger // slog.Default() when nil

	// MaxResolution is the most resolution (1080 or 2160) taken by itself for a
	// movie or a show, as the settings are now (message 593); nil: no maximum.
	MaxResolution func(ctx context.Context, tv bool) (int, error)

	// ReleaseByHand: the person chooses the releases of a new request, as the
	// settings are now (RELEASE_CHOICE, message 684); nil: the program does.
	ReleaseByHand func(ctx context.Context) (bool, error)

	// MaxBitrate is the limit of a 1080p in H.264, in Mbit/s, as the settings
	// are now (MAX_BITRATE, message 644): 0 is no limit, set false the limits of
	// Profile; nil: those. Whoever looks at a limit asks profileNow.
	MaxBitrate func(ctx context.Context) (mbit float64, set bool, err error)

	// UpgradeMinFree is the free space, in bytes (GiB, as SizeText says them), that the automatic
	// replacement of a library item (D48, UpgradeItem) must leave after the
	// new release (AUTO_UPGRADE_MIN_FREE_GB); 0 means no guard, and the free
	// space is not even read.
	UpgradeMinFree int64
	// NoAutoUpgrade: AUTO_UPGRADE is off, UpgradeItem only looks for what the
	// quality of the title asks (retry.go).
	NoAutoUpgrade bool
	// Bands is the timing of the automatic searches of a kind of request: until
	// its daily band is over a release over the size limit waits for the indexers
	// that did not answer (silent.go). Nil: nothing waits.
	Bands func(kind string) schedule.Policy
	// FreeSpace reads the free space of a folder, in bytes: download.FreeSpace
	// when nil (a test replaces it).
	FreeSpace func(dir string) (int64, error)

	// checkMu keeps two rounds of Check from overlapping; everything about
	// one request is under the lock of that request (Store.RequestLocks; see
	// NOTES.md, the lock model).
	checkMu sync.Mutex
	// touched are the grabs a round of Check changed for other grabs than
	// the one it was looking at (a held pack that replaced the episodes of
	// its season): the round skips them. The search of a blocked download
	// (RefreshBlocked) and the first check of an adoption import too, without
	// checkMu and while a round goes on: it is under touchedMu, held for the
	// map alone and never while another lock is taken.
	touchedMu sync.Mutex
	touched   map[int64]bool
	working   working // Working
	// lost are the items the last round of Check found sent without a
	// download (reopenLost), as they were; under checkMu.
	lost map[lostItem]bool

	seenMu        sync.Mutex
	completedSeen map[int64]seenComplete // grab -> its hash and when the monitor first saw it complete
	// layouts are the files of the larger releases looked at (layout.go), by
	// release; under seenMu.
	layouts map[string][]download.File
	// inside is, by grab, the item and the episodes on TMDB with which its files
	// said nothing sure (inside.go): not read again until those change.
	inside map[int64]insideMark
	// unmatched are the releases in absolute numbering whose files TMDB does not
	// say by itself (matchComing), as layouts.
	unmatched map[string]bool
	looked    map[int64]bool // grabs this process looked at already (notLooked)
	wakeOnce  sync.Once
	wake      chan struct{}

	// titleLocks: the locks of the titles with no request (AdoptForTitle), by kind and TMDB id.
	titleLocks keylock.Locks

	warnMu sync.Mutex
	warned map[string]time.Time // indexer -> last warning that it is disabled

	// Copies reads in the background the hashes of the copies of the saved
	// searches (RunCopies, serve only); nil: they are not read.
	Copies *CopyQueue

	// Seeks is the queue of the alternatives of the blocked downloads
	// (RunSeeks, serve only); nil: Check fetches them itself before it returns.
	Seeks *SeekQueue

	seekMu  sync.Mutex
	seeking map[int64]bool   // grabs whose alternative is being fetched, or waits for its turn
	notHad  map[int64]notHad // grabs whose alternatives gave no file, and when

	// SeekRetry is SEARCH_RETRY_MINUTES: how long a blocked download whose
	// alternatives gave no file waits before they are asked for again
	// (DefaultSeekRetry when 0).
	SeekRetry time.Duration

	// FileTimeout and ItemFilesTimeout limit the files fetched by a run
	// (DefaultFileTimeout, DefaultItemFilesTimeout when 0).
	FileTimeout, ItemFilesTimeout time.Duration

	// swapStep, when set (tests only), is called after each step of a swap
	// (see swap.go); an error stops there, leaving disk and database as they
	// are, as a crash would.
	swapStep func(step string, n int) error

	// refillMu: one StartRefill at a time. refillSeen, by grab, is of the rounds
	// of Check, under checkMu (refill_run.go).
	refillMu    sync.Mutex
	refillSeen  map[int64]refillSeen
	refillRound int // the rounds of the monitor, for the time of refillSeen
	// refillStep, when set (tests only), is called at each step of a refill: an
	// error stops there, as a crash would.
	refillStep func(step string) error

	checkingMu   sync.Mutex
	checkingTold map[int64]bool // grab -> its replacement cut halfway was told waiting for a check (toldChecking)
	waitingTold  map[int64]bool // grab -> its replacement was told waiting for the metadata of the new torrent (toldWaiting)
}

// disabledWarnEvery is how often at most the log warns that Prowlarr disabled
// the same indexer.
const disabledWarnEvery = time.Hour

// warnDisabled reports whether the log should warn now that an indexer is
// disabled by Prowlarr, and notes that it did.
func (s *Service) warnDisabled(indexer string) bool {
	s.warnMu.Lock()
	defer s.warnMu.Unlock()
	now := s.now()
	if at, ok := s.warned[indexer]; ok && now.Sub(at) < disabledWarnEvery {
		return false
	}
	if s.warned == nil {
		s.warned = map[string]time.Time{}
	}
	s.warned[indexer] = now
	return true
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// CreateOption changes what Create stores.
type CreateOption func(*createFlags)

// createFlags are the options of Create.
type createFlags struct {
	followed bool
	// specialsOnly: a show with no season asked for, made only for the
	// specials a torrent adopted holds (the adoption for a title with no
	// request). Never set by Create: the form «Richiedi» keeps asking for a
	// season.
	specialsOnly bool
	// episodesOnly: the same for episodes of a season (not the specials): a
	// show with no season asked for, made for the episodes a torrent adopted
	// holds; its request has items of those episodes and none of the season.
	episodesOnly bool
	quality      int
	byHand       *bool // nil: as the settings say
}

// WithQuality is the quality chosen for the title (scoring.Quality1080 and
// Quality2160): of a new request only, Store.SetQuality changes it after.
func WithQuality(q int) CreateOption { return func(f *createFlags) { f.quality = q } }

// Follow keeps the show up to date over time: the seasons that TMDB lists
// from now on are taken on as they appear (shows only). It is the whole of
// following: a season asked for is always searched, followed or not.
func Follow() CreateOption { return func(f *createFlags) { f.followed = true } }

// ErrNotShow is returned when a movie is asked to be followed.
var ErrNotShow = errors.New("only shows can be followed")

// Create stores a request for a movie, or for the given seasons of a show,
// reading the details from TMDB. Asking again for a show adds the seasons it
// does not have yet; created is false then. With Follow, seasons may be
// empty: the request waits for the seasons to come.
func (s *Service) Create(ctx context.Context, kind tmdb.Kind, tmdbID int, seasons []int, opts ...CreateOption) (req store.Request, created bool, err error) {
	var flags createFlags
	for _, o := range opts {
		o(&flags)
	}
	r, items, seasons, err := s.requestToCreate(ctx, kind, tmdbID, seasons, flags)
	if err != nil {
		return store.Request{}, false, err
	}
	r.Quality = flags.quality
	switch kind {
	case tmdb.KindMovie:
		return s.Store.AddRequest(ctx, r, items)

	case tmdb.KindShow:
		// The completion of a request that was there, before the form
		// changes it: followed, it is settled against it (D53).
		var was time.Time
		prev, err := s.Store.RequestByTMDB(ctx, string(kind), tmdbID)
		if err == nil {
			was = prev.CompletedAt
		} else if !errors.Is(err, store.ErrNotFound) {
			return store.Request{}, false, err
		}
		req, created, err := s.Store.AddRequest(ctx, r, items)
		if err != nil {
			return req, created, err
		}
		// Followed from the form, as «Segui la serie» says it (R21e): the
		// event and the line in the log, only when the following changes
		// (a request not followed before, or followed from another season).
		var followed *store.Event
		if req.Followed && (created || !prev.Followed) {
			followed = &store.Event{RequestID: req.ID, Kind: EventFollowed, Message: followedMessage()}
		}
		if created && followed != nil {
			if err := s.Store.AddEvent(ctx, *followed); err != nil {
				return req, created, err
			}
		}
		if !created {
			// Seasons added to a request that was there: a new request is
			// read whole by the first round of the scheduler (its metadata
			// was never read), one that was there maybe never again.
			s.readNewSeasons(ctx, req, seasons)
			if flags.followed {
				// Followed from the form: settled at once by the rule
				// of the scheduler, as «Segui la serie» (D53). A season
				// added has nothing sent: it stays open.
				if req, err = s.settle(ctx, req.ID, was, followed); err != nil {
					return req, created, err
				}
			}
		}
		if followed != nil {
			s.log().Info("request followed", "request", req.ID, "title", req.Title, "seen_season", req.SeenSeason, "was_followed", !created && prev.Followed)
		}
		return req, created, nil
	}
	return store.Request{}, false, fmt.Errorf("invalid kind %q", kind)
}

// requestToCreate builds the request Create stores, and its items, reading
// the details from TMDB: the request as it would be made now, nothing
// stored. Create and the adoption of a torrent for a title with no
// request (PlanAdoptForTitle) both start here, so that they cannot differ.
func (s *Service) requestToCreate(ctx context.Context, kind tmdb.Kind, tmdbID int, seasons []int, flags createFlags) (r store.Request, items []store.Item, all []int, err error) {
	byHand, err := s.choiceOfNew(ctx, flags)
	if err != nil {
		return r, nil, nil, err
	}
	switch kind {
	case tmdb.KindMovie:
		if len(seasons) > 0 {
			return r, nil, nil, errors.New("seasons are for shows only")
		}
		if flags.followed {
			return r, nil, nil, ErrNotShow
		}
		m, err := s.TMDB.Movie(ctx, tmdbID)
		if err != nil {
			return r, nil, nil, err
		}
		r = requestOf(kind, m.Details, m.Runtime, 0)
		r.ByHand = byHand
		return r, []store.Item{{}}, nil, nil

	case tmdb.KindShow:
		if (flags.specialsOnly || flags.episodesOnly) && (len(seasons) > 0 || flags.followed) {
			return r, nil, nil, errors.New("a request of specials or episodes only has no season and is not followed")
		}
		if len(seasons) == 0 && !flags.followed && !flags.specialsOnly && !flags.episodesOnly {
			return r, nil, nil, errors.New("choose at least one season")
		}
		sh, err := s.TMDB.Show(ctx, tmdbID)
		if err != nil {
			return r, nil, nil, err
		}
		for _, n := range seasons {
			if !hasSeason(sh, n) {
				return r, nil, nil, fmt.Errorf("%q has no season %d", sh.Title, n)
			}
			if !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == n }) {
				items = append(items, store.Item{Season: n})
			}
		}
		r = requestOf(kind, sh.Details, sh.EpisodeRuntime, sh.TVDBID)
		r.ByHand = byHand
		if flags.followed {
			r.Followed, r.SeenSeason = true, s.seenNow(sh)
		}
		return r, items, seasons, nil
	}
	return r, nil, nil, fmt.Errorf("invalid kind %q", kind)
}

// lastSeason is the number of the last season of a show (specials left
// out); 0 when it has none.
func lastSeason(sh tmdb.Show) int {
	if len(sh.Seasons) == 0 {
		return sh.NumberOfSeasons
	}
	last := 0
	for _, ss := range sh.Seasons {
		last = max(last, ss.Number)
	}
	return last
}

// ended reports whether TMDB says the show will have no more episodes.
func ended(status string) bool { return status == "Ended" || status == "Canceled" }

// readNewSeasons reads from TMDB the episodes of the seasons of a show
// request that have none saved yet: a season added to a request that was
// there, completed too, shows its episodes at once ("di N"), not at the next
// reading of the metadata (METADATA_REFRESH_HOURS), which for a completed
// request did not come at all. No
// lock is held: Create takes none. A failure is only logged: the scheduler
// reads the season later (refreshShow).
func (s *Service) readNewSeasons(ctx context.Context, req store.Request, seasons []int) {
	saved, err := s.Store.Seasons(ctx, req.ID)
	if err != nil {
		s.log().Warn("saved seasons not read: their episodes are read later", "request", req.ID, "err", err)
		return
	}
	for _, n := range seasons {
		if slices.ContainsFunc(saved, func(sn store.Season) bool { return sn.Season == n }) {
			continue
		}
		sd, err := s.TMDB.Season(ctx, req.TMDBID, n)
		if err != nil {
			s.log().Warn("episodes of a new season not read: read later", "request", req.ID, "season", n, "err", err)
			continue
		}
		if err := s.Store.ReplaceSeason(ctx, req.ID, n, sd.AirDate, seasonEpisodes(req.ID, n, sd), s.now()); err != nil {
			s.log().Warn("episodes of a new season not saved: read later", "request", req.ID, "season", n, "err", err)
		}
	}
}

// seasonEpisodes are the episodes of a season of TMDB as they are saved.
func seasonEpisodes(id int64, n int, sd tmdb.Season) []store.Episode {
	eps := make([]store.Episode, 0, len(sd.Episodes))
	for _, e := range sd.Episodes {
		if n == 0 && e.Number <= 0 {
			continue // no special
		}
		eps = append(eps, store.Episode{RequestID: id, Season: n, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
	}
	return eps
}

// SetFollowed starts or stops following a show («Segui le future stagioni»,
// «Non seguire più», request follow|unfollow). The seasons it was asked for
// do not change. Following reads the show from TMDB (before the transaction,
// no lock is held for it): the seasons it lists now are the ones the show has
// seen, and only those that come after are taken on. Stopping forgets them
// (Store.SetFollowing). The change has its event in the same transaction, and
// a line in the log.
func (s *Service) SetFollowed(ctx context.Context, id int64, followed bool) (store.Request, error) {
	seen := 0
	if followed {
		req, err := s.Store.Request(ctx, id)
		if err != nil {
			return store.Request{}, err
		}
		if req.Kind != string(tmdb.KindShow) {
			return store.Request{}, ErrNotShow
		}
		if s.TMDB == nil {
			return store.Request{}, errors.New("follow a show: no TMDB to read it from")
		}
		sh, err := s.TMDB.Show(ctx, req.TMDBID)
		if err != nil {
			return store.Request{}, err
		}
		seen = s.seenNow(sh)
	}
	var before, after store.Request
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		var err error
		if before, err = tx.Request(ctx, id); err != nil {
			return err
		}
		if before.Kind != string(tmdb.KindShow) {
			return ErrNotShow
		}
		if err := tx.SetFollowing(ctx, id, followed, seen); err != nil {
			return err
		}
		if after, err = tx.Request(ctx, id); err != nil {
			return err
		}
		ev := store.Event{RequestID: id, Kind: EventUnfollowed, Message: unfollowedMessage()}
		if followed {
			ev = store.Event{RequestID: id, Kind: EventFollowed, Message: followedMessage()}
		}
		if err := tx.AddEvent(ctx, ev); err != nil {
			return err
		}
		// Followed or not any more: settled at once by the rule of the
		// scheduler, not at its next round. Not followed with nothing left
		// to search, it is closed (R20h); followed, a show that is over
		// with every season sent stays completed instead of being opened
		// until the next round (D53).
		if _, err := settle(ctx, tx, s.log(), after, before.CompletedAt, s.now()); err != nil {
			return err
		}
		after, err = tx.Request(ctx, id)
		return err
	})
	if err != nil {
		return store.Request{}, err
	}
	// The change is made: "completata" is only said, and a failure to say
	// it does not undo it (the next round says it).
	if _, err := MarkFinished(ctx, s.Store, s.log(), id); err != nil {
		s.log().Warn("mark request finished", "request", id, "err", err)
	}
	if followed {
		s.log().Info("request followed", "request", id, "title", after.Title, "seen_season", after.SeenSeason, "was_followed", before.Followed)
	} else {
		s.log().Info("request unfollowed", "request", id, "title", after.Title, "was_followed", before.Followed)
	}
	return after, nil
}

// seenNow is the season a show is seen up to when it is followed now: the
// last season that has aired. A season TMDB lists but has not aired is still
// to come, so it is taken on when the scheduler reads it; one listed with no
// season dates at all (a listing with no seasons) counts by their number.
func (s *Service) seenNow(sh tmdb.Show) int {
	if len(sh.Seasons) == 0 {
		return lastSeason(sh)
	}
	return LastAiredSeason(sh, s.now())
}

// LastAiredSeason is the last season of a show that has come out: the highest
// whose first episode has aired (a season listed with no date, or dated in
// the future, is only announced); 0 when none has.
func LastAiredSeason(sh tmdb.Show, now time.Time) int {
	last := 0
	for _, ss := range sh.Seasons {
		if ss.Number > last && !ss.AirDate.IsZero() && !ss.AirDate.After(now) {
			last = ss.Number
		}
	}
	return last
}

// DefaultFollow says whether a request for the seasons given starts
// followed: when the last season that has come out is among them («Segui le
// future stagioni» starts on). It is only the start: the person turns it on
// or off.
func DefaultFollow(sh tmdb.Show, seasons []int, now time.Time) bool {
	last := LastAiredSeason(sh, now)
	return last > 0 && slices.Contains(seasons, last)
}

// ListedSeasons lists the seasons TMDB lists for a show (specials left out):
// «every season» of the command line.
func (s *Service) ListedSeasons(ctx context.Context, tmdbID int) ([]int, error) {
	sh, err := s.TMDB.Show(ctx, tmdbID)
	if err != nil {
		return nil, err
	}
	var out []int
	for n := 1; n <= lastSeason(sh); n++ {
		if hasSeason(sh, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// FollowDefault reads the show and says DefaultFollow for the seasons given,
// for the command line (the web has the show at hand).
func (s *Service) FollowDefault(ctx context.Context, tmdbID int, seasons []int) (bool, error) {
	sh, err := s.TMDB.Show(ctx, tmdbID)
	if err != nil {
		return false, err
	}
	return DefaultFollow(sh, seasons, s.now()), nil
}

// settle settles a request by the rule of the scheduler, against its
// completion before the step that changed it (was), in a transaction of its
// own; it says "completata" when it is, and returns the request as it is
// now.
func (s *Service) settle(ctx context.Context, id int64, was time.Time, ev *store.Event) (store.Request, error) {
	var req store.Request
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		r, err := tx.Request(ctx, id)
		if err != nil {
			return err
		}
		if ev != nil {
			if err := tx.AddEvent(ctx, *ev); err != nil {
				return err
			}
		}
		if _, err := settle(ctx, tx, s.log(), r, was, s.now()); err != nil {
			return err
		}
		req, err = tx.Request(ctx, id)
		return err
	})
	if err != nil {
		return store.Request{}, err
	}
	if _, err := MarkFinished(ctx, s.Store, s.log(), id); err != nil {
		s.log().Warn("mark request finished", "request", id, "err", err)
	}
	return req, nil
}

// The events of a show followed or not followed any more by hand.
const (
	EventFollowed   = "followed"
	EventUnfollowed = "unfollowed"
)

// followedMessage says how a show is followed now, for its event.
func followedMessage() string {
	return "seguita: le stagioni che usciranno si aggiungono da sole"
}

// unfollowedMessage says that a show is not followed any more.
func unfollowedMessage() string { return "non più seguita" }

func requestOf(kind tmdb.Kind, d tmdb.Details, runtime, tvdbID int) store.Request {
	return store.Request{
		Kind: string(kind), TMDBID: d.ID, Title: d.Title, OriginalTitle: d.OriginalTitle, OriginalLanguage: d.OriginalLanguage,
		Year: d.Year, IMDbID: d.IMDbID, TVDBID: tvdbID, Runtime: runtime, PosterPath: d.PosterPath, ReleaseDate: d.ReleaseDate,
	}
}

// hasSeason reports whether the show has the season n; specials (season 0)
// are not requested.
func hasSeason(sh tmdb.Show, n int) bool {
	if n <= 0 {
		return false
	}
	if len(sh.Seasons) == 0 {
		return n <= sh.NumberOfSeasons
	}
	return slices.ContainsFunc(sh.Seasons, func(ss tmdb.SeasonSummary) bool { return ss.Number == n })
}

// Pick is a release chosen for a movie, a season (Episode 0) or an episode.
type Pick struct {
	Season  int
	Episode int
	// For is the episode searched when the release is not a download of it
	// alone but of its season (episodeOf); 0 otherwise.
	For      int
	Decision scoring.Decision
	Release  indexer.Release
	Grab     *store.Grab // set once sent to qBittorrent
	// Use are the seasons a pack of several seasons is sent for when some
	// other season of it is not free (K4c); nil: all of them.
	Use []int
	// view is what the season had when the pick was looked at, and fit how the
	// release fits it (choice.go).
	view *seasonView
	fit  fit
	// looked: its files were looked at, and give what it is sent for.
	looked bool
	// untold: a magnet, whose files are judged when it says them; last: the
	// last choice of its season, sent whatever the names of its files are.
	untold, last bool
	// overGap: over the size limit, for missing episodes found nowhere else.
	overGap bool
	// apart: the numbers and the titles of the files of the last choice are of
	// different episodes.
	apart bool
	// inside are the episodes of its files, when it is sent only knowing them.
	inside []int
}

// Outcome is what happened to a movie (season 0) or to a season.
type Outcome struct {
	Season int
	State  store.State
	Note   string
	Picks  []Pick
	// NotFetched: the accepted packs of the season that were found and
	// could not be fetched (their indexer did not give the file); the
	// season waits for them, tried again at RetryAt, and its episodes are
	// not searched meanwhile. From names their indexers.
	NotFetched int
	From       []string
	RetryAt    time.Time
	// ToChoose: the releases that fit, for the person to choose (ByHand).
	ToChoose int
}

// Result is what Process did for a request.
type Result struct {
	Request  store.Request
	Outcomes []Outcome
	// Searched is true when at least one search was really done (even one
	// that found nothing). A search that could not be done (TMDB or Prowlarr
	// down, every indexer failed) changes nothing, and the caller must not
	// treat it as a search.
	Searched bool
}

// Process searches the items of a request that are not sent yet, chooses the
// best release for each and sends it to qBittorrent. With dryRun nothing is
// sent and no state changes; the releases found are still saved. It is an
// action by hand (request search, «Cerca ora»): its searches follow each
// other ManualEpisodePause apart (see Burst).
func (s *Service) Process(ctx context.Context, requestID int64, dryRun bool) (result Result, _ error) {
	held, err := s.lockRequest(ctx, requestID)
	if err != nil {
		return Result{}, err
	}
	defer held.close()

	req, err := s.firstRead(ctx, requestID)
	if err != nil {
		return Result{}, err
	}
	items, err := s.Store.Items(ctx, requestID)
	if err != nil {
		return Result{}, err
	}
	excluded, err := s.Store.Discarded(ctx, requestID)
	if err != nil {
		return Result{}, err
	}
	res := Result{Request: req}
	run := &run{Service: s, req: req, excluded: excluded, dry: dryRun, items: items, held: held, burst: &Burst{}}
	defer func() { result.Searched = run.searched }()

	switch tmdb.Kind(req.Kind) {
	case tmdb.KindMovie:
		if i := slices.IndexFunc(items, func(it store.Item) bool { return it.Season == 0 && it.Episode == 0 }); i >= 0 && items[i].State == store.StateSent {
			return res, nil // nothing left to do
		}
		o, err := run.movie(ctx)
		if o.State != "" {
			res.Outcomes = append(res.Outcomes, o)
		}
		if err != nil {
			return res, err
		}
	case tmdb.KindShow:
		if err := run.readShow(ctx); err != nil {
			return res, err
		}
		for _, it := range items {
			// A season sent meanwhile by this run (a pack of several
			// seasons, deviation 13) is done too.
			if it.Episode != 0 || it.State == store.StateSent || run.seasonSent(it.Season) {
				continue
			}
			o, err := run.season(ctx, it.Season)
			if errors.Is(err, ErrChoiceByHand) {
				o, err = run.seasonTurnedByHand(ctx, it.Season)
			}
			if o.State != "" {
				res.Outcomes = append(res.Outcomes, o)
			}
			if err != nil {
				return res, fmt.Errorf("season %d: %w", it.Season, err)
			}
		}
	default:
		return res, fmt.Errorf("request %d: invalid kind %q", requestID, req.Kind)
	}
	return res, nil
}

// ErrSearchStopped is returned by the searches of a request that was deleted
// meanwhile: the delete stopped them (in this process), or the search found
// the request gone when it ended (deleted by another process). Nothing was
// saved or sent. It is neither an error of the search nor an attempt.
var ErrSearchStopped = errors.New("search stopped by a delete of the request")

// StoppedError is ErrSearchStopped for a search of several items (the round
// of a request just made) with what it sent before it was stopped (R21e).
type StoppedError struct{ Sent int }

func (e *StoppedError) Error() string { return ErrSearchStopped.Error() }
func (e *StoppedError) Unwrap() error { return ErrSearchStopped }

// firstRead reads the request a run has just locked. A run that waited for
// the lock behind a delete finds the request gone: as if the delete had
// stopped it (ErrSearchStopped), not an error. The error is still
// store.ErrNotFound too, for a request that never existed.
func (s *Service) firstRead(ctx context.Context, id int64) (store.Request, error) {
	req, err := s.Store.Request(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		s.log().Info("request gone when the run took its lock: nothing searched", "request", id)
		return store.Request{}, fmt.Errorf("%w: %w", err, ErrSearchStopped)
	}
	return req, err
}

// run is one Process call.
type run struct {
	*Service
	req      store.Request
	excluded map[string]bool
	dry      bool
	auto     bool // a search by the scheduler: a search where every indexer failed changes nothing
	searched bool // a search was really done: the indexers answered
	// silent are the indexers that did not answer the searches of this run, by
	// season and episode.
	silent map[[2]int][]string
	// unanswered are the indexers silent in any search of the run.
	unanswered []string
	halfDone   bool // one of two searches could not be done (searchUpgrade)
	items      []store.Item
	held       *heldLock // the lock of the request, let go while the indexers answer; nil when the run does not search
	burst      *Burst    // an action by hand (Process): its searches follow each other ManualEpisodePause apart
	show       tmdb.Show
	// noSave: search does not save the releases found; the caller does (the
	// automatic replacement of D48 joins two searches and saves the union).
	noSave bool
	// pass names the pass of a two-search upgrade ("episode" or "season")
	// for the log lines of its searches; empty for every other search.
	pass string
	// noSchedule: the run neither reads nor writes the schedule of the
	// automatic searches (D51): a pack not fetched is not told to it.
	noSchedule bool
	// stayByHand: the person was told that this run sends nothing: a title by
	// hand stays so to its end, also if its choice changes meanwhile (Research).
	stayByHand bool
	// namesakes are the namesakes of the show (namesakesOf), read once.
	namesakes     []search.Namesake
	namesakesRead bool
	// seasons are the seasons read from TMDB in this run.
	seasons map[int]tmdb.Season
	// fetchTime is how long the files fetched for an item (season, episode)
	// took so far (ItemFilesTimeout).
	fetchTime map[[2]int]time.Duration
}

// maxDownloadTries is how many chosen releases are tried when their
// .torrent and magnet link cannot be fetched.
const maxDownloadTries = 3

func (r *run) movie(ctx context.Context) (Outcome, error) {
	o, _, err := r.movieItem(ctx)
	return o, err
}

// movieItem is movie that also returns what the search found.
func (r *run) movieItem(ctx context.Context) (Outcome, lookup, error) {
	before := r.items
	m, err := r.readMovie(ctx)
	if err == nil && r.sentSince(before, 0, 0) {
		err = ErrItemCovered
	}
	if err != nil {
		return Outcome{}, lookup{searchErr: tmdbError(err)}, err
	}
	runtime := r.runtime(m.Runtime, r.req.Runtime, false)
	q, names := search.Query(m.Details, false, r.req.TMDBID, 0, 0, 0)
	opts := search.Options{NoYear: r.NoYear, Runtime: runtime, Animation: m.Animation(), Excluded: r.excluded}

	o := Outcome{}
	l := r.lookup(ctx, 0, 0, names, m.OriginalLanguage, q, opts)
	switch {
	case l.searchErr != nil:
		return o, l, l.searchErr
	case l.sendErr != nil:
		return r.finish(ctx, o, 0, store.StateChosen, sendNote(l.sendErr), l.pick), l, l.sendErr
	case l.failed() && r.auto:
		return o, l, nil // every indexer failed: nothing was searched, nothing changes
	case l.failed():
		return o, l, r.allFailedError(l.rep.Indexers)
	case l.pick == nil:
		o = r.finish(ctx, o, 0, store.StateNotFound, noPickNote(l), nil)
		o.ToChoose = l.choice.Fit
		return o, l, nil
	case r.dry:
		return r.finish(ctx, o, 0, store.StateChosen, "", l.pick), l, nil
	}
	return r.finish(ctx, o, 0, store.StateSent, "", l.pick), l, nil
}

// finish records the outcome of an item and, unless dry, its state.
func (r *run) finish(ctx context.Context, o Outcome, season int, state store.State, note string, picks ...*Pick) Outcome {
	o.Season, o.State, o.Note = season, state, note
	for _, p := range picks {
		if p != nil {
			o.Picks = append(o.Picks, *p)
		}
	}
	if !r.dry {
		pack := slices.ContainsFunc(picks, func(p *Pick) bool { return p != nil && p.Episode == 0 })
		err := r.Store.Tx(ctx, func(tx *store.Store) error {
			if err := tx.SetItem(ctx, r.req.ID, season, 0, state, note); err != nil {
				return err
			}
			// What was found may be a download that has some episodes only (a
			// send resumed): the season is what its downloads hold.
			if err := settleSeasonIn(ctx, tx, r.log(), r.req.ID, season, notGivenNote, r.now()); err != nil {
				return err
			}
			if season <= 0 || state != store.StateSent || !pack {
				return nil
			}
			items, err := tx.Items(ctx, r.req.ID)
			if err != nil || !seasonIsSent(items, season) {
				return err
			}
			// A pack covers the episodes searched one by one before it:
			// those not found do not stay so under it.
			return tx.DropUnsentEpisodes(ctx, r.req.ID, season)
		})
		if err != nil {
			r.log().Error("save item state", "request", r.req.ID, "season", season, "err", err)
		}
	}
	return o
}

// runtime resolves the length used for the size limits: TMDB's, then the one
// stored with the request, then the profile fallback (logged).
func (r *run) runtime(fresh, stored int, episode bool) int {
	minutes := fresh
	if minutes <= 0 {
		minutes = stored
	}
	minutes, fallback := r.Profile.Runtime(minutes, episode)
	if fallback {
		r.log().Info("runtime unknown, using the fallback for the size limits", "request", r.req.ID, "title", r.req.Title, "minutes", minutes, "episode", episode)
	}
	return minutes
}

// search runs one search for an item, saves the releases found and returns
// the report.
func (r *run) search(ctx context.Context, season, episode int, names []string, original string, q indexer.Query, opts search.Options) (search.Report, error) {
	log := r.log().With("request", r.req.ID, "title", r.req.Title, "season", season, "episode", episode)
	if r.pass != "" {
		log = log.With("pass", r.pass)
	}
	log.Info("searching", "names", names)
	// No lock while the indexers answer (up to SEARCH_TIMEOUT): the monitor,
	// the adoptions and the deletions of this request go on meanwhile, and
	// what the run knows of the request is read again after.
	// The turn of the search (SEARCH_PAUSE) is waited for without the lock.
	// The lock is taken back whatever happens, ctx canceled too: what the
	// run writes after (the state of a season) is written only under it.
	// A delete of the request stops the run: the wait and the search are
	// canceled (searchContext), the end of the search is still saved, and
	// nothing is saved or sent after.
	if r.held.stopped() {
		return search.Report{}, ErrSearchStopped
	}
	sctx := r.held.searchContext(ctx)
	defer during(&r.working.searches)()
	r.held.release()
	turn, err := r.Pace.Wait(sctx, r.burst)
	if err != nil {
		if lerr := r.held.retake(context.WithoutCancel(ctx)); lerr != nil {
			return search.Report{}, lerr
		}
		if r.held.stopped() {
			log.Info("search stopped before it started: the request is being deleted")
			return search.Report{}, ErrSearchStopped
		}
		return search.Report{}, err
	}
	searched := r.Copies.searching() // the background asks the indexers nothing meanwhile
	rels, statuses, err := r.Indexer.Search(sctx, q)
	if perr := r.Pace.Done(ctx, turn); perr != nil {
		log.Error("end of the search not saved: every search, of every process, waits until it stops counting as running",
			"max_wait", cmp.Or(r.Pace.Hold, DefaultSearchHold), "tries", doneTries, "err", perr)
	}
	if q.TV && err == nil {
		// Still with no lock: TMDB answers for the namesakes (K3).
		opts.Namesakes = r.namesakesOf(sctx, log)
	}
	if err == nil {
		// Still with no lock: the .torrent of the candidate copies of the
		// torrents of the item (messages 485, B, and 492).
		rels = r.confirmCopies(sctx, log, season, episode, rels, statuses)
	}
	searched()
	if lerr := r.held.retake(context.WithoutCancel(ctx)); lerr != nil {
		return search.Report{}, lerr
	}
	if r.held.stopped() {
		log.Info("search stopped: the request is being deleted, nothing saved or sent")
		return search.Report{}, ErrSearchStopped
	}
	if rerr := r.reload(ctx); rerr != nil {
		if errors.Is(rerr, store.ErrNotFound) {
			// Deleted meanwhile, by another process too (nothing there
			// can stop this search): as if the delete had stopped it.
			log.Info("request deleted during the search: nothing saved or sent")
			return search.Report{}, fmt.Errorf("request %d after the search: %w", r.req.ID, ErrSearchStopped)
		}
		return search.Report{}, rerr
	}
	grabs, gerr := r.Store.Grabs(ctx, r.req.ID)
	if gerr != nil {
		return search.Report{}, gerr
	}
	opts.Excluded = discardedHashes(r.excluded, grabs)
	blocked, berr := blockedCopies(ctx, r.Store, r.req.ID)
	if berr != nil {
		return search.Report{}, berr
	}
	opts.Blocked = blocked
	opts.Italian = ItalianTitles(r.req)
	if q.TV {
		eps, eerr := r.Store.Episodes(ctx, r.req.ID)
		if eerr != nil {
			return search.Report{}, eerr
		}
		opts.Titles = titledEntries(eps)
	}
	if err != nil {
		err = fmt.Errorf("search %q: %w", r.req.Title, err)
		err = r.searchError(err)
		return search.Report{}, &unavailable{err: err, service: "Prowlarr", note: r.searchNote(err)}
	}
	opts.Quality = r.req.Quality
	if opts.MaxResolution, err = r.maxFor(ctx, r.req); err != nil {
		return search.Report{}, err
	}
	profile, err := r.profileNow(ctx)
	if err != nil {
		return search.Report{}, err
	}
	rep := search.Evaluate(rels, names, original, q, profile, opts)
	rep.Indexers = statuses
	accepted := 0
	for _, d := range rep.Decisions {
		if d.Accepted() {
			accepted++
		}
	}
	info := summarise(statuses)
	log.Info("search done", "found", len(rels), "passed filters", len(rep.Decisions), "accepted", accepted,
		"indexers", info.Indexers, "disabled", info.Disabled, "indexer problems", indexerProblems(statuses))
	for _, st := range statuses {
		args := []any{"indexer", st.Indexer, "queries", queryLines(st.Queries)}
		if line := indexer.AttrsLine(st.Attrs); line != "" {
			args = append(args, "attrs", line)
		}
		if st.OnlyByID != nil {
			args = append(args, "only_by_id", *st.OnlyByID)
		}
		log.Info("indexer queries", args...)
	}
	for _, d := range rep.Decisions {
		if !d.Accepted() {
			log.Debug("release rejected", "release", d.Name, "reason", d.RejectReason())
		}
	}
	for _, p := range info.Problems {
		if p.Kind == problemDisabled {
			// The same indexer stays disabled for hours: warn once an hour
			// at most, the other searches say it at debug level.
			level := slog.LevelDebug
			if r.warnDisabled(p.Indexer) {
				level = slog.LevelWarn
			}
			log.Log(ctx, level, "indexer disabled by prowlarr", "indexer", p.Indexer, "reason", p.Detail)
		}
	}
	r.unanswered = addNames(r.unanswered, silentOf(statuses)...)
	if allFailed(statuses) {
		// Nothing was searched, by the scheduler or by hand: keep the
		// releases of the last search, a blocked download may still need them.
		log.Warn("every indexer failed, keeping the last search", "indexer problems", indexerProblems(statuses))
		return rep, nil
	}
	r.searched = true
	if r.silent == nil {
		r.silent = map[[2]int][]string{}
	}
	r.silent[[2]int{season, episode}] = silentOf(statuses)
	if r.noSave {
		return rep, nil
	}
	if err := r.saveFound(ctx, season, episode, rep); err != nil {
		return rep, err
	}
	return rep, nil
}

// saveFound saves the releases of rep as the list of the item. Two rows
// with the same id keep the first (ReplaceFound): never in silence, a WARN
// with how many (message 488; Merge makes them one before, so a WARN is a
// bug to look at). A row with no hash takes the one a row of the list before
// has for the same page (message 500), its ID stays; then the copies of the
// new list are compared in the background (Copies).
func (r *run) saveFound(ctx context.Context, season, episode int, rep search.Report) error {
	rows := foundOf(r.req.ID, season, episode, rep)
	if n := sameIDs(rows); n > 0 {
		r.log().Warn("releases found not saved: the same id as another row", "request", r.req.ID, "season", season, "episode", episode, "rows", n)
	}
	before, err := r.Store.Found(ctx, r.req.ID, season, episode)
	if err != nil {
		return err
	}
	keepHashes(rows, before)
	if err := r.Store.SaveItemSearch(ctx, r.req.ID, season, episode, silentOf(rep.Indexers)); err != nil {
		return err
	}
	if err := r.Store.ReplaceFound(ctx, r.req.ID, season, episode, rows); err != nil {
		return err
	}
	r.compareCopies(ctx, season, episode, rep)
	return nil
}

// sameIDs is how many rows have the id of a row before them.
func sameIDs(rows []store.FoundRelease) int {
	seen, n := map[string]bool{}, 0
	for _, f := range rows {
		if seen[f.ReleaseID] {
			n++
		}
		seen[f.ReleaseID] = true
	}
	return n
}

// reload reads again the request, its items and its discarded releases,
// after the lock of the request was let go. A request deleted meanwhile is
// store.ErrNotFound: nothing is saved or sent for it.
func (r *run) reload(ctx context.Context) error {
	if r.held == nil {
		return nil
	}
	req, err := r.Store.Request(ctx, r.req.ID)
	if err != nil {
		return fmt.Errorf("request %d after the search: %w", r.req.ID, err)
	}
	items, err := r.Store.Items(ctx, r.req.ID)
	if err != nil {
		return err
	}
	excluded, err := r.Store.Discarded(ctx, r.req.ID)
	if err != nil {
		return err
	}
	req.ByHand = req.ByHand || r.stayByHand
	r.req, r.items, r.excluded = req, items, excluded
	return nil
}

// heldLock is the lock of a request held by a run that searches: the search
// lets it go while the indexers answer and takes it back after. The run is
// recorded in Store.RequestSearches, so that a delete of the request can
// stop its searches.
type heldLock struct {
	locks  *keylock.Locks
	id     int64
	unlock func() // nil while let go
	run    *runs.Run
}

// lockRequest takes the lock of a request (see NOTES.md, the lock model).
// The caller must call close when the run is over.
func (s *Service) lockRequest(ctx context.Context, id int64) (*heldLock, error) {
	locks := s.Store.RequestLocks()
	unlock, err := locks.Lock(ctx, id)
	if err != nil {
		return nil, err
	}
	return &heldLock{locks: locks, id: id, unlock: unlock, run: s.Store.RequestSearches().Start(ctx, id)}, nil
}

func (h *heldLock) release() {
	if h != nil && h.unlock != nil {
		h.unlock()
		h.unlock = nil
	}
}

// close lets the lock go and ends the run.
func (h *heldLock) close() {
	h.release()
	if h != nil && h.run != nil {
		h.run.End()
	}
}

func (h *heldLock) retake(ctx context.Context) error {
	if h == nil || h.unlock != nil {
		return nil
	}
	unlock, err := h.locks.Lock(ctx, h.id)
	if err != nil {
		return err
	}
	h.unlock = unlock
	return nil
}

// searchContext is the context of the searches on the indexers: ctx, also
// canceled when a delete stops the run. Nothing else uses it, so a send to
// qBittorrent already started is never cut.
func (h *heldLock) searchContext(ctx context.Context) context.Context {
	if h == nil || h.run == nil {
		return ctx
	}
	return h.run.Context()
}

// stopped reports whether a delete of the request stopped the run.
func (h *heldLock) stopped() bool { return h != nil && h.run != nil && h.run.Stopped() }

// foundOf turns a report into the rows to save: ranked releases first, then
// the ones the filters left out.
func foundOf(requestID int64, season, episode int, rep search.Report) []store.FoundRelease {
	out := make([]store.FoundRelease, 0, len(rep.Decisions)+len(rep.Unmatched))
	for _, d := range rep.Decisions {
		rel := rep.Releases[d.ID]
		f := store.FoundRelease{
			RequestID: requestID, Season: season, Episode: episode, ReleaseID: d.ID, Status: store.FoundAccepted,
			Note: joinNotes(rep.Notes[d.ID], partNote(d.Info), limitNote(d)), Title: d.Name, Indexers: strings.Join(rel.Indexers(), ","),
			Size: rel.Size, Seeders: d.Seeders, NoSeeders: rel.NoSeeders, Leechers: rel.Leechers, Score: d.Score, Quality: d.Quality, OverLimit: d.OverLimit,
			Indexer: rel.Indexer, GUID: rel.GUID, InfoHash: rel.InfoHash,
			DownloadURL: indexer.StorableLink(rel.DownloadURL), MagnetURL: rel.MagnetURL, Details: rel.Details,
		}
		if d.Info.Codec != 0 {
			f.Codec = d.Info.Codec.String()
		}
		if !d.Accepted() {
			f.Status, f.Reason, f.ReasonCode = store.FoundRejected, d.RejectNote(), d.RejectCode()
		}
		out = append(out, f)
	}
	for _, u := range rep.Unmatched {
		out = append(out, store.FoundRelease{
			RequestID: requestID, Season: season, Episode: episode, ReleaseID: u.ID(), Status: store.FoundFiltered, Reason: u.Reason, ReasonCode: string(u.Code),
			Title: u.Title, Indexers: strings.Join(u.Indexers(), ","), Size: u.Size, Seeders: u.Seeders, NoSeeders: u.NoSeeders, Leechers: u.Leechers, Details: u.Details,
		})
	}
	return out
}

// partNote is the Italian note of a release that is a part of a season and
// does not say which episodes it has.
func partNote(info release.Info) string {
	if info.Part == "" {
		return ""
	}
	return "solo una parte della stagione (" + info.Part + "): il titolo non dice quali puntate ha"
}

// limitNote is the Italian note of a release over its size limit.
func limitNote(d scoring.Decision) string {
	if !d.OverLimit {
		return ""
	}
	return fmt.Sprintf("sopra il limite: %.1f GiB contro %.1f GiB", d.PerUnitGiB, d.Limit) + d.LimitWhy()
}

func joinNotes(notes ...string) string {
	return strings.Join(slices.DeleteFunc(notes, func(s string) bool { return s == "" }), "; ")
}

// queryLines tells each query of an indexer with what it returned: the
// params carry no URL and no key, the errors are redacted by the indexer.
func queryLines(qs []indexer.QueryStatus) string {
	lines := make([]string, len(qs))
	for i, q := range qs {
		lines[i] = fmt.Sprintf("%s: %d", q.Params, q.Items)
		if q.Err != nil {
			lines[i] = fmt.Sprintf("%s: error: %v", q.Params, q.Err)
		}
	}
	return strings.Join(lines, "; ")
}

// indexerProblems summarises the indexers that did not answer properly.
func indexerProblems(statuses []indexer.Status) string {
	var bad []string
	for _, st := range statuses {
		switch {
		case st.Disabled != "":
			bad = append(bad, st.Indexer+" disabilitato")
		case st.Timeout > 0:
			bad = append(bad, st.Indexer+" timeout")
		case len(st.Errors) > 0:
			bad = append(bad, st.Indexer+" errori")
		}
	}
	return strings.Join(bad, ", ")
}

func notFoundNote(rep search.Report) string {
	accepted := 0
	for _, d := range rep.Decisions {
		if d.Accepted() {
			accepted++
		}
	}
	note := fmt.Sprintf("nessuna release accettata (%d trovate, %d dopo i filtri, %d accettate)", rep.Found, len(rep.Decisions), accepted)
	if p := indexerProblems(rep.Indexers); p != "" {
		note += "; indexer con problemi: " + p
	}
	return note
}

// best returns the first accepted decision, or nil.
func best(rep search.Report) *scoring.Decision {
	for i := range rep.Decisions {
		if rep.Decisions[i].Accepted() {
			return &rep.Decisions[i]
		}
	}
	return nil
}

// sendTries counts the accepted releases sendBest tried and could not send
// for their own fault: refused for good by the engine (refusedForGood:
// discarded, never proposed again) and not fetched (fetchError: tried
// again at the next search). more is whether the tries ended at
// maxDownloadTries with accepted releases of the report still untried: only
// then does the next search try «le successive».
//
// discarded are the ones whose file is a torrent already discarded for the
// request (errDiscardedTorrent): not tries, bounded by maxFilesTried.
type sendTries struct {
	refused, notFetched int
	discarded           int
	// otherEpisode are the ones that hold another episode, taken already
	// (errOtherEpisode): not tries either, and no file asked for.
	otherEpisode int
	// waits: the release whose turn it was waits for these indexers.
	waits *Silence
	// leftWhy is why the first of them was left (leftForNow).
	leftWhy error
	more    bool
	// from: the indexers of the releases not fetched, each once, in order.
	from []string
}

// left counts a release left for this search (leftForNow).
func (t *sendTries) left(err error) {
	t.otherEpisode++
	if t.leftWhy == nil {
		t.leftWhy = err
	}
}

// onlyOtherEpisode reports whether nothing was sent only because the releases
// hold another episode, taken already: nothing to fetch again before the next
// search.
func (t sendTries) onlyOtherEpisode() bool {
	return t.otherEpisode > 0 && t.refused == 0 && t.notFetched == 0
}

// onlyDiscarded reports whether what was tried was only torrents already
// discarded: nothing to fetch again, as if nothing had been found.
func (t sendTries) onlyDiscarded() bool {
	return t.discarded > 0 && t.refused == 0 && t.notFetched == 0
}

// notFetchedFrom records a release not fetched from the indexer ix.
func (t *sendTries) notFetchedFrom(ix string) {
	t.notFetched++
	if ix != "" && !slices.Contains(t.from, ix) {
		t.from = append(t.from, ix)
	}
}

// FromText names the indexers that did not give the file: "MagnetoDue",
// "MagnetoDue e Alfa"; "l'indexer" when none is known.
func FromText(from []string) string {
	switch len(from) {
	case 0:
		return "l'indexer"
	case 1:
		return from[0]
	}
	return strings.Join(from[:len(from)-1], ", ") + " e " + from[len(from)-1]
}

// packNotFetchedNote says that the accepted packs of a season were found and
// their file could not be had: "2 pacchetti trovati, ma MagnetoDue non
// ha dato il file del torrent". Prowlarr is not named: the indexer behind
// it is what did not give the file.
func packNotFetchedNote(n int, from []string) string {
	return fmt.Sprintf("%d %s, ma %s %s dato il file del torrent", n, plural(n, "pacchetto trovato", "pacchetti trovati"), FromText(from), NotGiven(len(from)))
}

// NotGiven is "non ha" for one indexer (or none known), "non hanno" for more.
func NotGiven(indexers int) string {
	if indexers > 1 {
		return "non hanno"
	}
	return "non ha"
}

// sendBest chooses the best accepted release of rep and sends it (unless
// dry). When the files of a release cannot be fetched, or the engine
// refuses it for good, it tries the next ones, up to maxDownloadTries; one
// whose file is a torrent already discarded is left without counting, up to
// maxFilesTried files in all. A
// nil pick means nothing sent: tries says why when releases were tried
// (noPickNote). An error from qBittorrent is returned with the pick that
// failed.
func (r *run) sendBest(ctx context.Context, rep search.Report, season, episode int) (*Pick, sendTries, error) {
	tries, files := 0, 0
	var counted sendTries
	// A release whose files would land on another torrent's
	// (download.ErrFilesTaken): the next one is tried, nothing is
	// discarded; if none goes, the send failed (with that pick), to try
	// again later.
	var taken *Pick
	var takenErr error
	none := func() (*Pick, sendTries, error) {
		if taken != nil {
			return taken, counted, takenErr
		}
		return nil, counted, nil
	}
	// stop ends the tries at maxDownloadTries (or maxFilesTried), after the decision at i:
	// counted.more says whether accepted ones are left after it.
	stop := func(i int) (*Pick, sendTries, error) {
		for _, d := range rep.Decisions[i+1:] {
			if d.Accepted() {
				counted.more = true
				break
			}
		}
		return none()
	}
	for i := range rep.Decisions {
		d := rep.Decisions[i]
		if !d.Accepted() {
			continue
		}
		pick := &Pick{Season: season, Episode: episode, Decision: d, Release: rep.Releases[d.ID]}
		pick.asPack()
		var grab store.Grab
		err := r.sendable(ctx, pick)
		if err == nil && pick.fit.group >= fitLarger && (counted.notFetched > 0 || taken != nil) {
			// The item is there without touching what the season has, and could
			// not be had now: that is waited for.
			return stop(i - 1)
		}
		if err == nil {
			w, werr := r.waits(ctx, pick, episode)
			if werr != nil {
				return nil, counted, werr
			}
			if w != nil {
				r.log().Info("release over the size limit left: not every indexer answered", "request", r.req.ID, "season", season, "episode", episode, "release", pick.Release, "silent", w.Names)
				if counted.notFetched == 0 {
					counted.waits = w
				}
				return none()
			}
			if r.dry {
				return pick, counted, nil
			}
			grab, err = r.send(ctx, pick)
			files++
		}
		var fetch *fetchError
		switch {
		case leftForNow(err):
			r.log().Info("release left for this search, trying the next one", "request", r.req.ID, "season", season, "episode", episode, "release", pick.Release, "reason", err.Error())
			counted.left(err)
			if files >= maxFilesTried {
				return stop(i)
			}
			continue
		case errors.Is(err, errDiscardedTorrent):
			// Not a try: the release after it may be the good one.
			counted.discarded++
			if files >= maxFilesTried {
				return stop(i)
			}
			continue
		case errors.Is(err, errFilesTime):
			// Not asked for: no indexer to name.
			r.log().Warn("the files of the item took too long, the others are left", "request", r.req.ID, "season", season, "episode", episode)
			if counted.notFetched == 0 {
				counted.notFetchedFrom("")
			}
			counted.more = true
			return none()
		case errors.As(err, &fetch):
			r.log().Warn("cannot fetch the release, trying the next one", "request", r.req.ID, "release", pick.Release, "err", err)
			counted.notFetchedFrom(pick.Release.Indexer)
			if tries++; tries >= maxDownloadTries {
				return stop(i)
			}
			continue
		case refusedForGood(err):
			// Discarded by add: the release's fault, the next one is tried.
			counted.refused++
			if tries++; tries >= maxDownloadTries {
				return stop(i)
			}
			continue
		case errors.Is(err, download.ErrFilesTaken):
			r.log().Warn("the files of the release would land on another torrent's, trying the next one", "request", r.req.ID, "release", pick.Release, "err", err)
			if taken == nil {
				taken, takenErr = pick, err
			}
			if tries++; tries >= maxDownloadTries {
				return stop(i)
			}
			continue
		case err != nil:
			return pick, counted, err
		}
		pick.Grab = &grab
		return pick, counted, nil
	}
	return none()
}

// noPickNote is the note of a lookup that sent nothing and failed nowhere:
// with releases refused for good by the engine among the ones tried, it
// says so (those refused are discarded: no search proposes them again;
// those not fetched are tried again at the next search), and that the next
// search tries the next ones only when accepted ones were left untried
// (sendTries.more); else no release was accepted (notFoundNote). Before c
// the refused ones ended the tries as «nessuna release accettata (… K
// accettate)», untrue (fourth review of 21 November, note 6); the next ones
// were promised also when none was left (review of c, message 044,
// findings 2 and 3).
func noPickNote(l lookup) string {
	if l.byHand && l.choice.Fit > 0 {
		return l.choice.Note()
	}
	if l.tries.waits != nil {
		return l.tries.waits.Note(time.Time{}, time.Now())
	}
	n, nf := l.tries.refused, l.tries.notFetched
	if l.tries.onlyOtherEpisode() {
		return leftNote(l.tries.leftWhy)
	}
	if l.tries.onlyDiscarded() {
		if l.tries.more {
			return allDiscardedNote + "; alla prossima ricerca si provano le successive"
		}
		return allDiscardedNote
	}
	if n == 0 && nf > 0 {
		// Accepted, and not one could be fetched: not "nessuna release
		// accettata" (review of 21 November, note 6).
		note := fmt.Sprintf("%d release accettat%s ma non scaricabil%s (%s %s dato il file): si riprova alla prossima ricerca",
			nf, plural(nf, "a", "e"), plural(nf, "e", "i"), FromText(l.tries.from), NotGiven(len(l.tries.from)))
		if l.tries.more {
			note += " e si provano le successive"
		}
		return note
	}
	if n == 0 {
		return notFoundNote(l.rep) + inSeriesNote(l) + otherTitleNote(l)
	}
	note := fmt.Sprintf("%d release rifiutat%s dal motore (%s)", n, plural(n, "a", "e"), refusedWhy)
	if nf == 0 {
		if l.tries.more {
			return note + "; alla prossima ricerca si provano le successive"
		}
		return note + "; nessun'altra release accettata da provare"
	}
	note += fmt.Sprintf(", %d non scaricabil%s (file della release non ottenuto); alla prossima ricerca si riprova%s",
		nf, plural(nf, "e", "i"), plural(nf, " quella non scaricabile", "no quelle non scaricabili"))
	if l.tries.more {
		note += " e si provano le successive"
	}
	return note
}

// refusedWhy is why the engine refuses a release for good (refusedForGood),
// as unsafeNote and unsupportedNote say it.
const refusedWhy = "solo BitTorrent v2, o file che uscirebbero dalla cartella o finirebbero sui file di un altro torrent"

// plural is one with n == 1, many otherwise.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// lookup is the search for one item and, unless it failed, the attempt to
// send the best release.
type lookup struct {
	rep       search.Report
	pick      *Pick // the release sent, chosen (dry run) or refused by qBittorrent; nil when none
	searchErr error // the search could not run (TMDB, Prowlarr, the database)
	sendErr   error // qBittorrent refused pick
	byHand    bool  // the person chooses: choice is what there is, nothing was tried
	choice    Choice
	tries     sendTries // the releases tried and not sent for their own fault (noPickNote)
}

// failed reports whether every indexer failed to answer.
func (l lookup) failed() bool { return allFailed(l.rep.Indexers) }

// lookup searches for an item and sends the best release.
func (r *run) lookup(ctx context.Context, season, episode int, names []string, original string, q indexer.Query, opts search.Options) lookup {
	rep, err := r.search(ctx, season, episode, names, original, q, opts)
	if err != nil {
		return lookup{rep: rep, searchErr: err}
	}
	if r.auto && allFailed(rep.Indexers) {
		return lookup{rep: rep}
	}
	if r.req.ByHand {
		return r.leftToChoose(ctx, lookup{rep: rep}, season, episode)
	}
	if rep, err = r.orderFound(ctx, rep, season, episode); err != nil {
		return lookup{rep: rep, searchErr: err}
	}
	all, err := r.packsBefore(ctx, rep, season, episode)
	if err != nil {
		return lookup{rep: rep, searchErr: err}
	}
	pick, tries, err := r.sendBest(ctx, all, season, episode)
	if errors.Is(err, ErrChoiceByHand) {
		return r.leftToChoose(ctx, lookup{rep: rep}, season, episode) // meanwhile
	}
	if leavesItem(err) {
		return lookup{rep: rep, searchErr: err} // nothing is changed: the item is done, or the run is over
	}
	return lookup{rep: rep, pick: pick, sendErr: err, tries: tries}
}

// takenNote is the reason of a send that failed because the files of the
// release would land on another torrent's (download.ErrFilesTaken): the
// release is not discarded, and the item is tried again later.
const takenNote = "invio non riuscito: i suoi file finirebbero su file che non sono suoi; si riprova più tardi"

// unsafeNote is the reason of a release discarded because its files would
// go outside its folder or onto another torrent's files
// (download.ErrUnsafePaths).
const unsafeNote = "torrent rifiutato: i suoi file uscirebbero dalla sua cartella o finirebbero sui file di un altro torrent"

// FinalDiscard reports whether a release was discarded with reason for a
// torrent no one can use, whoever sends it: its files would go outside its
// folder or onto the files of another torrent, or it is BitTorrent v2 only.
// «Accetta comunque» would refuse it again; «Release trovate» shows it red.
func FinalDiscard(reason string) bool {
	return reason == invalidNote || reason == unsafeNote || reason == unsupportedNote
}

// unsupportedNote is the reason of a release discarded because the
// downloader cannot take its torrent (download.ErrUnsupported: BitTorrent
// v2 only, with the embedded engine).
const unsupportedNote = "torrent rifiutato: solo BitTorrent v2, il motore integrato non lo gestisce"

// refusedForGood reports whether a refusal of add is the release's fault
// whoever sends it: its files would go outside its folder
// (download.ErrUnsafePaths) or the downloader cannot take it
// (download.ErrUnsupported).
func refusedForGood(err error) bool {
	return errors.Is(err, download.ErrUnsafePaths) || errors.Is(err, download.ErrUnsupported)
}

// refusedNote is the reason of a release refused for good (refusedForGood).
func refusedNote(err error) string {
	if errors.Is(err, download.ErrUnsupported) {
		return unsupportedNote
	}
	return unsafeNote
}

// discardRefused discards for good, as a blocked one (discardGrab), a
// release refused for good (refusedForGood): the torrent is wrong, whoever
// sends it; neither the retry nor a search proposes it again. A failure to
// discard is only logged: the release was not sent either way.
func (r *run) discardRefused(ctx context.Context, g store.Grab, cause error) {
	log := r.log().With("request", r.req.ID, "release", g.Title, "hashes", g.IDs())
	if err := discardGrab(ctx, r.Store, g, refusedNote(cause)); err != nil {
		log.Error("cannot discard a release refused for good", "err", err)
		return
	}
	log.Warn("release refused for good (unsafe paths or not supported), discarded", "err", cause)
	if r.excluded == nil {
		r.excluded = map[string]bool{}
	}
	for _, id := range append([]string{g.ReleaseID}, g.IDs()...) {
		if id != "" {
			r.excluded[id] = true
		}
	}
}

// fetchError marks a failure to get the .torrent file or magnet link.
type fetchError struct{ err error }

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

// send hands the release to qBittorrent, unless it is already there, and
// records the grab. The torrent goes in the app's category only: the
// qBittorrent client adds nothing anywhere else. The file is fetched with no
// lock held (fetch): with an error of leavesItem nothing is written.
func (r *run) send(ctx context.Context, p *Pick) (store.Grab, error) {
	payload, err := r.fetch(ctx, p)
	if err != nil {
		return store.Grab{}, err
	}
	return r.add(ctx, p, payload)
}

// add hands a fetched release to qBittorrent, unless it is already there,
// and records the grab. A torrent discarded for the request is not sent,
// whatever ID its release has (errDiscardedTorrent). then writes more in the
// transaction that records each grab.
func (r *run) add(ctx context.Context, p *Pick, payload indexer.Payload, then ...reservedHook) (store.Grab, error) {
	// Before anything is written, and for a torrent already in the downloader too.
	if err := r.mayChoose(ctx, r.req.ID, ByProgram); err != nil {
		return store.Grab{}, err
	}
	rel := p.Release
	hs, err := payload.Hashes()
	switch {
	case err != nil && rel.InfoHash == "":
		return store.Grab{}, &fetchError{fmt.Errorf("read info hash of %q: %w", rel.Title, err)}
	case err != nil:
		hs = indexer.Hashes{V1: rel.InfoHash}
	case rel.InfoHash != "" && hs.V1 != "" && rel.InfoHash != hs.V1:
		r.log().Warn("indexer info hash differs from the torrent's, using the torrent's", "release", rel, "torrent", hs.V1)
	}
	hash := hs.Primary()
	if hash == "" {
		hash = rel.InfoHash
	}

	method := "magnet"
	opts := download.AddOptions{}
	if len(payload.Torrent) > 0 {
		method = "torrent"
		opts.Files = []download.TorrentFile{{Name: torrentFileName(rel.Title), Data: payload.Torrent}}
	} else {
		opts.URLs = []string{payload.Magnet}
	}

	if err := r.refuseDiscarded(ctx, rel, torrentIDs(rel, payload)); err != nil {
		return store.Grab{}, err
	}
	if err := r.refuseSetAside(ctx, p, rel, torrentIDs(rel, payload)); err != nil {
		return store.Grab{}, err
	}

	if err := r.lookAgain(ctx, p, payload, 0); err != nil {
		return store.Grab{}, err
	}

	existing, err := r.Torrents.List(ctx)
	if err != nil {
		return store.Grab{}, fmt.Errorf("check the downloader: %w", err)
	}
	inQBT := findTorrent(existing, hs.All()...) != nil
	if inQBT {
		method = "existing"
	}

	// The grab is recorded first, in the transaction that checks that no
	// grab covers the item: whatever came meanwhile (an adoption by hand,
	// another search) wins and this release is not sent. The server and the
	// command line are two processes, so the check cannot be done earlier or
	// in memory.
	want := store.Grab{
		RequestID: r.req.ID, Season: p.Season, Episode: p.Episode, ReleaseID: rel.ID(), InfoHash: hash, ExtraHashes: otherIDs(hash, hs.All()),
		Title: rel.Title, Indexer: rel.Indexer, Size: rel.Size, Score: p.Decision.Score, Quality: p.Decision.Quality, Method: method,
	}
	if err := r.markRetry(ctx, &want, p); err != nil {
		return store.Grab{}, err
	}
	// A pack of several seasons has a grab for each of its seasons, on the
	// same torrent, reserved together (deviation 13).
	seasons := r.packSeasons(p)
	if len(seasons) > 1 {
		// A pack with seasons not free is sent for the free ones only, the
		// season searched among them: no season is added (K4c).
		sc, err := r.seriesScope(ctx)
		if err != nil {
			return store.Grab{}, err
		}
		p.Use = search.PackUse(release.Parse(rel.Title), sc, p.Season)
		if p.Use != nil {
			seasons = p.Use
		}
	}
	before, err := r.Store.Grabs(ctx, r.req.ID)
	if err != nil {
		return store.Grab{}, err
	}
	var reservedGrabs []store.Grab
	var err2 error
	if len(seasons) > 1 {
		reservedGrabs, err2 = r.reservePack(ctx, want, seasons, then...)
	} else {
		var g store.Grab
		if p.view != nil {
			g, err2 = r.reserveFor(ctx, want, p, then...)
		} else {
			g, err2 = r.reserveGrab(ctx, want, pickTarget(p, r.req.Kind == string(tmdb.KindShow)), then...)
		}
		if err2 == nil {
			reservedGrabs = []store.Grab{g}
		}
	}
	err = err2
	switch {
	case errors.Is(err, ErrItemCovered):
		r.searchDiscarded(ctx, p, err)
		return store.Grab{}, err
	case err != nil && !errors.Is(err, store.ErrDuplicate):
		return store.Grab{}, err
	}
	if inQBT {
		r.log().Info("torrent already in the downloader, not adding it again", "request", r.req.ID, "release", rel)
	} else if err := r.handOver(ctx, r.req.ID, ByProgram, opts); err != nil {
		if noAnswer(ctx, err) {
			// The torrent may be there: the rows stay reserved, and settleOne
			// decides with the client in front.
			r.log().Warn("the downloader did not answer to a send: its row stays reserved", "request", r.req.ID, "release", rel, "err", err)
			return store.Grab{}, err
		}
		for _, g := range reservedGrabs {
			if derr := r.takeBackReserved(ctx, g, before); derr != nil {
				r.log().Error("cannot take back the grab of a torrent the downloader refused", "request", r.req.ID, "grab", g.ID, "err", derr)
			}
		}
		if refusedForGood(err) {
			r.discardRefused(ctx, want, err)
		}
		return store.Grab{}, err
	}
	if len(reservedGrabs) == 0 {
		return store.Grab{}, nil // sent by an earlier run that did not finish
	}
	g := reservedGrabs[0]
	for i := range reservedGrabs {
		if err := r.Store.SetGrabState(ctx, reservedGrabs[i].ID, store.GrabDownloading); err != nil {
			return store.Grab{}, err
		}
		reservedGrabs[i].State = store.GrabDownloading
		if reservedGrabs[i].Season == p.Season {
			g = reservedGrabs[i]
		}
	}
	if len(seasons) > 1 {
		r.packSent(ctx, p, seasons)
	}
	if text := largerText(p); text != "" {
		r.event(ctx, g, EventLargerSent, text, false)
	}
	if p.last {
		r.event(ctx, g, EventLastChoice, lastChoiceText(p)+": "+g.Title, false)
	}
	r.Wake() // the monitor looks at it now, and then often
	r.log().Info("sent to the downloader", "request", r.req.ID, "season", p.Season, "episode", p.Episode, "release", rel,
		"score", p.Decision.Score, "quality", p.Decision.Quality, "method", method, "downloader", download.Kind(r.Torrents))
	r.logSavePath(ctx, append([]string{hash}, hs.All()...)...)
	return g, nil
}

// ErrItemCovered is returned instead of sending a release when the item
// already has a grab (active, imported or adopted by hand): the search is
// discarded and nothing about the item changes. It is an ErrAlreadySent.
var ErrItemCovered = fmt.Errorf("%w: la voce è già coperta da un download", ErrAlreadySent)

// EventSearchDiscarded is the event of a search whose release was not sent.
const EventSearchDiscarded = "search_discarded"

// pickTarget is what a chosen release holds: the movie, the season or the
// episodes of the pick and of its name.
func pickTarget(p *Pick, show bool) AdoptTarget {
	if p.Episode == 0 {
		return targetOf(show, p.Season, nil)
	}
	// An episode of season 0 of a show is a special: the movie is (0, 0).
	return targetOf(show, p.Season, sortedCopy(append([]int{p.Episode}, release.Parse(p.Release.Title).Episodes...)))
}

// reserveGrab records a grab unless another one covers what it holds, in one
// transaction. The grab of the same release is not a cover: it is the same
// send, resumed; if it was replaced it comes back to life.
func (s *Service) reserveGrab(ctx context.Context, g store.Grab, tg AdoptTarget, then ...reservedHook) (store.Grab, error) {
	return s.reserveWith(ctx, g, func(grabs []store.Grab, imports []store.Import) []store.Grab {
		return coveringGrabs(grabs, imports, tg, g.ReleaseID)
	}, nil, then...)
}

// reserveFor is reserveGrab for the pick p of a season: only what it is
// searched for must be free, and it must still fit what the season has.
func (s *Service) reserveFor(ctx context.Context, g store.Grab, p *Pick, then ...reservedHook) (store.Grab, error) {
	wanted := max(p.Episode, p.For)
	return s.reserveWith(ctx, g, func(grabs []store.Grab, imports []store.Import) []store.Grab {
		if wanted > 0 {
			return coveringGrabs(grabs, imports, targetOf(true, g.Season, []int{wanted}), g.ReleaseID)
		}
		return livePacks(grabs, g.Season, g.ReleaseID) // one that gives nothing does not fit
	}, func(grabs []store.Grab, imports []store.Import) error {
		f, err := p.view.with(grabs, imports).fitOf(g, wanted)
		switch {
		case err != nil:
			return err
		case (f.keeps || f.sure()) && !p.looked:
			return errFilesUnknown
		case f.sure() && !p.untold:
			return p.goesWith(p.inside, "", grabs)
		}
		return nil
	}, then...)
}

// reservedHook writes more in the transaction that records the grab g.
type reservedHook func(ctx context.Context, tx *store.Store, g store.Grab) error

// reserveWith records g unless covering finds a download of what it is for,
// or fits says why it is to be left now.
func (s *Service) reserveWith(ctx context.Context, g store.Grab, covering func([]store.Grab, []store.Import) []store.Grab, fits func([]store.Grab, []store.Import) error, then ...reservedHook) (store.Grab, error) {
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		grabs, err := tx.Grabs(ctx, g.RequestID)
		if err != nil {
			return err
		}
		imports, err := tx.Imports(ctx, g.RequestID)
		if err != nil {
			return err
		}
		if c := covering(grabs, imports); len(c) > 0 {
			return fmt.Errorf("%w (%s, %s)", ErrItemCovered, c[0].Title, stateText(c[0].State))
		}
		if fits != nil {
			if err := fits(grabs, imports); err != nil {
				return err
			}
		}
		g.State = store.GrabReserved
		g, err = addOrRevive(ctx, tx, grabs, g, then...)
		return err
	})
	return g, err
}

// addOrRevive records the reserved grab g, inside the transaction tx that
// read grabs. The same release in the same season can be there already: a
// replaced grab (a torrent in conflict, whose release is not discarded)
// takes a new life on its row, with the torrent of now; any other is a send
// not finished (store.ErrDuplicate). then writes more with it.
func addOrRevive(ctx context.Context, tx *store.Store, grabs []store.Grab, g store.Grab, then ...reservedHook) (store.Grab, error) {
	g, err := addOrReviveRow(ctx, tx, grabs, g)
	if err == nil {
		err = tx.RestartWaits(ctx, g.RequestID, g.Season)
	}
	for _, more := range then {
		if err == nil {
			err = more(ctx, tx, g)
		}
	}
	return g, err
}

func addOrReviveRow(ctx context.Context, tx *store.Store, grabs []store.Grab, g store.Grab) (store.Grab, error) {
	i := slices.IndexFunc(grabs, func(o store.Grab) bool {
		return o.Season == g.Season && o.ReleaseID == g.ReleaseID && o.State == store.GrabReplaced
	})
	if i < 0 {
		return tx.AddGrab(ctx, g)
	}
	g.ID = grabs[i].ID
	g, err := tx.ResendGrab(ctx, g)
	if err != nil {
		return g, err
	}
	g.State = store.GrabReserved
	return g, tx.SetGrabState(ctx, g.ID, store.GrabReserved)
}

// takeBackReserved undoes the reservation of a send that failed: the grab
// goes, or is replaced again if it was so in before, the grabs read
// earlier under the same lock.
func (s *Service) takeBackReserved(ctx context.Context, g store.Grab, before []store.Grab) error {
	i := slices.IndexFunc(before, func(o store.Grab) bool { return o.ID == g.ID })
	if i < 0 {
		return s.Store.DeleteGrab(ctx, g.ID)
	}
	g.State, g.Note, g.Progress, g.ProgressAt = store.GrabReplaced, before[i].Note, before[i].Progress, before[i].ProgressAt
	return s.Store.UpdateGrab(ctx, g)
}

// packSeasons are the seasons of a pack of several seasons that p sends, nil
// for any other pick.
func (r *run) packSeasons(p *Pick) []int {
	if r.req.Kind != string(tmdb.KindShow) || p.Episode != 0 {
		return nil
	}
	info := release.Parse(p.Release.Title)
	if !info.MultiSeason() {
		return nil
	}
	return search.PackSeasons(info, regularSeasons(r.show))
}

// regularSeasons are the regular seasons of a show (TMDB) with their
// episodes.
func regularSeasons(sh tmdb.Show) map[int]int {
	out := map[int]int{}
	for _, sn := range sh.Seasons {
		if sn.Number > 0 {
			out[sn.Number] = sn.EpisodeCount
		}
	}
	return out
}

// packNote is the note of a season sent with the pack p: «pacchetto
// stagione», «pacchetto serie S01-S04», and for a pack sent for some of its
// seasons what search.PartNote says.
func (r *run) packNote(p *Pick) string {
	seasons := r.packSeasons(p)
	switch {
	case p.overGap:
		return OverGapNote
	case len(seasons) <= 1:
		return "pacchetto stagione"
	case p.Use != nil:
		return search.PartNote(seasons, p.Use)
	}
	return PackNote(seasons)
}

// PackNote is the note of the seasons sent with a pack of several seasons.
func PackNote(seasons []int) string {
	if len(seasons) == 0 {
		return "pacchetto serie"
	}
	return fmt.Sprintf("pacchetto serie S%02d-S%02d", seasons[0], seasons[len(seasons)-1])
}

// reservePack records a grab of the pack want for every season of it, in
// one transaction, unless another grab covers one of them: then none. A
// season that already has the grab of this release keeps it (the same send,
// resumed), alive again if it was replaced; store.ErrDuplicate when every
// season has it.
func (s *Service) reservePack(ctx context.Context, want store.Grab, seasons []int, then ...reservedHook) ([]store.Grab, error) {
	var out []store.Grab
	err := s.Store.Tx(ctx, func(tx *store.Store) error {
		out = nil
		grabs, err := tx.Grabs(ctx, want.RequestID)
		if err != nil {
			return err
		}
		imports, err := importsIfPartial(ctx, tx, grabs)
		if err != nil {
			return err
		}
		for _, n := range seasons {
			if c := coveringGrabs(grabs, imports, targetOf(true, n, nil), want.ReleaseID); len(c) > 0 {
				return fmt.Errorf("%w (%s, %s)", ErrItemCovered, c[0].Title, stateText(c[0].State))
			}
		}
		for _, n := range seasons {
			g := want
			g.Season, g.Episode, g.State = n, 0, store.GrabReserved
			g, err := addOrRevive(ctx, tx, grabs, g, then...)
			if errors.Is(err, store.ErrDuplicate) {
				continue
			}
			if err != nil {
				return err
			}
			out = append(out, g)
		}
		if len(out) == 0 {
			return fmt.Errorf("add the grabs of %s: %w", want.ReleaseID, store.ErrDuplicate)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// packSent marks sent the seasons of a pack other than the one searched
// (its state is written by whoever searched it): the scheduler does not
// search them meanwhile.
func (r *run) packSent(ctx context.Context, p *Pick, seasons []int) {
	for _, n := range seasons {
		if n == p.Season {
			continue
		}
		if err := r.Store.SetItem(ctx, r.req.ID, n, 0, store.StateSent, r.packNote(p)); err != nil {
			r.log().Error("save the state of a season of a pack", "request", r.req.ID, "season", n, "err", err)
		}
		if err := r.Store.DropUnsentEpisodes(ctx, r.req.ID, n); err != nil {
			r.log().Error("drop the episodes not sent under a pack", "request", r.req.ID, "season", n, "err", err)
		}
	}
	if err := r.reload(ctx); err != nil {
		r.log().Error("read the request again after a pack", "request", r.req.ID, "err", err)
	}
}

// searchDiscarded logs and records that a release was not sent because the
// item is covered.
func (r *run) searchDiscarded(ctx context.Context, p *Pick, cause error) {
	r.log().Info("search discarded: the item is already covered by a download", "request", r.req.ID,
		"season", p.Season, "episode", p.Episode, "release", p.Release, "cause", cause.Error())
	msg := fmt.Sprintf("ricerca scartata: voce già coperta da un download (release non inviata: %s)", p.Release.Title)
	if err := r.Store.AddEvent(ctx, store.Event{RequestID: r.req.ID, Kind: EventSearchDiscarded, Message: msg}); err != nil {
		r.log().Error("save event", "request", r.req.ID, "err", err)
	}
}

// addedWait is how long to wait before each new read of a torrent just sent:
// qBittorrent adds torrents in the background.
var addedWait = []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second}

// otherIDs returns the ids other than primary (which is always the first).
func otherIDs(primary string, ids []string) []string {
	var out []string
	for _, id := range ids {
		if id != primary {
			out = append(out, id)
		}
	}
	return out
}

// waitTorrent reads a torrent just sent, waiting for qBittorrent to list it.
func (s *Service) waitTorrent(ctx context.Context, ids ...string) (download.Torrent, error) {
	waits := s.AddedWait
	if waits == nil {
		waits = addedWait
	}
	for i := 0; ; i++ {
		t, err := getTorrent(ctx, s.Torrents, ids...)
		if !errors.Is(err, download.ErrNoTorrent) || i == len(waits) {
			return t, err
		}
		select {
		case <-ctx.Done():
			return download.Torrent{}, ctx.Err()
		case <-time.After(waits[i]):
		}
	}
}

// logSavePath logs where qBittorrent actually saves a torrent just sent, and
// warns when that is not QBT_SAVE_PATH (e.g. a path that does not exist in
// the qBittorrent container). It only logs: a failure here does not undo
// the send.
func (s *Service) logSavePath(ctx context.Context, ids ...string) {
	hash := ""
	if len(ids) > 0 {
		hash = ids[0]
	}
	t, err := s.waitTorrent(ctx, ids...)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		s.log().Warn("cannot read the save path of the torrent just sent", "hash", hash, "err", err)
		return
	}
	s.log().Info("torrent save path", "hash", hash, "name", t.Name,
		"save_path", t.SavePath, "content_path", t.ContentPath, "save_root", s.SavePath, "downloader", download.Kind(s.Torrents))
	if s.SavePath != "" && filepath.Clean(t.SavePath) != filepath.Clean(s.SavePath) {
		s.log().Warn("the downloader saves the torrent outside its folder of the downloads: with qBittorrent QBT_SAVE_PATH must be the path as qBittorrent sees it",
			"hash", hash, "save_path", t.SavePath, "save_root", s.SavePath)
	}
}

// torrentFileName makes a safe file name for the .torrent uploaded to qBittorrent.
func torrentFileName(title string) string {
	name := strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
			return c
		}
		return '_'
	}, title)
	if len(name) > 100 {
		name = name[:100]
	}
	return name + ".torrent"
}
