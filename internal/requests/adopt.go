package requests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// Adoption links a torrent chosen by hand to the item of a request: it
// becomes a grab like the ones the search sends, so the monitor follows it
// and the import places it, but it never goes through the scoring. The
// messages of these errors are what the user reads, so they are in Italian.
var (
	// ErrAdoptTarget is returned when the season or the episodes cannot be
	// read from the name of the torrent and none were given.
	ErrAdoptTarget = errors.New("non riesco a leggere stagione ed episodi dal nome del torrent: indicali a mano")
	// ErrAdoptBadTarget is returned for a season or episodes the request does not have.
	ErrAdoptBadTarget = errors.New("stagione o episodi non validi per questa richiesta")
	// ErrAdoptSpecialPack is returned for the whole season 0 of a show: the
	// specials are linked one by one, never as a pack.
	ErrAdoptSpecialPack = fmt.Errorf("%w: le puntate speciali (stagione 0) si collegano una per una: indica gli episodi, la stagione 0 intera non si può collegare", ErrAdoptBadTarget)
	// ErrAdoptLinked is returned for a torrent the request already has.
	ErrAdoptLinked = errors.New("il torrent è già collegato a questa richiesta")
	// ErrAdoptShared is returned for a torrent that belongs to another request.
	ErrAdoptShared = errors.New("il torrent è già collegato a un'altra richiesta")
	// ErrAdoptCovered is returned when the item already has a torrent and
	// replacing it was not asked for.
	ErrAdoptCovered = errors.New("la voce ha già un download")
	// ErrAdoptImported is returned when the torrent to replace is already imported.
	ErrAdoptImported = errors.New("la voce ha già un download importato in libreria: non si può sostituire")
	// ErrAdoptNoLibrary is joined to ErrAdoptImported when an imported grab
	// would be replaced with no library set: nothing would import the new
	// download, so the old one would wait for it for ever.
	ErrAdoptNoLibrary = errors.New("non c'è una libreria impostata (MOVIES_DIR e TV_DIR): una voce già importata non si può sostituire")
	// ErrAdoptChanged is returned when what was planned is no longer true.
	ErrAdoptChanged = errors.New("la situazione è cambiata dopo il piano: riprova")
)

// UserError is an error whose message is meant to be read by the person (it
// is in Italian and holds no address or secret), as opposed to one that goes
// to the log.
type UserError struct{ Err error }

func (e *UserError) Error() string { return e.Err.Error() }
func (e *UserError) Unwrap() error { return e.Err }

func userErrorf(format string, args ...any) error { return &UserError{fmt.Errorf(format, args...)} }

// IsUserError reports whether the message of err is one to show: the errors
// of the adoption and of the choice of a release, which say what is wrong.
func IsUserError(err error) bool {
	var ue *UserError
	for _, target := range []error{ErrAdoptTarget, ErrAdoptBadTarget, ErrAdoptSpecialPack, ErrAdoptLinked, ErrAdoptShared, ErrAdoptCovered, ErrAdoptImported, ErrAdoptChanged,
		ErrChooseGone, ErrChooseRefused, ErrBrowseWrongEpisode, ErrNoIndexer,
		ErrReviveMixed, ErrRevivePack, ErrReviveWaiting, ErrReviveRetiring, ErrReviveReplacerActive, ErrReviveHalfway, ErrReviveSwap,
		ErrCancelChanged, ErrCancelNothing, ErrCancelSwap, ErrCancelPartial, ErrCancelImported, ErrCancelOldGone, ErrCancelRetiring,
		ErrCancelSending, ErrCancelBusy} {
		if errors.Is(err, target) {
			return true
		}
	}
	return errors.As(err, &ue)
}

// MethodAdopted is the method of a grab made by adoption.
const MethodAdopted = "adopted"

// MethodManual is the method of a grab of a release found by a search and
// chosen by hand. Unlike an adopted one, the monitor may replace it when it
// stalls, as it does for a release the search chose.
const MethodManual = "manual"

// MethodUpgrade is the method of a grab made by the automatic replacement of
// a library item below 1080p (D48). It counts as an automatic grab, not as
// one chosen by hand, in every branch that looks at the method, except that
// a blocked one never looks for an alternative (the search of the interval
// is the alternative) and is never removed because of a conflict.
const MethodUpgrade = "upgrade"

// EventAdopted is the event of a torrent linked by hand.
const EventAdopted = "adopted"

// EventChosen is the event of a release chosen by hand from the search.
const EventChosen = "chosen"

// EventUpgradeSent is the event of a release sent by the automatic
// replacement of an item below 1080p (D48), in place of EventChosen.
const EventUpgradeSent = "upgrade_sent"

// coveredHint ends the message of ErrAdoptCovered, which is read on the
// command line, where -replace exists.
const coveredHint = "; per sostituirlo usa -replace"

// CoveredMessage is the message of an error without what only the command
// line can do ("usa -replace"), for the web interface.
func CoveredMessage(err error) string { return strings.TrimSuffix(err.Error(), coveredHint) }

// TargetKind says what an AdoptTarget holds. The constructors and the sites
// that build a target assign it (targetOf, adoptTarget); the zero value,
// TargetUnset, is a target that does not say: it reads as it always did (no
// season and no episodes is the movie, a season with or without episodes is
// that), and season 0 with episodes is not valid for anything.
type TargetKind int

const (
	TargetUnset    TargetKind = iota // not said: read from the fields, as before
	TargetMovie                      // the movie (the item (0, 0))
	TargetSeason                     // a whole season
	TargetEpisodes                   // episodes of a season
	TargetSpecial                    // specials: episodes of season 0 of a show, never none
)

// AdoptTarget says what the torrent holds: nothing for a movie, a season
// (Episodes empty: the whole season) or episodes of a season.
//
// Season 0 with no episodes is the movie (the item (0, 0)); the specials of a
// show are the episodes of season 0, and a target that holds them says so
// itself (Kind TargetSpecial): the kind is never deduced from Season == 0 once
// it is set, and a target of season 0 with episodes that does not say it is
// not valid for a movie nor for a show.
type AdoptTarget struct {
	Season   int
	Episodes []int
	Kind     TargetKind
}

// targetOf makes the target of a season and episodes read from a grab or a
// pick of a request, with its kind: the movie of a movie, the season or
// episodes of a show and, for a show only, the episodes of season 0 as
// specials. A movie with season 0 and episodes (which never exists) stays
// unset, so that it is refused, never taken for a special.
func targetOf(show bool, season int, episodes []int) AdoptTarget {
	t := AdoptTarget{Season: season, Episodes: episodes}
	switch {
	case !show && season == 0 && len(episodes) == 0:
		t.Kind = TargetMovie
	case !show:
	case season == 0 && len(episodes) > 0:
		t.Kind = TargetSpecial
	case season > 0 && len(episodes) == 0:
		t.Kind = TargetSeason
	case season > 0:
		t.Kind = TargetEpisodes
	}
	return t
}

// kind is Kind, or for TargetUnset what the fields said before kinds existed.
func (t AdoptTarget) kind() TargetKind {
	switch {
	case t.Kind != TargetUnset:
		return t.Kind
	case t.Season == 0 && len(t.Episodes) == 0:
		return TargetMovie
	case t.Season > 0 && len(t.Episodes) == 0:
		return TargetSeason
	case t.Season > 0:
		return TargetEpisodes
	}
	return TargetUnset
}

// clone copies the target, episodes included.
func (t AdoptTarget) clone() AdoptTarget {
	t.Episodes = slices.Clone(t.Episodes)
	return t
}

// IsSpecial reports whether the target holds specials.
func (t AdoptTarget) IsSpecial() bool { return t.kind() == TargetSpecial }

// Movie reports whether the target is a movie.
func (t AdoptTarget) Movie() bool { return t.kind() == TargetMovie }

// Pack reports whether the target is a whole season.
func (t AdoptTarget) Pack() bool { return t.kind() == TargetSeason }

// String writes the target for a message: "film", "S01" or "S01E02E03".
func (t AdoptTarget) String() string {
	switch {
	case t.IsSpecial():
		return "speciale " + t.marker()
	case t.Movie():
		return "film"
	case t.Pack():
		return fmt.Sprintf("S%02d (stagione intera)", t.Season)
	}
	return t.marker()
}

// marker writes the target as a release name does: "S01" or "S01E02E03".
func (t AdoptTarget) marker() string {
	var b strings.Builder
	fmt.Fprintf(&b, "S%02d", t.Season)
	for _, e := range t.Episodes {
		fmt.Fprintf(&b, "E%02d", e)
	}
	return b.String()
}

// AdoptRequest asks to link a torrent to a request. Exactly one of Hash (a
// torrent already in our category) and Payload (a magnet link or .torrent
// to send to qBittorrent) is set.
type AdoptRequest struct {
	// By is who chose the torrent: the program, unless the person is said.
	By        Chooser
	RequestID int64
	Hash      string
	Payload   *indexer.Payload
	Target    *AdoptTarget // nil: read from the name of the torrent
	Replace   bool         // replace the grabs that already hold the target; an imported one only by a swap (D36) when importedReplaceable, else ErrAdoptImported
	// ForceNow: a replaced torrent complete and below the minimum ratio
	// (embedded engine) goes at once, with its files, instead of seeding
	// to the minimum: only ever on an explicit choice (disposal.go).
	ForceNow bool
	Chosen   *Chosen // set when the torrent is a release of a search chosen by hand
	// Revive is the id of a replaced grab of the request that the release
	// chosen by hand brings back (D40, revive.go): its torrent is taken up
	// again, or the release is sent again on the same row (then Payload is
	// set). Only PlanChoose sets it.
	Revive int64
	// ForTitle: the torrent is for a movie or show that has no request yet
	// (RequestID is 0). The plan is made against the request as it would be
	// made, and nothing is stored: AdoptForTitle creates the request in the
	// transaction that records the grab. Only PlanAdoptForTitle sets it.
	ForTitle *TitleRef
	// AddSeason: the torrent is for a season the request (RequestID) does
	// not have yet. The plan is made against the request with that season
	// added in memory, and nothing is stored: Adopt adds the season in the
	// transaction that records the grab, so a plan that is dropped, or a
	// grab that cannot be recorded, leaves the request as it was. PlanAdopt
	// sets it to 0 in the plan when the request has the season already.
	AddSeason int
	// SeasonFromName: the season is not known before the torrent is read
	// (the form says "from the name"). If the season the name says is not in
	// the request, PlanAdopt plans as for AddSeason with that season, so the
	// confirmation adds it. Ignored when Target is given. PlanAdopt clears it
	// in the plan.
	SeasonFromName bool
}

// TitleRef is a movie or show with no request: what the request that the
// adoption would create is made of (Service.Create reads the rest from TMDB).
type TitleRef struct {
	Kind    tmdb.Kind
	TMDBID  int
	Seasons []int // the seasons asked for (a show); none for a movie
	ByHand  *bool // who chooses its releases from then on (WithChoice); nil: as the settings say
	// SpecialsOnly: a show made only for the specials the torrent holds, with
	// no season asked for. PlanAdoptForTitle sets it, for a show with no
	// seasons and a target that is explicitly of specials (never from season
	// 0 alone); the request that the confirmation creates has season 0 saved
	// from TMDB, the specials of the target sent, and no season item.
	SpecialsOnly bool
	// EpisodesOf: a show made only for the episodes of this season (not the
	// specials) that the torrent holds, with no season asked for. PlanAdoptForTitle
	// sets it, for a show with no seasons and a target of episodes of a season;
	// the request that the confirmation creates has that season saved from TMDB,
	// the episodes of the target sent, and no item of the season itself.
	EpisodesOf int
}

// AdoptTitleRequest asks for the plan of a torrent for a title with no
// request, as AdoptRequest does for a request.
type AdoptTitleRequest struct {
	By      Chooser // as AdoptRequest.By
	Title   TitleRef
	Hash    string
	Payload *indexer.Payload
	Target  *AdoptTarget // nil: read from the name of the torrent
	Chosen  *Chosen      // set when the torrent is a release of a search chosen by hand, as AdoptRequest.Chosen
}

// Chosen is the release of a search that the adoption is for.
type Chosen struct {
	ReleaseID string
	Indexer   string
	Score     int
	Quality   string
	Size      int64  // from the search; the torrent may not tell (a magnet)
	Refused   string // why the search refused it, in Italian; empty when it was accepted
	OverLimit bool   // above the size limit
	// Method is the method of the grab made: "" means MethodManual (the
	// choice by hand); MethodUpgrade for the automatic replacement (D48).
	Method string
	// Silent and SilentSince go on the grab (retry.go).
	Silent      []string
	SilentSince time.Time
}

// maxEpisode is the highest number read as an episode, as in the names of the
// releases (four digits); maxEpisodes how many a list may have.
const maxEpisode, maxEpisodes = 9999, 1000

// ParseEpisodes reads "1,2,3", "1-6" or a mix such as "1-3,5".
func ParseEpisodes(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil || a <= 0 || a > maxEpisode {
			return nil, fmt.Errorf("episodio non valido %q", part)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(strings.TrimSpace(hi)); err != nil || b < a || b > maxEpisode || b-a > 200 {
				return nil, fmt.Errorf("intervallo non valido %q", part)
			}
		}
		if len(out)+b-a >= maxEpisodes {
			return nil, fmt.Errorf("troppi episodi: al massimo %d", maxEpisodes)
		}
		for e := a; e <= b; e++ {
			out = append(out, e)
		}
	}
	return out, nil
}

// ReplacePlan is a grab that the adoption replaces.
type ReplacePlan struct {
	Grab   store.Grab
	Remove bool   // its torrent goes (removed, or left to seed to the minimum: Seed.Retire)
	Note   string // in Italian: what happens to its torrent
	// Seed is the decision of disposal.go for its torrent, with a
	// downloader that seeds to a minimum ratio; Files: its files go with it
	// (inside the folder of the downloads, not those of the new torrent).
	Seed  SeedState
	Files bool
	// FilesWhy: why its files stay (filesVerdict), when they do.
	FilesWhy string
	// Imported: the old grab is in the library (D36). Its torrent is not
	// touched by the adoption: it seeds on until the new grab is imported
	// (replacementPath, finishReplacement), and the swap import then takes
	// the library files of the old one away.
	Imported bool
	// LibraryFiles: the library files that go away (the dests of the imports
	// rows of the old grab, sorted). The files of the new torrent are not
	// known at the time of the plan (a magnet has no metadata yet), so the
	// ones the new release puts at the same dest are NOT subtracted here:
	// they are kept at run time, when removalOf takes every new dest out of
	// the list. So this list can be longer than what is deleted, never
	// shorter.
	LibraryFiles []string
}

// AdoptFile is a file of the torrent.
type AdoptFile struct {
	Name string
	Size int64
}

// AdoptPlan is what an adoption will do. PlanAdopt builds it without
// changing anything, so it can be shown and confirmed first.
type AdoptPlan struct {
	AdoptRequest // with Target resolved
	Request      store.Request
	InfoHash     string   // lower-case hex: v1, or v2 cut to 40 digits when the torrent has no v1
	ExtraHashes  []string // the other hashes the torrent is known by (v2, v2 cut to 40...)
	Name         string   // name of the torrent
	Size         int64
	Title        string // title of the grab
	Quality      string
	InQBT        bool // already in qBittorrent, in our category
	// Manual: a torrent added by hand to the embedded engine (not of the
	// requests): the confirmation makes it one of the requests
	// (Controller.Adopt) before it records the grab, and gives it back to
	// the hand (Release) if the grab cannot be recorded.
	Manual bool
	// Pack: the torrent is the pack of several seasons the request has for
	// another season (message 591, 2): linked, with nothing sent.
	Pack     bool
	Complete bool // fully downloaded
	Files    []AdoptFile
	Replaces []ReplacePlan
	// Revive: the plan brings a replaced grab back (D40) instead of making a new one.
	Revive  *RevivePlan
	Imports []string // where the files would go in the library
	// Inside is which episodes the files have; nil for a movie.
	Inside   *PlanInside
	Warnings []string // in Italian: things to read before confirming
	// unfit is why a person may want it, and the automatic replacement never
	// does: for what its files are it would be undone (upgrade_undo.go).
	unfit error
}

// PlanAdopt checks that the torrent can be linked and says what will happen.
func (s *Service) PlanAdopt(ctx context.Context, ar AdoptRequest) (AdoptPlan, error) {
	if ar.ForTitle != nil {
		return s.PlanAdoptForTitle(ctx, AdoptTitleRequest{By: ar.By, Title: *ar.ForTitle, Hash: ar.Hash, Payload: ar.Payload, Target: ar.Target, Chosen: ar.Chosen})
	}
	if ar.AddSeason != 0 {
		subj, err := s.seasonSubject(ctx, ar)
		if err != nil {
			return AdoptPlan{}, err
		}
		ar.AddSeason = subj.addSeason // 0: the request has it already, nothing is added
		return s.planSubject(ctx, ar, subj)
	}
	plan, err := s.planAdopt(ctx, ar)
	var miss *seasonNotInRequestError
	if !ar.SeasonFromName || ar.Target != nil || ar.Revive != 0 || !errors.As(err, &miss) {
		plan.SeasonFromName = false
		return plan, err
	}
	// The season of the name is not in the request: it is added, if the show
	// has it, by the confirmation (TMDB is read here, with no lock).
	ar.SeasonFromName, ar.AddSeason = false, miss.season
	subj, err := s.seasonSubject(ctx, ar)
	if err != nil {
		return AdoptPlan{}, err
	}
	ar.AddSeason = subj.addSeason
	return s.planSubject(ctx, ar, subj)
}

// seasonNotInRequestError is ErrAdoptBadTarget for a season the request does
// not have; it says which, so that a season read from the name can be added.
type seasonNotInRequestError struct{ season int }

func (e *seasonNotInRequestError) Error() string {
	return fmt.Sprintf("%v: la stagione %d non è nella richiesta (aggiungila con request add -seasons)", ErrAdoptBadTarget, e.season)
}

func (e *seasonNotInRequestError) Unwrap() error { return ErrAdoptBadTarget }

// adoptSubject is what a torrent is linked to: a request in the store, or,
// for a title with no request, the request as it would be made (ID 0, with
// its items): nothing of it is in the store.
type adoptSubject struct {
	req         store.Request
	items       []store.Item // only for a provisional request
	provisional bool
	// total: the episodes of the season of the target, read from TMDB
	// before the lock of the title (only for a provisional request, which
	// has none saved; totalRead tells it was read).
	total     int
	totalRead bool
	// addSeason: the season that the confirmation adds to the request (a
	// request in the store, with that season in items only in memory);
	// season is what TMDB says of it, read before any lock, to be saved
	// after the confirmation (nil when it could not be read).
	addSeason int
	season    *tmdb.Season
	// specials: season 0 as TMDB lists it, for a request of specials only
	// that does not exist yet: what the special of the target is checked
	// against and what the confirmation saves with the request. Read before
	// any lock.
	specials *tmdb.Season
	// episodesOf: the season of a request of episodes only that does not
	// exist yet; season holds what TMDB says of it (the episodes of the target
	// are checked against it, and the confirmation saves it with the request).
	episodesOf int
}

// seasonSubject is the request of ar with ar.AddSeason added in memory, when
// it does not have it: what a torrent for that season is planned against.
// It reads TMDB (that the show has the season, and its episodes), so it takes
// no lock and is called before the lock of the request. The request is
// unchanged. A request that has the season already is the subject as it is
// (addSeason 0). A request that is gone is store.ErrNotFound.
func (s *Service) seasonSubject(ctx context.Context, ar AdoptRequest) (adoptSubject, error) {
	if ar.Revive != 0 {
		return adoptSubject{}, errors.New("a release cannot be brought back for a season to add")
	}
	req, err := s.Store.Request(ctx, ar.RequestID)
	if err != nil {
		return adoptSubject{}, err
	}
	if req.Kind != string(tmdb.KindShow) {
		return adoptSubject{}, userErrorf("solo una serie ha le stagioni")
	}
	items, err := s.Store.Items(ctx, req.ID)
	if err != nil {
		return adoptSubject{}, err
	}
	n := ar.AddSeason
	if slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == n && it.Episode == 0 }) {
		return adoptSubject{req: req}, nil
	}
	if s.TMDB == nil {
		return adoptSubject{}, errors.New("nessun servizio TMDB: non posso aggiungere la stagione")
	}
	sh, err := s.TMDB.Show(ctx, req.TMDBID)
	if err != nil {
		return adoptSubject{}, err
	}
	if !hasSeason(sh, n) {
		return adoptSubject{}, userErrorf("«%s» non ha la stagione %d su TMDB", sh.Title, n)
	}
	subj := adoptSubject{req: req, addSeason: n}
	// The count is known now (0 when TMDB did not say): never read under the lock.
	subj.totalRead = true
	if sd, err := s.TMDB.Season(ctx, req.TMDBID, n); err != nil {
		s.log().Warn("episodes of the season to add not read: read later", "request", req.ID, "season", n, "err", err)
	} else {
		subj.season, subj.total = &sd, len(sd.Episodes)
	}
	return subj, nil
}

// saveAddedSeason keeps what TMDB said of a season the confirmation added,
// as Create does for a season added to a request. It is not part of the
// confirmation: a failure is logged and the episodes are read later.
func (s *Service) saveAddedSeason(ctx context.Context, req store.Request, n int, sd *tmdb.Season) {
	if sd == nil {
		return
	}
	eps := make([]store.Episode, 0, len(sd.Episodes))
	for _, e := range sd.Episodes {
		eps = append(eps, store.Episode{RequestID: req.ID, Season: n, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
	}
	if err := s.Store.ReplaceSeason(ctx, req.ID, n, sd.AirDate, eps, s.now()); err != nil {
		s.log().Warn("episodes of an added season not saved: read later", "request", req.ID, "season", n, "err", err)
	}
}

// requestSubject reads the request of ar from the store.
func (s *Service) requestSubject(ctx context.Context, ar AdoptRequest) (adoptSubject, error) {
	req, err := s.Store.Request(ctx, ar.RequestID)
	return adoptSubject{req: req}, err
}

// titleSubject builds the request that adopting a torrent for the title would
// create, the way Service.Create does (requestToCreate), reading TMDB. It
// takes no lock and writes nothing.
func (s *Service) titleSubject(ctx context.Context, t TitleRef) (adoptSubject, error) {
	if s.TMDB == nil {
		return adoptSubject{}, errors.New("nessun servizio TMDB: non posso preparare la richiesta")
	}
	flags := createFlags{byHand: t.ByHand}
	if t.SpecialsOnly {
		if t.Kind != tmdb.KindShow || len(t.Seasons) > 0 {
			return adoptSubject{}, errors.New("a request of specials only is a show with no season")
		}
		flags.specialsOnly = true
	}
	if t.EpisodesOf > 0 {
		if t.Kind != tmdb.KindShow || len(t.Seasons) > 0 || t.SpecialsOnly {
			return adoptSubject{}, errors.New("a request of episodes only is a show with no season")
		}
		flags.episodesOnly = true
	}
	req, items, _, err := s.requestToCreate(ctx, t.Kind, t.TMDBID, t.Seasons, flags)
	if err != nil {
		return adoptSubject{}, err
	}
	subj := adoptSubject{req: req, items: items, provisional: true}
	if t.EpisodesOf > 0 {
		sd, err := s.TMDB.Season(ctx, t.TMDBID, t.EpisodesOf)
		if err != nil {
			return adoptSubject{}, userErrorf("non riesco a leggere da TMDB la stagione %d di «%s»: %v", t.EpisodesOf, req.Title, err)
		}
		subj.season, subj.episodesOf = &sd, t.EpisodesOf
	}
	if t.SpecialsOnly {
		sd, err := s.TMDB.Season(ctx, t.TMDBID, 0)
		if err != nil {
			return adoptSubject{}, userErrorf("non riesco a leggere da TMDB le puntate speciali di «%s»: %v", req.Title, err)
		}
		subj.specials = &sd
	}
	return subj, nil
}

// PlanAdoptForTitle is PlanAdopt for a movie or show that has no request: the
// plan is made against the request as it would be created, and nothing is
// created or stored (the request exists only once AdoptForTitle records the
// grab). A title that has a request already is refused: the page of the
// title goes to the request.
func (s *Service) PlanAdoptForTitle(ctx context.Context, tr AdoptTitleRequest) (AdoptPlan, error) {
	ar := AdoptRequest{By: tr.By, Hash: tr.Hash, Payload: tr.Payload, Target: tr.Target, Chosen: tr.Chosen}
	ref := tr.Title
	ref.Seasons = slices.Clone(ref.Seasons)
	// A show with no season and a target of specials is a request of specials
	// only: said by the kind of the target, never deduced from season 0.
	if ref.Kind == tmdb.KindShow && len(ref.Seasons) == 0 && tr.Target != nil && tr.Target.IsSpecial() {
		ref.SpecialsOnly = true
	}
	// A show with no season and a target of episodes of a season is a request
	// of those episodes only: never a whole season, never the specials.
	if ref.Kind == tmdb.KindShow && len(ref.Seasons) == 0 && !ref.SpecialsOnly && tr.Target != nil && !tr.Target.IsSpecial() && !tr.Target.Pack() && tr.Target.Season > 0 {
		ref.EpisodesOf = tr.Target.Season
	}
	ar.ForTitle = &ref
	if _, err := s.Store.RequestByTMDB(ctx, string(ref.Kind), ref.TMDBID); err == nil {
		return AdoptPlan{}, userErrorf("il titolo ha già una richiesta: riparti dalla pagina del titolo")
	} else if !errors.Is(err, store.ErrNotFound) {
		return AdoptPlan{}, err
	}
	subj, err := s.titleSubject(ctx, ref)
	if err != nil {
		return AdoptPlan{}, err
	}
	return s.planSubject(ctx, ar, subj)
}

func (s *Service) planAdopt(ctx context.Context, ar AdoptRequest) (AdoptPlan, error) {
	if ar.AddSeason != 0 {
		return AdoptPlan{}, errors.New("a season to add is planned by PlanAdopt")
	}
	subj, err := s.requestSubject(ctx, ar)
	if err != nil {
		return AdoptPlan{}, err
	}
	return s.planSubject(ctx, ar, subj)
}

// planSubject is planAdopt for the request, or the title with no request, of subj.
func (s *Service) planSubject(ctx context.Context, ar AdoptRequest, subj adoptSubject) (AdoptPlan, error) {
	req := subj.req
	plan := AdoptPlan{AdoptRequest: ar, Request: req}
	if subj.provisional {
		if ar.Revive != 0 {
			return plan, errors.New("a release cannot be brought back for a title with no request")
		}
		if ar.RequestID != 0 {
			return plan, errors.New("a plan for a title has no request")
		}
	}

	var ids []string // every hash the torrent is known by
	var rv *reviveInfo
	if ar.Revive != 0 {
		// The grab chosen again (D40): refusals first, then how it comes
		// back. In place (torrent in the client, or gone with its imports)
		// it is a plan of its own; a re-send goes on below with the payload.
		got, err := s.reviveState(ctx, req.ID, ar.Revive)
		if err != nil {
			return plan, err
		}
		if got.how != ReviveResend {
			return s.planRevive(ctx, req, ar, plan, got)
		}
		if ar.Payload == nil || ar.Hash != "" {
			// Planned without a file, the torrent is gone by now: the plan
			// made again would have to send it, which was not confirmed.
			return plan, ErrAdoptChanged
		}
		rv = &got
		plan.Revive = &RevivePlan{Grab: got.grab, How: got.how}
	}
	var t *download.Torrent
	switch {
	case ar.Hash != "" && ar.Payload == nil:
		given := strings.ToLower(strings.TrimSpace(ar.Hash))
		got, err := getTorrent(ctx, s.Torrents, given)
		if errors.Is(err, download.ErrNotOurs) {
			if m, ok, merr := s.manualTorrent(ctx, given); merr != nil {
				return plan, merr
			} else if ok {
				got, err, plan.Manual = m, nil, true
			}
		}
		switch {
		case errors.Is(err, download.ErrNotOurs):
			return plan, userErrorf("il torrent %s è %s: non lo tocco", given, download.Elsewhere(s.Torrents))
		case errors.Is(err, download.ErrNoTorrent):
			return plan, userErrorf("il torrent %s non è fra i download", given)
		case err != nil:
			return plan, err
		}
		t, ids = &got, got.IDs()
		plan.InfoHash = got.InfoHashV1
		if plan.InfoHash == "" {
			plan.InfoHash = strings.ToLower(got.Hash)
		}
	case ar.Payload != nil && ar.Hash == "":
		hs, err := ar.Payload.Hashes()
		if err != nil {
			return plan, fmt.Errorf("leggere l'info hash: %w", err)
		}
		ids, plan.InfoHash = hs.All(), hs.Primary()
		got, err := getTorrent(ctx, s.Torrents, ids...)
		if errors.Is(err, download.ErrNotOurs) {
			if m, ok, merr := s.manualTorrent(ctx, ids...); merr != nil {
				return plan, merr
			} else if ok {
				got, err, plan.Manual = m, nil, true
			}
		}
		switch {
		case errors.Is(err, download.ErrNotOurs):
			return plan, userErrorf("il torrent %s è già %s: non lo tocco", plan.InfoHash, download.Elsewhere(s.Torrents))
		case errors.Is(err, download.ErrNoTorrent):
		case err != nil:
			return plan, err
		default:
			t = &got
			ids = append(ids, got.IDs()...)
		}
	default:
		return plan, &UserError{errors.New("serve un hash oppure un magnet/file/URL, non entrambi")}
	}
	hash := plan.InfoHash
	for _, id := range ids {
		id = strings.ToLower(id)
		if id != hash && !slices.Contains(plan.ExtraHashes, id) {
			plan.ExtraHashes = append(plan.ExtraHashes, id)
		}
	}

	owners, err := s.Store.RequestsWithHashes(ctx, ids...)
	if err != nil {
		return plan, err
	}
	if rv != nil {
		// Sent again on the row of the replaced grab: that grab's own hashes
		// are not a link (the other grabs of the request are).
		if err := reviveLinked(rv.grabs, rv.grab.ID, ids); err != nil {
			return plan, err
		}
		owners = slices.DeleteFunc(owners, func(id int64) bool { return id == req.ID })
	}
	// The pack of several seasons of another season is not a link of this one
	// (message 591, 2): nothing is downloaded, and it is known by its title.
	packTitle := ""
	if slices.Contains(owners, req.ID) {
		grabs, err := s.Store.Grabs(ctx, req.ID)
		if err != nil {
			return plan, err
		}
		ok := false
		if ar.Target != nil {
			packTitle, ok = linkedElsewhere(grabs, ids, *ar.Target, 0)
		}
		if !ok || t == nil {
			return plan, ErrAdoptLinked
		}
		owners = slices.DeleteFunc(owners, func(id int64) bool { return id == req.ID })
	}
	if len(owners) > 0 {
		return plan, fmt.Errorf("%w (richiesta %d)", ErrAdoptShared, owners[0])
	}

	var files []download.File
	savePath := s.SavePath
	switch {
	case t != nil:
		plan.InQBT, plan.Name, plan.Size, plan.Complete = true, t.Name, t.Size, t.Progress >= 1
		savePath = t.SavePath
		if plan.Manual {
			files, err = s.Torrents.(download.Controller).FilesOf(ctx, t.Hash)
		} else {
			files, err = s.Torrents.Files(ctx, t.Hash)
		}
		if err != nil {
			return plan, fmt.Errorf("leggere i file del torrent: %w", err)
		}
	case len(ar.Payload.Torrent) > 0:
		info, err := indexer.ReadTorrent(ar.Payload.Torrent)
		if err != nil {
			return plan, userErrorf("il file non è un .torrent leggibile")
		}
		plan.Name = info.Name
		for _, f := range info.Files {
			files = append(files, download.File{Name: f.Path, Size: f.Size, Wanted: true})
			plan.Size += f.Size
		}
	default:
		plan.Name = indexer.MagnetName(ar.Payload.Magnet)
	}
	for _, f := range files {
		plan.Files = append(plan.Files, AdoptFile{Name: f.Name, Size: f.Size})
	}

	tg, err := s.adoptTarget(ctx, subj, plan.Name, ar.Target)
	if err != nil {
		return plan, err
	}
	tg.Kind = targetOf(req.Kind == string(tmdb.KindShow), tg.Season, tg.Episodes).Kind
	plan.Target = &tg
	info := release.Parse(plan.Name)
	plan.Title, plan.Quality = adoptTitle(req, plan.Name, tg), info.Quality.String()
	if plan.Name == "" {
		plan.Title = adoptTitle(req, req.Title, tg)
	}

	if packTitle != "" {
		plan.Pack = true
		plan.Title, plan.Quality = packTitle, release.Parse(packTitle).Quality.String()
	}

	newPath := ""
	if t != nil {
		newPath = t.ContentPath
	}
	if !subj.provisional { // a request that does not exist has no grabs
		if plan.Replaces, err = s.replacedBy(ctx, req, tg, ar.Revive, ar.Replace, ar.ForceNow, newPath); err != nil {
			return plan, err
		}
	}
	s.adoptWarnings(ctx, &plan, info, files, savePath)
	chosenWarnings(&plan)
	return plan, nil
}

// adoptTarget returns the target given, or the one read from the name, and
// checks that the request has it.
func (s *Service) adoptTarget(ctx context.Context, subj adoptSubject, name string, given *AdoptTarget) (AdoptTarget, error) {
	req := subj.req
	isShow := req.Kind == string(tmdb.KindShow)
	var tg AdoptTarget
	switch {
	case given != nil:
		tg = given.clone()
	case isShow:
		info := release.Parse(name)
		switch {
		case !info.TV:
			return tg, ErrAdoptTarget
		case info.Season == 0:
			// Season 0 is a special only when the name says S00 and episodes
			// ("Show.S00E05"): "Show S00" (a pack of specials) and episodes with
			// no season ("E05", "Episodio 3") are not.
			eps := release.SpecialEpisodes(name)
			if len(eps) == 0 {
				return tg, ErrAdoptTarget
			}
			tg = AdoptTarget{Episodes: eps, Kind: TargetSpecial}
		default:
			tg = AdoptTarget{Season: info.Season, Episodes: slices.Clone(info.Episodes)}
		}
	}
	slices.Sort(tg.Episodes)
	tg.Episodes = slices.Compact(tg.Episodes)
	if !isShow {
		if tg.Season != 0 || len(tg.Episodes) > 0 || tg.IsSpecial() {
			return tg, fmt.Errorf("%w: un film non ha stagioni né episodi", ErrAdoptBadTarget)
		}
		return tg, nil
	}
	if tg.IsSpecial() {
		return tg, s.checkSpecialTarget(ctx, subj, tg)
	}
	if tg.Season == 0 && len(tg.Episodes) == 0 {
		return tg, ErrAdoptSpecialPack
	}
	if tg.Season <= 0 || slices.ContainsFunc(tg.Episodes, func(e int) bool { return e <= 0 }) {
		return tg, fmt.Errorf("%w: serve una stagione e, se non è intera, gli episodi", ErrAdoptBadTarget)
	}
	items := subj.items
	var eps []store.Episode // a request that does not exist yet has none saved
	if !subj.provisional {
		var err error
		if items, err = s.Store.Items(ctx, req.ID); err != nil {
			return tg, err
		}
		if eps, err = s.Store.Episodes(ctx, req.ID); err != nil {
			return tg, err
		}
		if subj.addSeason != 0 { // the season the confirmation adds
			items = append(slices.Clone(items), store.Item{RequestID: req.ID, Season: subj.addSeason})
		}
	}
	if !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == tg.Season && it.Episode == 0 }) {
		// A season the request does not have as a whole is still the one of a
		// request of episodes only: the episodes of the target are its own
		// (the request to be made for them, or the episodes it has already).
		own := len(tg.Episodes) > 0 && (subj.provisional && subj.episodesOf == tg.Season ||
			slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == tg.Season && it.Episode > 0 }))
		if !own {
			return tg, &seasonNotInRequestError{season: tg.Season}
		}
	}
	var known []int
	for _, e := range eps {
		if e.Season == tg.Season {
			known = append(known, e.Episode)
		}
	}
	if subj.provisional && subj.episodesOf == tg.Season && subj.season != nil {
		for _, e := range subj.season.Episodes {
			known = append(known, e.Number)
		}
	}
	if len(known) > 0 {
		for _, e := range tg.Episodes {
			if !slices.Contains(known, e) {
				return tg, fmt.Errorf("%w: la stagione %d non ha l'episodio %d su TMDB", ErrAdoptBadTarget, tg.Season, e)
			}
		}
	}
	return tg, nil
}

// checkSpecialTarget checks a special target of a show: season 0 with
// episodes, each one in the season 0 saved for the request. Unlike a season,
// season 0 has no item of its own: the saved episodes are what says a special
// exists, so a request without them (a title with no request yet, or a show
// whose specials were never read) has no special to link a torrent to.
func (s *Service) checkSpecialTarget(ctx context.Context, subj adoptSubject, tg AdoptTarget) error {
	switch {
	case tg.Season != 0:
		return fmt.Errorf("%w: una puntata speciale è un episodio della stagione 0", ErrAdoptBadTarget)
	case len(tg.Episodes) == 0:
		return ErrAdoptSpecialPack
	case slices.ContainsFunc(tg.Episodes, func(e int) bool { return e <= 0 }):
		return fmt.Errorf("%w: serve il numero di ogni puntata speciale", ErrAdoptBadTarget)
	case subj.provisional && subj.specials != nil:
		// A request of specials only that does not exist yet: the specials
		// are the ones TMDB lists, read before the plan.
		for _, e := range tg.Episodes {
			if !slices.ContainsFunc(subj.specials.Episodes, func(x tmdb.Episode) bool { return x.Number == e }) {
				return fmt.Errorf("%w: la serie non ha la puntata speciale %d su TMDB", ErrAdoptBadTarget, e)
			}
		}
		return nil
	case subj.provisional:
		return fmt.Errorf("%w: le puntate speciali si collegano dalla pagina della serie, dopo la richiesta", ErrAdoptBadTarget)
	}
	eps, err := s.Store.Episodes(ctx, subj.req.ID)
	if err != nil {
		return err
	}
	for _, e := range tg.Episodes {
		if !slices.ContainsFunc(eps, func(x store.Episode) bool { return x.Season == 0 && x.Episode == e }) {
			return fmt.Errorf("%w: la serie non ha la puntata speciale %d fra quelle salvate (apri «Speciali» nella pagina della serie)", ErrAdoptBadTarget, e)
		}
	}
	return nil
}

// adoptTitle is the title of the grab: the name of the torrent when it says
// what the target says, otherwise a name that does, because the import
// reads the episodes of a grab from its title.
func adoptTitle(req store.Request, name string, tg AdoptTarget) string {
	if req.Kind != string(tmdb.KindShow) {
		return name
	}
	info := release.Parse(name)
	if info.TV && info.Season == tg.Season && (!tg.IsSpecial() || release.SpecialEpisodes(name) != nil) && slices.Equal(sortedCopy(info.Episodes), tg.Episodes) {
		return name
	}
	return req.Title + " " + tg.marker() + " - " + name
}

// givenName is the name of the release of g, without what adoptTitle put before
// it.
func givenName(req store.Request, g store.Grab) string {
	return strings.TrimPrefix(g.Title, req.Title+" "+targetOf(true, g.Season, GrabEpisodes(g)).marker()+" - ")
}

func sortedCopy(eps []int) []int {
	out := slices.Clone(eps)
	slices.Sort(out)
	return slices.Compact(out)
}

// GrabEpisodes lists the episodes a grab holds; empty for a season pack.
func GrabEpisodes(g store.Grab) []int {
	if g.Episode == 0 {
		return nil
	}
	return sortedCopy(append([]int{g.Episode}, release.Parse(g.Title).Episodes...))
}

// covers reports whether the grab holds something the target wants.
//
// A held pack (D42) holds the pack target but no episode: the episodes of its
// season are searched one by one meanwhile. A partial one (D42) is never
// asked here: it holds only the episodes of its imports (see coversGrab). One
// whose files are known holds the episodes they say and no other (inside.go),
// but still the season, for a pack: never two packs of it at once. One set aside
// (leave.go) holds nothing.
func covers(g store.Grab, tg AdoptTarget) bool {
	switch {
	case g.Season != tg.Season:
		return false
	case (g.Season == 0 && g.Episode > 0) != tg.IsSpecial():
		return false // a special (0, N) and the movie (0, 0) never cover each other
	case g.State == store.GrabPartial, g.SetAside:
		return false
	case g.State == store.GrabHeld && tg.Season > 0 && !tg.Pack():
		return false
	case tg.Movie(), tg.Pack():
		return true
	case knownInside(g):
		return slices.ContainsFunc(g.Gives, func(e int) bool { return slices.Contains(tg.Episodes, e) })
	case g.Episode == 0:
		return true
	}
	return slices.ContainsFunc(GrabEpisodes(g), func(e int) bool { return slices.Contains(tg.Episodes, e) })
}

// replacedBy finds the grabs of the request that already hold what the
// target wants. Without replace that is an error; with it, they are all
// replaced, and an imported one is replaced by a swap import (D36) when the
// swap can take its place whole (importedReplaceable); otherwise it is still
// ErrAdoptImported.
//
// One replaced that still has its files in the library, because what takes its
// place has not come yet, is there as any imported one: the plan says of it what
// it would with nothing on its way (message 587, 3). revived is the grab that
// the confirmation brings back, 0 for none.
func (s *Service) replacedBy(ctx context.Context, req store.Request, tg AdoptTarget, revived int64, replace, forceNow bool, newPath string) ([]ReplacePlan, error) {
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	imports, err := s.Store.Imports(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	grabs = slices.DeleteFunc(grabs, func(g store.Grab) bool { return g.ID == revived })
	for i, o := range grabs {
		if o.State == store.GrabReplaced && len(rowsOf(o, imports)) > 0 {
			grabs[i].State = s.goesBack(ctx, o)
		}
	}
	covering := heldBy(grabs, imports, tg, "")
	if len(covering) == 0 {
		return nil, nil
	}
	first := covering[0]
	if !replace {
		return nil, fmt.Errorf("%w: %s (%s); per sostituirlo usa -replace", ErrAdoptCovered, first.Title, stateText(first.State))
	}
	olds := make([]oldGrab, len(covering))
	for i, g := range covering {
		olds[i] = oldGrab{Grab: g, Target: tg}
	}
	return s.replacePlans(ctx, olds, forceNow, newPath)
}

// oldGrab is a grab a confirmation replaces, with the target that takes its
// place.
type oldGrab struct {
	Grab   store.Grab
	Target AdoptTarget
}

// replacePlans says what happens to each old grab and its torrent when they
// are replaced by the torrent at newPath ("" when not known yet). A torrent
// shared by several of them (a pack of several seasons) is considered once,
// at its first grab, whatever target replaces it. An imported grab is
// replaced by a swap import (D36) when the swap can take its place whole
// (importedReplaceable); otherwise it is ErrAdoptImported.
func (s *Service) replacePlans(ctx context.Context, olds []oldGrab, forceNow bool, newPath string) ([]ReplacePlan, error) {
	var out []ReplacePlan
	seen := map[string]bool{}
	var all []store.Grab
	var imports []store.Import
	if len(olds) > 0 {
		var err error
		if imports, err = s.Store.Imports(ctx, olds[0].Grab.RequestID); err != nil {
			return nil, err
		}
		if all, err = s.Store.Grabs(ctx, olds[0].Grab.RequestID); err != nil {
			return nil, err
		}
	}
	for _, o := range olds {
		g, tg := o.Grab, o.Target
		rp := ReplacePlan{Grab: g}
		if inTheLibrary(g) {
			if s.Library == nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrAdoptImported, g.Title, ErrAdoptNoLibrary)
			}
			if !importedReplaceable(g, imports, tg) {
				return nil, fmt.Errorf("%w: %s", ErrAdoptImported, g.Title)
			}
			files, err := s.libraryFilesOf(ctx, g)
			if err != nil {
				return nil, err
			}
			rp.Imported, rp.LibraryFiles = true, files
		}
		hash := strings.ToLower(g.InfoHash)
		ids, err := s.Store.RequestsWithHashes(ctx, g.IDs()...)
		if err != nil {
			return nil, err
		}
		old, err := getTorrent(ctx, s.Torrents, g.IDs()...)
		switch {
		case seen[hash]:
			rp.Note = "torrent già considerato"
		case len(ids) > 1:
			rp.Note = "torrent tenuto: serve anche a un'altra richiesta"
		case len(keptFor(all, olds, g)) > 0:
			// A pack of several seasons still the download of a season
			// that is not replaced (G2-6c): it stays, with its files.
			rp.Note = "torrent tenuto: serve anche alla stagione " + joinSeasons(keptFor(all, olds, g))
		case errors.Is(err, download.ErrNoTorrent):
			rp.Note = "non è più fra i download"
		case errors.Is(err, download.ErrNotOurs):
			rp.Note = "torrent tenuto: è " + download.Elsewhere(s.Torrents)
		case err != nil:
			return nil, fmt.Errorf("controllare il torrent %s: %w", hash, err)
		default:
			rp.Remove, rp.Note = true, "torrent tolto"
			below := RetireInBackground
			if forceNow {
				below = RemoveNow
			}
			rp.Seed = seedDecision(s.Torrents, old, true, below)
			if rp.Seed.Checking {
				// Complete or not is not known yet: nothing is decided
				// for it until the check is over (a replacement made
				// again at the confirmation refuses the same way).
				return nil, ErrTorrentChecking
			}
			rp.Files, rp.FilesWhy = filesVerdict(ctx, s.Torrents, s.SavePath, old, &newPath, s.log())
			switch {
			case rp.Seed.Seeding:
				rp.Note = replaceNote(rp, old, newPath, s.SavePath)
			case waitsForNew(old, newPath, s.SavePath, rp.Seed):
				rp.Note = "torrent tenuto finché il torrent nuovo riceve i metadati; poi tolto, con i file se non sono del nuovo"
			case keptForOthers(rp.FilesWhy):
				rp.Note += "; file tenuti: " + rp.FilesWhy
			}
		}
		if rp.Imported {
			rp.Note = keptInLibraryNote + "; poi: " + rp.Note
		}
		seen[hash] = true
		out = append(out, rp)
	}
	return out, nil
}

// keptFor are the seasons of the grabs of the request, not replaced and not
// among olds, that have the torrent of g: it serves them still.
func keptFor(all []store.Grab, olds []oldGrab, g store.Grab) []int {
	var out []int
	for _, o := range all {
		if o.ID == g.ID || o.State == store.GrabReplaced || !grabHas(o, g.IDs()...) ||
			slices.ContainsFunc(olds, func(x oldGrab) bool { return x.Grab.ID == o.ID }) || slices.Contains(out, o.Season) {
			continue
		}
		out = append(out, o.Season)
	}
	slices.Sort(out)
	return out
}

// joinSeasons is "2", "2, 5".
func joinSeasons(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprint(n)
	}
	return strings.Join(parts, ", ")
}

// importedReplaceable reports whether an imported grab can be replaced by a
// release for the target: the swap (swapMatches, the same function) must
// match it, and so lose no imported file the new release does not cover. An
// old pack is never replaced by an episode, nor an old multi-episode grab by
// a target that lacks one of its episodes: ErrAdoptImported, as before D36. A
// special follows the rules of an episode (its target always lists episodes,
// never a pack).
func importedReplaceable(old store.Grab, imports []store.Import, tg AdoptTarget) bool {
	return swapMatches(old, imports, holdingOfTarget(tg))
}

// libraryFilesOf lists the library files of the imports rows of g, sorted.
// One outside the library folders makes the swap fail at the import, so the
// plan refuses it now (as the swap would).
func (s *Service) libraryFilesOf(ctx context.Context, g store.Grab) ([]string, error) {
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, im := range imports {
		if im.GrabID != g.ID || slices.Contains(out, im.Dest) {
			continue
		}
		if s.Library != nil && s.rootOf(im.Dest) == "" {
			return nil, fmt.Errorf("%w: %s: un file importato è fuori dalla libreria (%s)", ErrAdoptImported, g.Title, im.Dest)
		}
		out = append(out, im.Dest)
	}
	slices.Sort(out)
	return out, nil
}

func stateText(st store.GrabState) string {
	switch st {
	case store.GrabDownloading:
		return "in download"
	case store.GrabStalled:
		return "bloccato"
	case store.GrabCompleted:
		return "scaricato, da importare"
	case store.GrabImported:
		return "importato"
	case store.GrabImportFailed:
		return "import non riuscito"
	case store.GrabMissing:
		return "torrent scomparso"
	case store.GrabHeld:
		return "pacchetto in sospeso"
	case store.GrabPartial:
		return "importato in parte"
	}
	return string(st)
}

// matchedText is what the plan says of the files of a torrent matched before.
func matchedText(items []library.Item) string {
	var out []string
	for _, it := range items {
		if !it.Subtitle && len(it.Episodes) > 0 {
			out = append(out, fmt.Sprintf("%s → %s", filepath.Base(it.Source), absolute.Contrast{Season: it.Season, First: it.Episodes[0], Last: it.Episodes[len(it.Episodes)-1]}.Label()))
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "i file di questo torrent sono già abbinati alle puntate, e a download finito si segue quell'abbinamento senza chiedere: " + strings.Join(out, "; ")
}

// adoptWarnings lists what the user should read before confirming, and
// fills in the import preview.
func (s *Service) adoptWarnings(ctx context.Context, plan *AdoptPlan, info release.Info, files []download.File, savePath string) {
	req, tg := plan.Request, *plan.Target
	isShow := req.Kind == string(tmdb.KindShow)
	warn := func(format string, args ...any) { plan.Warnings = append(plan.Warnings, fmt.Sprintf(format, args...)) }
	switch {
	case plan.Name == "", plan.Pack:
	case isShow && info.MultiSeason():
		warn("il nome del torrent indica più stagioni (%s): l'import di più stagioni non è supportato, assegnalo solo se contiene la stagione indicata", info.SeasonsLabel())
	case isShow && info.TV && namesSeason(plan.Name, info) && (info.Season != tg.Season || !slices.Equal(sortedCopy(info.Episodes), tg.Episodes)):
		warn("il nome del torrent indica %s, ma lo assegni a %s", target(info), tg)
	case isShow && !info.TV:
		warn("il nome del torrent non indica una stagione né episodi: lo assegni a %s", tg)
	case !isShow && info.TV:
		warn("il nome del torrent sembra una serie, ma la richiesta è un film")
	}
	if len(files) == 0 {
		files = s.seenFiles(plan.AdoptRequest, plan.InfoHash)
	}
	if isShow {
		plan.Inside = &PlanInside{}
	}
	if len(files) == 0 {
		warn("l'elenco dei file non è ancora noto (mancano i metadati del torrent): non posso controllare cosa verrà importato")
		return
	}
	if !isShow {
		var lib []library.File
		for _, f := range files {
			lib = append(lib, library.File{Path: f.Name, Size: f.Size})
		}
		if videos := library.Videos(lib); len(videos) > 1 {
			warn("%s", multiVideoWarning(videos))
		}
	}
	if s.Library == nil {
		warn("MOVIES_DIR e TV_DIR non sono impostate: il download resterà \"scaricato\", senza import")
		return
	}
	g := store.Grab{Season: tg.Season, Title: plan.Title, Quality: plan.Quality}
	if len(tg.Episodes) > 0 {
		g.Episode = tg.Episodes[0]
	}
	// The files a person said the episodes of, for a download that is still there:
	// the import follows it, and asks nothing.
	if plan.InfoHash != "" && isShow {
		if used, err := s.Store.MapInUse(ctx, req.ID, plan.InfoHash); err != nil {
			s.log().Error("downloads of the torrent not read: the plan does not say if its files are matched", "request", req.ID, "err", err)
		} else if used {
			g.RequestID, g.InfoHash = req.ID, plan.InfoHash
		}
	}
	lf, err := libraryFiles(savePath, files, false)
	var items []library.Item
	var unread []library.File
	named := false
	if err == nil {
		items, unread, named, err = s.readNames(ctx, req, g, savePath, lf, false)
	}
	if err != nil {
		if plan.Chosen != nil && s.misnamed(err, plan.Chosen.ReleaseID, plan.InfoHash) {
			plan.unfit = err
		}
		warn("l'import fallirebbe: %s", err)
		return
	}
	if isShow {
		all, left := s.allInside(ctx, req, g, savePath, lf, items, unread)
		in, err := s.planInside(ctx, plan, items, all, left)
		if err != nil {
			s.log().Error("episodes of the request not read: the plan does not say what the release has", "request", req.ID, "err", err)
		} else {
			plan.Inside = in
		}
	}
	if named {
		if err := s.checkTitles(ctx, req, g, lf, items); err != nil {
			if e, apart := isTitles(err); apart {
				plan.unfit = err
				warn("%s", e.before())
			} else {
				warn("l'import fallirebbe: %s", err)
			}
			return
		}
	}
	for _, it := range items {
		plan.Imports = append(plan.Imports, it.Dest)
	}
	if !named && isShow && g.InfoHash != "" {
		if text := matchedText(items); text != "" {
			warn("%s", text)
		}
	}
	if plan.Chosen != nil && plan.Chosen.Method == MethodUpgrade { // a person goes on to the other warnings
		og := g
		og.RequestID = req.ID
		if err := s.checkOutside(ctx, og, lf); isOutside(err) {
			plan.unfit = err
			return
		} else if err != nil {
			s.log().Error("seasons of the request not read: the plan does not say if the release has others", "request", req.ID, "err", err)
		}
	}
	if len(plan.Replaces) == 0 {
		return
	}
	imports, err := s.Store.Imports(ctx, req.ID)
	if err != nil {
		s.log().Error("files of the library not read: the plan does not say if one takes the place of many", "request", req.ID, "err", err)
		return
	}
	var gone []store.Grab
	for _, rp := range plan.Replaces {
		gone = append(gone, rp.Grab)
	}
	if plan.unfit = unfitFor(items, unread, gone, imports, nil); errors.Is(plan.unfit, errManyForOne) {
		warn("%s", plan.unfit)
	}
}

func target(info release.Info) string {
	return targetOf(true, info.Season, sortedCopy(info.Episodes)).String()
}

// namesSeason reports whether the name of a release says a season: not one
// with episodes only ("E05", "Episodio 3"), whose Season is 0 for lack of one;
// season 0 counts when the name says S00 itself with episodes (a special).
func namesSeason(name string, info release.Info) bool {
	return info.Season != 0 || release.SpecialEpisodes(name) != nil
}

// multiVideoWarning lists the videos of a movie torrent: only the largest is imported.
func multiVideoWarning(videos []library.File) string {
	var parts []string
	for i, v := range videos {
		if i == 10 {
			parts = append(parts, fmt.Sprintf("… e altri %d", len(videos)-i))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", v.Path, SizeText(v.Size)))
	}
	big := slices.MaxFunc(videos, func(a, b library.File) int { return cmp.Compare(a.Size, b.Size) })
	return fmt.Sprintf("il torrent contiene %d video: %s. Verrà importato solo il più grande (%s). I rip in più parti (CD1/CD2) non sono supportati",
		len(videos), strings.Join(parts, "; "), big.Path)
}

// SizeText writes a size in GiB or MiB (units of 2^30 and 2^20), e.g. "6,0 GiB".
func SizeText(n int64) string {
	const mb, gb = 1 << 20, 1 << 30
	if n >= gb {
		return strings.Replace(fmt.Sprintf("%.1f GiB", float64(n)/gb), ".", ",", 1)
	}
	return fmt.Sprintf("%d MiB", n/mb)
}

// AdoptResult is what Adopt did.
type AdoptResult struct {
	Grab    store.Grab
	Check   *Check   // the first check of the torrent, which imports it when complete
	Removed []string // hashes of the torrents removed from qBittorrent
	// NotRemoved are the hashes of the replaced torrents that could not be
	// removed: they stay in qBittorrent, in our category with no grab.
	NotRemoved []string
	// FilesKept are the replaced torrents removed from qBittorrent without
	// their files, which stay on disk: to remove by hand if not needed.
	FilesKept []KeptFiles
	// Retired are the replaced torrents complete and below the minimum
	// ratio left to seed to it (embedded engine): the engine removes them
	// at the minimum, with their files.
	Retired []string
	// Checking are the replaced torrents a check started on after the plan:
	// nothing decided, the monitor completes their replacement once the
	// check is over (finishReplacement).
	Checking []string
	// Waiting are the replaced torrents kept until the new one has its
	// metadata (D38): its path not known yet, their files might be its
	// own. Stopped (paused, with a downloader that can) when not complete;
	// the monitor removes them once the new one has a path
	// (finishReplacement), with their files as filesVerdict decides then.
	Waiting []string
	// WaitingImport are the replaced torrents of imported grabs (D36): left
	// as they are, seeding, until the new grab is imported; the monitor
	// decides then (finishReplacement).
	WaitingImport []string
	Imported      bool
	// LeftToMonitor are the replaced torrents of a grab brought back whose
	// torrent is gone (D40, ReviveImported): there is no new torrent to
	// wait for or to share files with, so the monitor removes them at its
	// next round, as for any replacement left halfway (finishReplacement).
	LeftToMonitor []string
	// Revived: a replaced grab was brought back in place (D40: its torrent
	// taken up again, or its imports kept); nothing was sent, and the
	// first check of Adopt does not run (the monitor follows it).
	Revived bool
}

// KeptFiles are the files of a replaced torrent left on disk.
type KeptFiles struct {
	Hash string
	Path string // the content path of the old torrent
	// Shared: they are the files of the new torrent; false: its path is not
	// known yet, and they might be, unless Why says otherwise.
	Shared bool
	// Why says why they were kept (filesVerdict); "": as Shared says.
	Why string
}

// Reason says in Italian why the files were kept.
func (k KeptFiles) Reason() string {
	if k.Why != "" {
		return k.Why
	}
	if k.Shared {
		return keptShared
	}
	return keptUnknown
}

// Adopt carries out a plan: it sends the torrent if it is not in qBittorrent
// yet, removes the torrents it replaces, records the grab and marks the
// items sent. If the torrent is already complete the first check imports it.
// The plan is made again first and must match the one confirmed.
//
// It runs under the lock of the request (see NOTES.md, the lock model), from
// the plan made again to the grab recorded: two confirmations of the same
// plan cannot both send it, and the second finds that the plan changed. A
// search of the same request holds that lock only to decide and send, not
// while the indexers answer, so the adoption does not wait for a search.
// What keeps a search and an adoption of another process from both sending
// a release is the transaction that records the grab, in Adopt and before
// every send of a search.
func (s *Service) Adopt(ctx context.Context, confirmed AdoptPlan) (AdoptResult, error) {
	if confirmed.ForTitle != nil {
		return s.AdoptForTitle(ctx, confirmed) // a title has no request to lock
	}
	var subj *adoptSubject
	if confirmed.AddSeason != 0 {
		// The season is added by this confirmation: TMDB is read before the
		// lock. A request gone, or one that has the season now, is a plan
		// that is no longer true.
		sj, err := s.seasonSubject(ctx, confirmed.AdoptRequest)
		if errors.Is(err, store.ErrNotFound) {
			return AdoptResult{}, ErrAdoptChanged
		} else if err != nil {
			return AdoptResult{}, err
		}
		if sj.addSeason != confirmed.AddSeason {
			return AdoptResult{}, ErrAdoptChanged
		}
		subj = &sj
	}
	// No call to TMDB under the lock: the count of the season of the episodes
	// of the target, when the request has none saved, is read now.
	var read *int
	if subj == nil {
		read = s.targetTotal(ctx, confirmed)
	}
	unlock, err := s.Store.RequestLocks().Lock(ctx, confirmed.RequestID)
	if err != nil {
		return AdoptResult{}, err
	}
	res, err := s.adopt(ctx, confirmed, subj, read)
	unlock()
	if err != nil || res.Grab.ID == 0 || res.Revived {
		return res, err
	}
	if subj != nil {
		s.saveAddedSeason(ctx, subj.req, subj.addSeason, subj.season)
	}
	return s.firstCheck(ctx, res)
}

// targetTotal reads, before the lock of the request, the count of the episodes
// of the season of the episodes of the confirmed target when the request has
// none saved (seasonEpisodes then asks TMDB): nil when the target holds no
// episodes of a season (a pack, a special, the movie) or the request is not
// there (adopt finds that out itself); a count that cannot be read is 0, as
// adopt always took it, and is not asked again under the lock.
func (s *Service) targetTotal(ctx context.Context, confirmed AdoptPlan) *int {
	t := confirmed.Target
	if t == nil || len(t.Episodes) == 0 || t.IsSpecial() {
		return nil
	}
	req, err := s.Store.Request(ctx, confirmed.RequestID)
	if err != nil {
		return nil
	}
	n, _ := s.seasonEpisodes(ctx, req, t.Season) // 0 when unknown
	return &n
}

// AdoptForTitle is Adopt for a title with no request (PlanAdoptForTitle): the
// request is created only now, in the same transaction that records the grab,
// so that when the grab cannot be recorded no request remains (the torrent
// sent is taken back, as for any adoption).
//
// The request of the title is read from TMDB first, before any lock. Then,
// under a lock of the title (kind and TMDB id: there is no request to lock
// yet), the plan is made again and must match the one confirmed. If the
// title got a request meanwhile (a request made from its page, a search, the
// command line) the answer is ErrAdoptChanged, in the plan made again or in
// the transaction, whichever sees it: never the request of the meantime is
// used with a plan made for another, and nothing is written. A new plan
// from the page of the title then goes to that request.
func (s *Service) AdoptForTitle(ctx context.Context, confirmed AdoptPlan) (AdoptResult, error) {
	ref := confirmed.ForTitle
	if ref == nil {
		return AdoptResult{}, errors.New("the plan is not for a title with no request")
	}
	subj, err := s.titleSubject(ctx, *ref)
	if err != nil {
		return AdoptResult{}, err
	}
	if ref.SpecialsOnly && (confirmed.Target == nil || !confirmed.Target.IsSpecial()) {
		return AdoptResult{}, ErrAdoptChanged // a plan of specials only holds specials
	}
	if ref.EpisodesOf > 0 && (confirmed.Target == nil || confirmed.Target.IsSpecial() || confirmed.Target.Pack() || confirmed.Target.Season != ref.EpisodesOf) {
		return AdoptResult{}, ErrAdoptChanged // a plan of episodes only holds episodes of its season
	}
	if t := confirmed.Target; t != nil && len(t.Episodes) > 0 && !t.IsSpecial() {
		// No call to TMDB under the lock: the count of the season is read now.
		subj.total, _ = s.seasonEpisodes(ctx, subj.req, t.Season) // 0 when unknown
		subj.totalRead = true
	}
	if subj.specials != nil {
		subj.total, subj.totalRead = len(subj.specials.Episodes), true // already read: no call under the lock
	}
	if subj.episodesOf > 0 && subj.season != nil {
		subj.total, subj.totalRead = len(subj.season.Episodes), true
	}
	unlock, err := s.titleLocks.Lock(ctx, titleLockKey(*ref))
	if err != nil {
		return AdoptResult{}, err
	}
	res, err := s.adopt(ctx, confirmed, &subj, nil)
	unlock()
	if err != nil || res.Grab.ID == 0 {
		return res, err
	}
	return s.firstCheck(ctx, res)
}

// seasonStillToAdd checks that the request is still there and still without
// the season that the plan adds: otherwise the plan is no longer true.
func (s *Service) seasonStillToAdd(ctx context.Context, st *store.Store, id int64, season int) error {
	if _, err := st.Request(ctx, id); errors.Is(err, store.ErrNotFound) {
		return ErrAdoptChanged
	} else if err != nil {
		return err
	}
	items, err := st.Items(ctx, id)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == season && it.Episode == 0 }) {
		return ErrAdoptChanged
	}
	return nil
}

// titleLockKey is the key of the lock of a title with no request.
func titleLockKey(t TitleRef) int64 {
	k := int64(t.TMDBID) * 2
	if t.Kind == tmdb.KindShow {
		k++
	}
	return k
}

// adopt is Adopt up to the grab recorded, under the lock of the request (or
// of the title, with subj: AdoptForTitle).
//
// read is the count of the episodes of the season of the target when it was
// read before the lock (nil: it is not needed, or subj has it).
func (s *Service) adopt(ctx context.Context, confirmed AdoptPlan, subj *adoptSubject, read *int) (AdoptResult, error) {
	var plan AdoptPlan
	var err error
	title := subj != nil && subj.provisional
	by := confirmed.By
	if c := confirmed.Chosen; c != nil && c.Method == MethodUpgrade {
		by = ByProgram
	}
	// Before a grab is brought back too, which sends nothing (reviveInPlace).
	if title {
		if by != ByPerson && subj.req.ByHand {
			return AdoptResult{}, ErrChoiceByHand
		}
		by = ByPerson // no request to read yet
	} else if err := s.mayChoose(ctx, confirmed.RequestID, by); err != nil {
		return AdoptResult{}, err
	}
	switch {
	case subj == nil:
		plan, err = s.planAdopt(ctx, confirmed.AdoptRequest)
	case subj.addSeason != 0:
		// Under the lock: the request must still be there without the season.
		if err := s.seasonStillToAdd(ctx, s.Store, subj.req.ID, subj.addSeason); err != nil {
			return AdoptResult{}, err
		}
		plan, err = s.planSubject(ctx, confirmed.AdoptRequest, *subj)
	default:
		if _, rerr := s.Store.RequestByTMDB(ctx, subj.req.Kind, subj.req.TMDBID); rerr == nil {
			return AdoptResult{}, ErrAdoptChanged
		} else if !errors.Is(rerr, store.ErrNotFound) {
			return AdoptResult{}, rerr
		}
		plan, err = s.planSubject(ctx, confirmed.AdoptRequest, *subj)
	}
	if err != nil {
		return AdoptResult{}, err
	}
	if !sameReplaces(plan.Replaces, confirmed.Replaces) || plan.InQBT != confirmed.InQBT || plan.Manual != confirmed.Manual ||
		!sameRevive(plan.Revive, confirmed.Revive) {
		return AdoptResult{}, ErrAdoptChanged
	}
	if plan.Revive != nil && plan.Revive.How != ReviveResend {
		return s.reviveInPlace(ctx, plan, read)
	}
	req, tg, hash := plan.Request, *plan.Target, plan.InfoHash
	log := s.log().With("hash", hash, "target", tg.String())
	if !title {
		log = log.With("request", req.ID)
	}
	var res AdoptResult

	since := s.now()
	if !plan.InQBT {
		opts := download.AddOptions{}
		if p := plan.Payload; len(p.Torrent) > 0 {
			opts.Files = []download.TorrentFile{{Name: torrentFileName(plan.Name), Data: p.Torrent}}
		} else {
			opts.URLs = []string{p.Magnet}
		}
		if err := s.handOver(ctx, req.ID, by, opts); err != nil {
			if noAnswer(ctx, err) {
				s.takeBack(ctx, append([]string{hash}, plan.ExtraHashes...), since, false, log)
			}
			return res, fmt.Errorf("invio del torrent non riuscito: %w", err)
		}
		log.Info("adopted torrent sent", "name", plan.Name, "downloader", download.Kind(s.Torrents))
	}
	if plan.Manual {
		// First the engine, then the grab: if the process dies between
		// the two, the torrent is one of the requests with no grab, an
		// orphan (Orfani), adopted again as any other; nothing touches it
		// on its own. If the grab cannot be recorded it goes back to the
		// hand below (handBack).
		if err := s.Torrents.(download.Controller).Adopt(ctx, hash); err != nil {
			if noAnswer(ctx, err) {
				s.handBack(ctx, hash, append([]string{hash}, plan.ExtraHashes...), log)
			}
			return res, fmt.Errorf("il torrent aggiunto a mano non è passato alla richiesta: %w", err)
		}
		log.Info("torrent added by hand made one of the requests", "name", plan.Name)
	}

	g := store.Grab{
		RequestID: req.ID, Season: tg.Season, ReleaseID: "adopted:" + hash, InfoHash: hash, ExtraHashes: plan.ExtraHashes, Title: plan.Title,
		Size: plan.Size, Quality: plan.Quality, Method: MethodAdopted,
	}
	how, kind, note := "adottato a mano", EventAdopted, "torrent adottato a mano"
	if c := plan.Chosen; c != nil {
		// A release of a search: it keeps its identity, so that the ranking
		// and the discarded list treat it as any other, and the monitor may
		// replace it if it stalls.
		g.ReleaseID, g.Indexer, g.Score, g.Method = c.ReleaseID, c.Indexer, c.Score, cmp.Or(c.Method, MethodManual)
		g.Silent, g.SilentSince = c.Silent, c.SilentSince
		if c.Quality != "" {
			g.Quality = c.Quality
		}
		if g.Size == 0 {
			g.Size = c.Size
		}
		how, kind, note = "scelto a mano", EventChosen, "release scelta a mano"
		if plan.Revive != nil {
			note = "release scelta di nuovo a mano, rimandata"
		}
		if g.Method == MethodUpgrade {
			how, kind, note = "scelto dalla sostituzione automatica", EventUpgradeSent, upgradeSentNote
		}
	}
	if len(tg.Episodes) > 0 {
		g.Episode = tg.Episodes[0]
	}
	total := 0
	if len(tg.Episodes) > 0 {
		switch {
		case subj != nil && subj.totalRead:
			total = subj.total
		case read != nil:
			total = *read
		default:
			total, _ = s.seasonEpisodes(ctx, req, tg.Season) // 0 when unknown
		}
	}
	// Everything is recorded in one transaction that also checks again that
	// nothing covers the item: a search of the server may have sent a
	// release since the plan was made. The grab, the replaced ones, the
	// states of the items and the end of the automatic searches go together.
	// The torrents replaced are removed only after it: if it fails nothing
	// was touched. Until then their grabs say they are being replaced.
	replaced := "sostituito a mano da un torrent " + how + ": " + plan.Title
	if g.Method == MethodUpgrade {
		replaced = "sostituito da un torrent " + how + ": " + plan.Title
	}
	err = s.Store.Tx(ctx, func(tx *store.Store) error {
		if subj != nil && subj.addSeason != 0 {
			// The season is added here, with the grab: checked again in
			// the transaction, which holds the write lock.
			if err := s.seasonStillToAdd(ctx, tx, req.ID, subj.addSeason); err != nil {
				return err
			}
			if err := tx.AddItems(ctx, req.ID, []store.Item{{Season: subj.addSeason}}); err != nil {
				return err
			}
		}
		if title {
			// The request of the title is made here, with the grab: the
			// transaction takes the write lock when it begins, so a request
			// made meanwhile is seen, or fails the insert.
			if _, err := tx.RequestByTMDB(ctx, req.Kind, req.TMDBID); err == nil {
				return ErrAdoptChanged
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			created, err := tx.AddNewRequest(ctx, req, subj.items)
			if errors.Is(err, store.ErrDuplicate) {
				return ErrAdoptChanged
			} else if err != nil {
				return err
			}
			req, g.RequestID = created, created.ID
			if subj.specials != nil {
				// Season 0, read before the lock: the request is born with its
				// specials saved, so that its page lists them at once.
				eps := make([]store.Episode, 0, len(subj.specials.Episodes))
				for _, e := range subj.specials.Episodes {
					if e.Number > 0 {
						eps = append(eps, store.Episode{RequestID: created.ID, Season: 0, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
					}
				}
				if err := tx.ReplaceSeason(ctx, created.ID, 0, subj.specials.AirDate, eps, s.now()); err != nil {
					return err
				}
			}
			if subj.episodesOf > 0 && subj.season != nil {
				// The season of the episodes, read before the lock: the request
				// is born with its episodes saved, so that its page lists them.
				eps := make([]store.Episode, 0, len(subj.season.Episodes))
				for _, e := range subj.season.Episodes {
					if e.Number > 0 {
						eps = append(eps, store.Episode{RequestID: created.ID, Season: subj.episodesOf, Episode: e.Number, AirDate: e.AirDate, Runtime: e.Runtime, Title: e.Name})
					}
				}
				if err := tx.ReplaceSeason(ctx, created.ID, subj.episodesOf, subj.season.AirDate, eps, s.now()); err != nil {
					return err
				}
			}
		}
		grabs, err := tx.Grabs(ctx, req.ID)
		if err != nil {
			return err
		}
		partials, err := importsIfPartial(ctx, tx, grabs)
		if err != nil {
			return err
		}
		for _, c := range heldBy(grabs, partials, tg, g.ReleaseID) {
			if !slices.ContainsFunc(plan.Replaces, func(rp ReplacePlan) bool { return rp.Grab.ID == c.ID }) {
				return fmt.Errorf("%w: %s (%s); per sostituirlo usa -replace", ErrAdoptCovered, c.Title, stateText(c.State))
			}
		}
		if plan.Revive != nil {
			// The release is sent again on the row of its replaced grab.
			g.ID, g.ReleaseID = plan.Revive.Grab.ID, plan.Revive.Grab.ReleaseID
			if err := tx.DeleteReplacements(ctx, g.ID); err != nil { // of an earlier confirmation
				return err
			}
			if g, err = tx.ResendGrab(ctx, g); errors.Is(err, store.ErrNotFound) {
				return ErrAdoptChanged
			} else if err != nil {
				return err
			}
		} else if g, err = tx.AddGrab(ctx, g); err != nil {
			return err
		}
		if err := s.recordReplaced(ctx, tx, plan, g, how, replaced); err != nil {
			return err
		}
		if err := markAdopted(ctx, tx, req, tg, total, note); err != nil {
			return err
		}
		if err := s.searchReplacedIn(ctx, tx, plan); err != nil {
			return err
		}
		if g.Method == MethodUpgrade {
			// markAdopted dropped the library row of the item; the round
			// would make it again with the import of the old grab as its
			// last search, due at once. The row of each grab replaced (its
			// own key, not the one of the new torrent) starts from now.
			for _, rp := range plan.Replaces {
				if err := postponeAfterUpgradeSent(ctx, tx, req.ID, rp.Grab.ID, s.now()); err != nil {
					return err
				}
			}
		}
		s.eventIn(ctx, tx, g, kind, fmt.Sprintf("%s: %s (%s)", note, plan.Title, tg))
		return nil
	})
	if errors.Is(err, store.ErrDuplicate) {
		err = ErrAdoptLinked
	}
	if err != nil {
		if !plan.InQBT {
			s.takeBack(ctx, append([]string{hash}, plan.ExtraHashes...), since, true, log)
		}
		if plan.Manual {
			s.handBack(ctx, hash, append([]string{hash}, plan.ExtraHashes...), log)
		}
		return res, err
	}
	res.Grab = g
	if subj != nil && subj.addSeason != 0 {
		log.Info("season added for the torrent adopted", "season", subj.addSeason)
	}
	if title {
		log = log.With("request", req.ID)
		log.Info("request created for the torrent adopted", "title", req.Title)
	}
	s.Wake()
	log.Info("torrent adopted", "grab", g.ID, "title", plan.Title)

	if !plan.InQBT {
		s.logSavePath(ctx, append([]string{hash}, plan.ExtraHashes...)...)
	}

	// The grab is recorded: now the torrents it replaces go. One that cannot
	// be removed stays in qBittorrent, in our category with no grab (among
	// the orphans); its grab and the outcome say so. The new torrent may use
	// the files of the old one (the same release from another tracker, in
	// the same folder): then the old one goes without them. When the path
	// of the new one is not known yet (a magnet with no metadata), the old
	// one does not go now: it stays, stopped, with the mark of the
	// replacement, and the monitor removes it once the new one has its
	// folder (D38, finishReplacement), its files only if they are not the
	// new one's.
	if testCrashAfterReplaceRecorded() {
		return res, nil // a stop here, for a test: the marks stay
	}
	s.disposeReplaced(ctx, plan, replaced, log, &res)
	return res, nil
}

// disposeReplaced is what Adopt (and the revival of a replaced grab) does
// once the grab is recorded: the torrents it replaces go, with the files and
// the waits decided as the comment above says. The new torrent is the one of
// plan.InfoHash and its other hashes.
func (s *Service) disposeReplaced(ctx context.Context, plan AdoptPlan, replaced string, log *slog.Logger, res *AdoptResult) {
	s.disposeOld(ctx, append([]string{plan.InfoHash}, plan.ExtraHashes...), plan.Replaces, replaced, log, res)
}

// disposeOld carries out rps once the grabs that replace them are recorded:
// the torrents that go are removed (or left to seed to the minimum, or wait
// for the path of the new torrent, D38), the imported ones wait for the
// import of the new grab (D36). newIDs are the hashes of the new torrent;
// replaced is the note of an old grab. What happened goes in res.
func (s *Service) disposeOld(ctx context.Context, newIDs []string, rps []ReplacePlan, replaced string, log *slog.Logger, res *AdoptResult) {
	var newPath string
	if slices.ContainsFunc(rps, func(rp ReplacePlan) bool { return rp.Remove && !rp.Imported }) {
		if t, err := getTorrent(ctx, s.Torrents, newIDs...); err == nil {
			newPath = t.ContentPath
		}
	}
	for _, rp := range rps {
		if rp.Imported {
			// Nothing is removed now: the old torrent seeds on and the old
			// files stay in the library until the new grab is imported
			// (finishReplacement waits for it, with the mark kept).
			res.WaitingImport = append(res.WaitingImport, strings.ToLower(rp.Grab.InfoHash))
			continue
		}
		if !rp.Remove {
			continue
		}
		old := rp.Grab
		old.State, old.Note = store.GrabReplaced, replaced
		olog := log.With("old_hash", strings.ToLower(old.InfoHash)) // dispose adds the ratio and the minimum
		if rp.Seed.Retire {
			// Complete below the minimum: it seeds on to it, then the
			// engine removes it with its files; never removed by force here.
			if err := s.retireReplaced(ctx, old, rp.Seed, newPath, olog); err != nil {
				res.NotRemoved = append(res.NotRemoved, strings.ToLower(old.InfoHash))
				old.Note = replaced + "; torrent NON lasciato a seminare fino al minimo (" + removeReason(err) + "): resta com'era"
				s.event(ctx, old, EventRemoveFailed, fmt.Sprintf("sostituito, ma il torrent non è passato alla semina fino al minimo (%s): %s", removeReason(err), old.Title), false)
			} else {
				res.Retired = append(res.Retired, strings.ToLower(old.InfoHash))
				old.Note = replaced + "; il torrent resta a seminare fino al minimo di rapporto, poi si toglie da solo"
			}
			if err := s.Store.UpdateGrab(ctx, old); err != nil {
				olog.Error("save the note of a replaced grab", "err", err)
			}
			s.removeTried(ctx, old, olog)
			continue
		}
		if newPath == "" && s.waitReplaced(ctx, old, rp.Seed, olog) {
			// The new torrent has no path yet: the old one stays, stopped,
			// and its mark too; the monitor removes it once the new one has
			// its folder, with its files only if they are not the new one's.
			res.Waiting = append(res.Waiting, strings.ToLower(old.InfoHash))
			old.Note = replaced + "; " + waitingNote
			if err := s.Store.UpdateGrab(ctx, old); err != nil {
				olog.Error("save the note of a replaced grab", "err", err)
			}
			continue
		}
		removed, retired, kept, err := s.removeReplaced(ctx, old, rp.Seed, newPath, olog.With(rp.Seed.seedAttrs()...))
		if kept != nil {
			res.FilesKept = append(res.FilesKept, *kept)
		}
		switch {
		case errors.Is(err, ErrTorrentChecking):
			// A check started after the plan (the guard of the engine):
			// nothing decided, the mark stays, and the monitor completes
			// the replacement once the check is over (finishReplacement).
			res.Checking = append(res.Checking, strings.ToLower(old.InfoHash))
			old.Note = replaced + "; il torrent vecchio è in controllo: lo toglie il monitor a controllo finito"
			olog.Info("replaced torrent being checked: left to the monitor, after the check")
			if err := s.Store.UpdateGrab(ctx, old); err != nil {
				olog.Error("save the note of a replaced grab", "err", err)
			}
			continue
		case retired:
			res.Retired = append(res.Retired, strings.ToLower(old.InfoHash))
			old.Note = replaced + "; il torrent vecchio, completato nel frattempo, resta a seminare fino al minimo di rapporto, poi si toglie da solo"
		case err != nil:
			res.NotRemoved = append(res.NotRemoved, strings.ToLower(old.InfoHash))
			old.Note = replaced + "; torrent NON tolto (" + removeReason(err) + "): toglilo a mano"
			olog.Error("replaced torrent could not be removed: it stays in the downloader, with no grab", "err", err)
			s.event(ctx, old, EventRemoveFailed, fmt.Sprintf("sostituito, ma il torrent non è stato tolto (%s): toglilo a mano: %s", removeReason(err), old.Title), false)
		case removed:
			res.Removed = append(res.Removed, strings.ToLower(old.InfoHash))
		}
		if kept != nil {
			old.Note = fmt.Sprintf("%s; torrent tolto, file conservati in %s perché %s: toglili a mano se non servono", replaced, kept.Path, kept.Reason())
			s.event(ctx, old, EventFilesKept, fmt.Sprintf("sostituito: torrent tolto, file conservati in %s perché %s (toglili a mano se non servono): %s", kept.Path, kept.Reason(), old.Title), false)
		}
		if err := s.Store.UpdateGrab(ctx, old); err != nil {
			olog.Error("save the note of a replaced grab", "err", err)
		}
		s.removeTried(ctx, old, olog)
	}
}

// testCrashAfterReplaceRecorded, for a test, stops Adopt right after the
// transaction that marks the replaced grabs, as a crash would.
var testCrashAfterReplaceRecorded = func() bool { return false }

// removeTried clears the mark of a replaced grab once the removal of its
// torrent was tried, whatever the outcome: its note and its events say it
// (a torrent not removed: to remove by hand, as before). The mark covers a
// crash before the try only.
func (s *Service) removeTried(ctx context.Context, old store.Grab, log *slog.Logger) {
	if err := s.Store.SetRemovePending(ctx, old.ID, false); err != nil {
		log.Warn("mark of the replacement not cleared: the monitor completes it", "err", err)
	}
}

// waitingNote says, on the grab of a replaced torrent kept until the new one
// has its metadata, what happens to it.
const waitingNote = "il torrent vecchio resta fermo finché il nuovo riceve i metadati: poi lo toglie il monitor, con i file se non sono del nuovo"

// keptInLibraryNote says, on the old grab of an imported one being replaced
// (D36), that it stays in the library and seeds until the new torrent is
// imported. Written with the mark remove_pending (Adopt, the retry of a
// swap) and put back by waitingAgain.
const keptInLibraryNote = "resta in libreria e a seminare finché il torrent nuovo non è importato"

// packReplacedNote is the note of an episode grab that a complete held pack
// replaces (D42), written with the mark remove_pending.
const packReplacedNote = "sostituito dal pacchetto della stagione, non peggiore"

// isNormalReplacementNote says whether the note of a grab with the mark
// remove_pending is one written on purpose with the mark, by a replacement
// that waits for something (the metadata of the new torrent, D38; the import
// of the new grab, D36; the import of the pack, D42): finishing it is the
// normal end. Any other note with the mark means a replacement cut halfway.
// Every writer of these notes uses the constants above, and a test checks
// each of them against this function.
func isNormalReplacementNote(note string) bool {
	return strings.Contains(note, waitingNote) ||
		strings.Contains(note, keptInLibraryNote) ||
		note == packReplacedNote || note == largerReplacedNote || note == groupDoneNote
}

// waitsForNew reports whether the old torrent of a replacement waits for
// the new one (D38): the path of the new one is not known yet (no metadata)
// and the old one would go now with files that could go, which might be
// the new one's. One left to seed to the minimum (Retire) does not wait:
// the engine removes it at the minimum, with its guard; one whose files
// never go (no path, outside the folder of the downloads) neither.
func waitsForNew(old download.Torrent, newPath, savePath string, seed SeedState) bool {
	return strings.TrimSpace(newPath) == "" && !seed.Retire && filesRemovable(savePath, old.ContentPath)
}

// pauser is a downloader that can stop a torrent on purpose (the embedded
// engine, download.Controller); qBittorrent's adapter cannot.
type pauser interface {
	Pause(ctx context.Context, hash string) error
}

// waitReplaced keeps the torrent of a grab replaced by hand until the new
// one has its metadata, when it waits for it (waitsForNew): one not complete
// is paused, with a downloader that can (pauser; with qBittorrent it goes
// on), and the mark of the replacement stays for the monitor. false:
// it does not wait (or it cannot be read), and goes as always.
func (s *Service) waitReplaced(ctx context.Context, g store.Grab, seed SeedState, log *slog.Logger) bool {
	t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
	if err != nil || !waitsForNew(t, "", s.SavePath, seed) {
		return false
	}
	paused := false
	if c, ok := s.Torrents.(pauser); ok && t.Progress < 1 && !t.Checking {
		if err := c.Pause(ctx, t.Hash); err != nil {
			log.Warn("replaced torrent not paused while it waits for the new one", "err", err)
		} else {
			paused = true
		}
	}
	log.Info("replaced torrent kept until the new one has its metadata", "content_path", t.ContentPath, "paused", paused, "progress", t.Progress)
	return true
}

// removeRetryWait is the pause before the second try of a removal.
var removeRetryWait = 2 * time.Second

// removeReplaced removes from qBittorrent the torrent of a grab replaced by
// hand, with its files only as filesVerdict decides: inside QBT_SAVE_PATH,
// not those of the new torrent (at newPath: the same path, or one inside the
// other; an unknown newPath may be either, so the files stay) nor of any
// other torrent of the client, trying twice.
// The decision for it is seed (seedDecision of the plan): planned as not
// complete and complete by now, it is left to seed to the minimum (retired).
// One being checked by now is not touched (ErrTorrentChecking).
// removed is false when the torrent was not there any more; kept says which
// files that could have gone were kept, and why; nil when none.
func (s *Service) removeReplaced(ctx context.Context, g store.Grab, seed SeedState, newPath string, log *slog.Logger) (removed, retired bool, kept *KeptFiles, err error) {
	for try := 1; ; try++ {
		var t download.Torrent
		t, err = getTorrent(ctx, s.Torrents, g.IDs()...) // by every hash it is known by
		if errors.Is(err, download.ErrNoTorrent) {
			return false, false, nil, nil
		}
		if err == nil {
			files, why := filesVerdict(ctx, s.Torrents, s.SavePath, t, &newPath, log)
			kept = nil
			if !files && why != keptOutside && why != keptNoPath {
				// Files that could have gone, kept: told to the person.
				kept = &KeptFiles{Hash: strings.ToLower(g.InfoHash), Path: t.ContentPath, Shared: why == keptShared}
				if why != keptShared && why != keptUnknown {
					kept.Why = why
				}
			}
			// Planned as not complete: DeleteIncomplete, and decided again
			// with the default if it completed meanwhile (removeDecided).
			var r removal
			if r, err = removeDecided(ctx, s.Torrents, t.Hash, seed, files, log); err == nil {
				if r.retired {
					log.Warn("replaced torrent completed meanwhile: left to seed to the minimum ratio", "content_path", t.ContentPath, "new_content_path", newPath)
					return false, true, nil, nil
				}
				if r.kept {
					// Kept by the engine at the removal: a torrent with
					// files there came after the decision.
					kept = &KeptFiles{Hash: strings.ToLower(g.InfoHash), Path: t.ContentPath, Why: keptMeanwhile}
				}
				log.Warn("replaced torrent removed", "delete_files", r.gone, "content_path", t.ContentPath, "new_content_path", newPath, "files_kept", kept != nil,
					"completed_meanwhile", r.completed)
				return true, false, kept, nil
			}
		}
		if try == 2 || errors.Is(err, download.ErrNotOurs) || errors.Is(err, ErrTorrentChecking) {
			return false, false, nil, err
		}
		log.Warn("replaced torrent not removed, trying again", "err", err)
		select {
		case <-ctx.Done():
			return false, false, nil, ctx.Err()
		case <-time.After(removeRetryWait):
		}
	}
}

// Why the files of a replaced torrent were kept.
const (
	keptShared  = "coincidono con quelli del torrent nuovo"
	keptUnknown = "il torrent nuovo non ha ancora un percorso (metadati non ricevuti): potrebbero essere i suoi"
)

// samePlace reports whether two content paths are the same files: the same
// path, or one inside the other. An unknown path (no metadata yet) is not.
func samePlace(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b) || library.Inside(a, b) || library.Inside(b, a)
}

// firstCheck is the first look of the monitor at an adopted torrent: a
// complete one is imported at once.
func (s *Service) firstCheck(ctx context.Context, res AdoptResult) (AdoptResult, error) {
	g := res.Grab
	req, err := s.Store.Request(ctx, g.RequestID)
	if err != nil {
		return res, err
	}
	log := s.log().With("request", req.ID, "hash", g.InfoHash)
	t, err := s.waitTorrent(ctx, g.IDs()...)
	if err != nil {
		log.Warn("adopted torrent not readable yet, the monitor will follow it", "err", err)
		return res, nil
	}
	// The first check is one of the monitor's, under the lock of the
	// request: a round in progress skips the request or has handled the
	// grab already, and then it is left alone.
	unlock, err := s.Store.RequestLocks().Lock(ctx, req.ID)
	if err != nil {
		return res, err
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	grabs, err := s.Store.Grabs(ctx, req.ID)
	if err != nil {
		return res, err
	}
	if i := slices.IndexFunc(grabs, func(x store.Grab) bool { return x.ID == g.ID }); i >= 0 {
		g = grabs[i]
	}
	if !g.State.Active() || !g.CheckedAt.IsZero() {
		res.Grab = g
		return res, nil
	}
	w := &seek{}
	c, err := s.checkGrab(ctx, g, &t, false, w)
	if err != nil {
		return res, err
	}
	if s.startSeek(w, c) {
		unlock() // checkMu always comes before it
		locked = false
		last, left, err := s.runSeek(ctx, w)
		if err != nil {
			return res, err
		}
		if !left {
			c = last // finished there, if it was imported
		}
		res.Check, res.Grab, res.Imported = &c, c.Grab, inTheLibrary(c.Grab)
		return res, nil
	}
	res.Check, res.Grab = &c, c.Grab
	if inTheLibrary(c.Grab) {
		res.Imported = true
		if _, err := MarkFinished(ctx, s.Store, s.log(), req.ID); err != nil {
			return res, err
		}
	}
	return res, nil
}

// sameReplaces reports whether two plans replace the same downloads the same
// way: removed or not, left to seed to the minimum or not, with their files
// or not, and, for an imported one, the same library files. The ratio is not
// compared: it changes all the time.
func sameReplaces(a, b []ReplacePlan) bool {
	return slices.EqualFunc(a, b, func(x, y ReplacePlan) bool {
		return x.Grab.ID == y.Grab.ID && x.Remove == y.Remove && x.Seed.Retire == y.Seed.Retire && x.Files == y.Files &&
			x.Imported == y.Imported && slices.Equal(x.LibraryFiles, y.LibraryFiles)
	})
}

// replaceNote says, in Italian, what happens to the torrent of a replaced
// download with a downloader that seeds to a minimum ratio: its ratio and
// the minimum, whether it stays to seed or goes now, and its files.
func replaceNote(rp ReplacePlan, old download.Torrent, newPath, savePath string) string {
	var files string
	switch {
	case strings.TrimSpace(old.ContentPath) == "":
		files = "nessun file da togliere"
	case savePath != "" && filepath.Clean(old.ContentPath) == filepath.Clean(savePath):
		files = "i file restano: il percorso è la cartella dei download stessa (" + old.ContentPath + ")"
	case !filesRemovable(savePath, old.ContentPath):
		files = "i file restano: sono fuori dalla cartella dei download (" + old.ContentPath + ")"
	case strings.TrimSpace(newPath) == "":
		files = "i file restano: il torrent nuovo non ha ancora un percorso, potrebbero essere i suoi"
	case samePlace(old.ContentPath, newPath):
		files = "i file restano: coincidono con quelli del torrent nuovo"
	case rp.FilesWhy != "":
		files = "i file restano: " + rp.FilesWhy
	case rp.Seed.Retire:
		files = "poi il motore lo toglie con i file (" + old.ContentPath + ")"
	default:
		files = "con i file (" + old.ContentPath + ")"
	}
	state := rp.Seed.seedText(old.Progress)
	if waitsForNew(old, newPath, savePath, rp.Seed) && !rp.Seed.Checking {
		stop := "si ferma e resta"
		if rp.Seed.Complete {
			stop = "resta a seminare"
		}
		return state + ": " + stop + " finché il torrent nuovo riceve i metadati; poi si toglie, con i file se non sono del nuovo (" + old.ContentPath + ")"
	}
	switch {
	case rp.Seed.Retire:
		return state + ": resta a seminare fino al minimo; " + files
	case rp.Seed.BelowMinimumNow():
		return state + ": tolto subito, come scelto; " + files
	case !rp.Seed.Complete:
		return state + ": tolto subito; " + strings.Replace(files, "con i file", "con i file parziali", 1)
	}
	return state + ": tolto subito; " + files
}

// postponeAfterUpgradeSent starts again from now the library row (D48) of the
// grab oldGrabID, the one an automatic replacement has just replaced, with a
// note that says it was sent. The key is the one of that grab (LibraryEpisode,
// read in tx), never the one of the new torrent: the round rebuilds the row from the
// import of the old grab, under its own key. One row only; nothing is written
// when the grab is not there. Database writes only.
func postponeAfterUpgradeSent(ctx context.Context, tx *store.Store, requestID, oldGrabID int64, now time.Time) error {
	grabs, err := tx.Grabs(ctx, requestID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(grabs, func(x store.Grab) bool { return x.ID == oldGrabID })
	if i < 0 {
		return nil
	}
	episode, ok, err := LibraryEpisode(ctx, tx, grabs[i])
	if err != nil || !ok {
		return err
	}
	note := "sostituzione avviata il " + now.In(time.Local).Format("02/01") + " alle " + now.In(time.Local).Format("15:04")
	return postponeLibraryRowNoted(ctx, tx, requestID, grabs[i].Season, episode, now, note)
}

// goneByHandNote is the note of an episode of a download replaced by hand by
// one that does not hold it.
const goneByHandNote = "da cercare di nuovo: il download che la conteneva è stato sostituito a mano"

// searchReplacedIn puts back to search the episodes of the larger downloads
// that go before they are imported (plan.Replaces, replaced already in tx) and
// that the one in their place does not hold.
func (s *Service) searchReplacedIn(ctx context.Context, tx *store.Store, plan AdoptPlan) error {
	for _, rp := range plan.Replaces {
		if rp.Imported {
			continue
		}
		if err := searchGoneIn(ctx, tx, s.log(), rp.Grab, goneByHandNote, s.now()); err != nil {
			return err
		}
		// Those the library has are not to be searched either.
		if err := settleSeasonIn(ctx, tx, s.log(), rp.Grab.RequestID, rp.Grab.Season, goneByHandNote, s.now()); err != nil {
			return err
		}
	}
	return nil
}

// markAdopted marks the items the torrent holds as sent (the movie, the
// season, or the episodes and then the season as sent or partial; total is
// the episodes of the season, 0 when unknown) and drops their automatic
// searches, all in the transaction tx.
func markAdopted(ctx context.Context, tx *store.Store, req store.Request, tg AdoptTarget, total int, note string) error {
	if tg.IsSpecial() {
		// A special is an item of its own (0, episode) and nothing more: season
		// 0 has no season item, no partial state, and the specials are never
		// in the schedule, so nothing of the season or of the schedule is touched.
		for _, e := range tg.Episodes {
			if err := tx.SetItem(ctx, req.ID, 0, e, store.StateSent, note); err != nil {
				return err
			}
		}
		return nil
	}
	if tg.Movie() || tg.Pack() {
		if err := tx.SetItem(ctx, req.ID, tg.Season, 0, store.StateSent, note); err != nil {
			return err
		}
		if tg.Movie() {
			return tx.DeleteSchedule(ctx, req.ID, 0, 0)
		}
		// The pack covers the episodes not found before it.
		if err := tx.DropUnsentEpisodes(ctx, req.ID, tg.Season); err != nil {
			return err
		}
		return tx.DeleteSeasonSchedule(ctx, req.ID, tg.Season)
	}
	// Only the episodes TMDB has are marked (message 389, G1-2).
	var known []int
	eps, err := tx.Episodes(ctx, req.ID)
	if err != nil {
		return err
	}
	for _, e := range eps {
		if e.Season == tg.Season && e.Episode > 0 {
			known = append(known, e.Episode)
		}
	}
	for _, e := range tg.Episodes {
		if len(known) > 0 && !slices.Contains(known, e) {
			continue
		}
		if err := tx.SetItem(ctx, req.ID, tg.Season, e, store.StateSent, note); err != nil {
			return err
		}
		if err := tx.DeleteSchedule(ctx, req.ID, tg.Season, e); err != nil {
			return err
		}
	}
	// A pack is not searched once an episode is sent.
	if err := tx.DeleteSchedule(ctx, req.ID, tg.Season, 0); err != nil {
		return err
	}
	items, err := tx.Items(ctx, req.ID)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == tg.Season && it.Episode == 0 }) {
		// A request of episodes only: the season has no item of its own, so
		// the season is never searched for what is missing, and the request is
		// never concluded (Done needs an item of a season).
		return nil
	}
	have := 0
	for _, it := range items {
		if it.Season == tg.Season && it.Episode > 0 && it.State == store.StateSent {
			have++
		}
	}
	// An episode that came with a pack may have no item of its own: another
	// download holds it, and it is not to be searched.
	grabs, err := tx.Grabs(ctx, req.ID)
	if err != nil {
		return err
	}
	imports, err := importsIfPartial(ctx, tx, grabs)
	if err != nil {
		return err
	}
	for _, e := range known {
		if slices.ContainsFunc(items, func(it store.Item) bool { return it.Season == tg.Season && it.Episode == e }) ||
			len(coveringGrabs(grabs, imports, targetOf(true, tg.Season, []int{e}), "")) == 0 {
			continue
		}
		if err := tx.SetItem(ctx, req.ID, tg.Season, e, store.StateSent, ""); err != nil {
			return err
		}
		have++
	}
	if total == 0 {
		return tx.SetItem(ctx, req.ID, tg.Season, 0, store.StatePartial, fmt.Sprintf("%d episodi inviati", have))
	}
	state, text := store.StatePartial, fmt.Sprintf("%d di %d episodi inviati", have, total)
	if have >= total {
		state, text = store.StateSent, "tutti gli episodi inviati"
	}
	return tx.SetItem(ctx, req.ID, tg.Season, 0, state, text)
}

// eventIn records an event in a transaction; a failure is only logged, like event.
func (s *Service) eventIn(ctx context.Context, tx *store.Store, g store.Grab, kind, msg string) {
	if err := tx.AddEvent(ctx, store.Event{RequestID: g.RequestID, GrabID: g.ID, Kind: kind, Message: msg}); err != nil {
		s.log().Error("save event", "request", g.RequestID, "kind", kind, "err", err)
	}
}

// coversGrab is covers for a grab that may be partial: a partial pack holds
// only the episodes of its imports (imports of the whole request), never the
// pack, and it is not active.
func coversGrab(g store.Grab, imports []store.Import, tg AdoptTarget) bool {
	if g.State != store.GrabPartial {
		return covers(g, tg)
	}
	if g.Season != tg.Season || tg.Season == 0 || tg.Pack() {
		return false
	}
	for _, im := range imports {
		if im.GrabID != g.ID || im.Season != g.Season {
			continue
		}
		if slices.ContainsFunc(ImportedEpisodes(im), func(e int) bool { return slices.Contains(tg.Episodes, e) }) {
			return true
		}
	}
	return false
}

// importsIfPartial reads the imports of the request of grabs when one of
// them is a partial pack (the only state whose cover depends on them); nil
// otherwise. st may be a transaction.
func importsIfPartial(ctx context.Context, st *store.Store, grabs []store.Grab) ([]store.Import, error) {
	for _, g := range grabs {
		if g.State == store.GrabPartial {
			return st.Imports(ctx, g.RequestID)
		}
	}
	return nil, nil
}

// coveringGrabs lists the grabs that already hold something the target
// wants. Replaced grabs and the one of release ignore do not count. imports
// are the files of the request, read by importsIfPartial.
func coveringGrabs(grabs []store.Grab, imports []store.Import, tg AdoptTarget, ignore string) []store.Grab {
	var out []store.Grab
	for _, g := range grabs {
		if g.State != store.GrabReplaced && g.ReleaseID != ignore && coversGrab(g, imports, tg) {
			out = append(out, g)
		}
	}
	return out
}

// seasonEpisodes counts the episodes of a season: from the saved metadata,
// or from TMDB when there is none. 0 when unknown.
func (s *Service) seasonEpisodes(ctx context.Context, req store.Request, season int) (int, error) {
	eps, err := s.Store.Episodes(ctx, req.ID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range eps {
		if e.Season == season {
			n++
		}
	}
	if n > 0 || s.TMDB == nil {
		return n, nil
	}
	sd, err := s.TMDB.Season(ctx, req.TMDBID, season)
	if err != nil {
		return 0, err
	}
	return len(sd.Episodes), nil
}

// manualTorrent finds a torrent added by hand to a downloader that is a
// whole client (the embedded engine): any of the ids. ok is false when the
// downloader has no such torrent (qBittorrent: another category stays
// another category). A retiring torrent (its request deleted, seeding to
// the minimum) is not linked again: an error says so.
func (s *Service) manualTorrent(ctx context.Context, ids ...string) (download.Torrent, bool, error) {
	c, ok := s.Torrents.(download.Controller)
	if !ok {
		return download.Torrent{}, false, nil
	}
	all, err := c.ListAll(ctx)
	if err != nil {
		return download.Torrent{}, false, err
	}
	for _, t := range all {
		if !t.Has(ids...) {
			continue
		}
		switch t.Role {
		case download.RoleManual:
			return t, true, nil
		case download.RoleRetiring:
			return download.Torrent{}, false, userErrorf("il torrent %s è in semina fino al minimo, poi si toglie da solo: non si collega", strings.ToLower(t.Hash))
		}
	}
	return download.Torrent{}, false, nil
}

// handBack gives back to the hand a torrent added by hand that an adoption
// made one of the requests and could not record, unless a grab uses any of
// its hashes meanwhile (then it is that grab's).
func (s *Service) handBack(ctx context.Context, hash string, ids []string, log *slog.Logger) {
	ctx, cancel := undoing(ctx)
	defer cancel()
	owners, err := s.Store.RequestsHolding(ctx, ids...)
	switch {
	case err != nil:
		log.Error("adoption not recorded: the torrent stays one of the requests with no grab (an orphan)", "err", err)
		return
	case len(owners) > 0:
		log.Warn("adoption not recorded, but another grab has the torrent now: it stays of the requests", "requests", owners)
		return
	}
	if err := s.Torrents.(download.Controller).Release(ctx, hash); err != nil {
		log.Error("adoption not recorded: the torrent stays one of the requests with no grab (an orphan)", "err", err)
		return
	}
	log.Info("adoption not recorded: the torrent added by hand goes back to the hand")
}

// retireReplaced leaves the torrent of a replaced grab to seed to the
// minimum ratio (disposal.go): the engine then removes it with its files,
// keeping those another torrent has (the new one among them).
func (s *Service) retireReplaced(ctx context.Context, g store.Grab, seed SeedState, newPath string, log *slog.Logger) error {
	t, err := getTorrent(ctx, s.Torrents, g.IDs()...)
	if err != nil {
		return err
	}
	_, err = dispose(ctx, s.Torrents, t.Hash, seed, false, log, "replaced torrent left to seed to the minimum ratio",
		"content_path", t.ContentPath, "new_content_path", newPath)
	return err
}
