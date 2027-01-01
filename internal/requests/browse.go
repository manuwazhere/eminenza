package requests

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/scoring"
	"github.com/manuwazhere/eminenza/internal/store"
)

// BrowseTorrents is the free search of the page «Cerca torrent» (D49): the
// text as it is, one search per indexer (`t=search q=text`), no title, year,
// size or episode filter, and no request: it takes no lock of any request and
// saves nothing. It waits for its turn like every search (SEARCH_PAUSE), as
// the action by hand of burst (nil: a search of its own); onWait, when not
// nil, is told when the wait is expected to end, before each sleep (see
// Pacer.WaitNotify). each gets the releases of every indexer as soon as it is
// done, with its status (an indexer that cannot hand them over one by one,
// all of them at the end, one call per status). The statuses come back in
// the end, ErrNoIndexer when there is no indexer; a failure that prevents
// any search is the error, with the message of the service.
func (s *Service) BrowseTorrents(ctx context.Context, text string, burst *Burst, each func(rs []indexer.Release, st indexer.Status), onWait func(until time.Time)) ([]indexer.Status, error) {
	if s.Indexer == nil {
		return nil, ErrNoIndexer
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("browse torrents: %w", ErrEmptyText)
	}
	log := s.log().With("text", text)
	log.Info("searching torrents by hand")
	defer during(&s.working.searches)()
	turn, err := s.Pace.WaitNotify(ctx, burst, onWait)
	if err != nil {
		return nil, err
	}
	q := indexer.Query{Titles: []string{text}}
	var rels []indexer.Release
	var statuses []indexer.Status
	searched := s.Copies.searching()
	if ix, ok := s.Indexer.(indexer.Each); ok {
		rels, statuses, err = ix.SearchEach(ctx, q, each)
	} else {
		rels, statuses, err = s.Indexer.Search(ctx, q)
		if err == nil && each != nil {
			for _, st := range statuses {
				var mine []indexer.Release
				for _, r := range rels {
					if r.Indexer == st.Indexer {
						mine = append(mine, r)
					}
				}
				each(mine, st)
			}
		}
	}
	searched()
	if perr := s.Pace.Done(ctx, turn); perr != nil {
		log.Error("end of the search not saved: every search, of every process, waits until it stops counting as running",
			"max_wait", DefaultSearchHold, "tries", doneTries, "err", perr)
	}
	if err != nil {
		err = fmt.Errorf("search %q: %w", text, err)
		return nil, s.searchError(err)
	}
	info := summarise(statuses)
	log.Info("search done", "found", len(rels), "indexers", info.Indexers, "disabled", info.Disabled, "indexer problems", indexerProblems(statuses))
	for _, st := range statuses {
		args := []any{"indexer", st.Indexer, "queries", queryLines(st.Queries)}
		if line := indexer.AttrsLine(st.Attrs); line != "" {
			args = append(args, "attrs", line)
		}
		log.Info("indexer queries", args...)
	}
	return statuses, nil
}

// ErrEmptyText is a free search with no text.
var ErrEmptyText = fmt.Errorf("nessun testo da cercare")

// BrowseRow is a release of the free search with what the profile says of
// it, for the page «Cerca torrent». Nothing hides it: a release under
// MIN_SCORE is shown, marked.
type BrowseRow struct {
	Release  indexer.Release
	Score    int
	Tag      string // "ITA" or "non-ITA" (the custom formats of those names that applied); "" when none did
	Passes   bool   // Score >= MIN_SCORE
	MinScore int
	Quality  string // read from the name, e.g. "WEBDL-1080p"; "" when the name says nothing
	Codec    string
	// ReadHash is the info hash read from the file or the magnet of a release
	// the indexer gave without one (message 610), lower case: Release stays as
	// the indexer gave it, with its ID.
	ReadHash string
}

// Hash is the info hash of the release, given by its indexer or read after;
// "" when it is not known.
func (r BrowseRow) Hash() string {
	if r.Release.InfoHash != "" {
		return r.Release.InfoHash
	}
	return r.ReadHash
}

// ItalianTitles are the Italian titles of a request, for the rule on releases
// with no language tag: the TMDB it-IT title and the original title (Italian
// whenever the rule can apply).
func ItalianTitles(req store.Request) []string {
	return []string{req.Title, req.OriginalTitle}
}

// AnnotateOriginal scores a release of the free search as the lists of the
// requests do: the custom formats of the profile on the parsed name. A nil
// profile gives no score and passes everything. For a search that is for an
// episode of a title (a request's or not), original is the original language of the title, which
// the release with no language tag is taken to be in, as in the search of the
// request (an Italian show without the tag ITA scores 0, not -10000); italian
// are its Italian titles (ItalianTitles), as in that search.
func AnnotateOriginal(rel indexer.Release, p *scoring.Profile, original string, italian []string) BrowseRow {
	info := release.Parse(rel.Title)
	row := BrowseRow{Release: rel, Passes: true}
	switch q := info.Quality; {
	case q.Source == release.SourceUnknown && q.Resolution > 0:
		row.Quality = fmt.Sprintf("%dp", q.Resolution)
	case q.Source != release.SourceUnknown:
		row.Quality = q.String()
	}
	if info.Codec != release.CodecUnknown {
		row.Codec = info.Codec.String()
	}
	if p == nil {
		return row
	}
	res := p.Score(info, original, italian)
	row.Score, row.MinScore = res.Score, p.MinScore
	row.Passes = res.Score >= p.MinScore
	for _, f := range res.Formats {
		switch f {
		case "ITA", "non-ITA":
			row.Tag = f
		}
	}
	return row
}

// Annotate is AnnotateOriginal with the profile of the service.
func (s *Service) Annotate(rel indexer.Release, original string, italian []string) BrowseRow {
	return AnnotateOriginal(rel, s.Profile, original, italian)
}

// Fetch gets what to send for a release of the free search: its magnet or
// its .torrent, as the choice of «Usa questa» has it (GRAB_PREFER, the other
// as a fallback). A failure of the indexer is a *FetchError (view.FetchMessage
// says it in Italian), ErrNoIndexer when there is no indexer. It takes no
// lock and saves nothing.
func (s *Service) Fetch(ctx context.Context, rel indexer.Release) (indexer.Payload, error) {
	if s.Indexer == nil {
		return indexer.Payload{}, ErrNoIndexer
	}
	p, _, err := s.fetchFile(ctx, rel, s.fileLimit(0), true)
	if err != nil {
		return indexer.Payload{}, &FetchError{Indexer: rel.Indexer, Err: err}
	}
	return p, nil
}

// ErrBrowseWrongEpisode is returned by ChosenFromBrowse for a release whose
// name says another episode, season or the whole of a season than the one the
// search was for. There is no way to take it anyway: the files of the torrent
// would be linked to an episode they are not.
var ErrBrowseWrongEpisode = errors.New("il nome della release dice un'altra puntata")

// ChosenFromBrowse is the release of the free search that the adoption of the
// target is for: «Usa questa» of the page «Cerca torrent», sent by hand for the
// special (or, D50, the episode) of a request the search was made for. It refuses, before
// anything is fetched, a name that says another episode (ErrBrowseWrongEpisode,
// never with an «Usa comunque») and a release below MIN_SCORE unless accept
// says it is chosen anyway (ErrChooseRefused, as the list of the releases
// does). For a special a name that says no episode at all is taken: that is
// how the specials are looked for, by their name; for an episode (episodeNameSays)
// it must say the season and the episodes. It changes nothing for the other ways of
// linking a torrent.
func ChosenFromBrowse(row BrowseRow, target AdoptTarget, accept bool) (*Chosen, error) {
	if said, ok := browsedNameSays(row.Release.Title, target); !ok {
		return nil, wrongEpisode(said, target)
	}
	c := &Chosen{ReleaseID: row.Release.ID(), Indexer: row.Release.Indexer, Score: row.Score, Quality: row.Quality, Size: row.Release.Size}
	if !row.Passes {
		c.Refused = fmt.Sprintf("punteggio %d, sotto il minimo %d", row.Score, row.MinScore)
		if !accept {
			return nil, fmt.Errorf("%w: %s", ErrChooseRefused, c.Refused)
		}
	}
	return c, nil
}

// CheckBrowsedPlan is the same refusal for the name of the torrent itself,
// which the plan of «Usa questa» of the free search knows (the file, or the
// dn of the magnet): the title the indexer gave may say nothing while the
// torrent says another episode. A plan with no name is not refused.
func CheckBrowsedPlan(plan AdoptPlan, target AdoptTarget) error {
	if plan.Name == "" {
		return nil
	}
	if said, ok := browsedNameSays(plan.Name, target); !ok {
		return wrongEpisode(said, target)
	}
	return nil
}

// wrongEpisode is the refusal of a name that says said instead of the target.
func wrongEpisode(said string, tg AdoptTarget) error {
	return fmt.Errorf("%w: dice %s, non %s", ErrBrowseWrongEpisode, said, tg.marker())
}

// browsedNameSays checks the name of a release against the special the search
// is for. It returns what the name says, and false when that is not the
// special: a season (or several, or the whole of season 0) or other episodes of
// season 0. A name with no season marker (a bare episode number included)
// says nothing, so it is the target's.
func browsedNameSays(name string, tg AdoptTarget) (said string, ok bool) {
	if !tg.IsSpecial() {
		return episodeNameSays(name, tg)
	}
	info := release.Parse(name)
	switch {
	case !info.TV:
		return "", true
	case info.Season > 0 && len(info.Seasons) > 1:
		return fmt.Sprintf("S%02d-S%02d", info.Season, info.Seasons[len(info.Seasons)-1]), false
	case info.Season > 0:
		return AdoptTarget{Season: info.Season, Episodes: sortedCopy(info.Episodes)}.marker(), false
	case len(info.Episodes) == 0:
		return "S00 (la stagione 0 intera)", false
	}
	eps := release.SpecialEpisodes(name)
	if eps == nil {
		return "", true // episode numbers with no season: not said which
	}
	if slices.Equal(sortedCopy(eps), tg.Episodes) {
		return "", true
	}
	return AdoptTarget{Episodes: sortedCopy(eps)}.marker(), false
}

// episodeNameSays is browsedNameSays for an episode of a season that is not
// the specials (D50): the name must say that season and exactly those
// episodes. A season pack, other episodes, another season or several
// seasons are refused with what they say; a name that says no season (a
// bare episode number included, when it is the target's) says nothing, so it
// is the target's.
func episodeNameSays(name string, tg AdoptTarget) (said string, ok bool) {
	info := release.Parse(name)
	switch {
	case !info.TV:
		return "", true
	case info.Season > 0 && len(info.Seasons) > 1:
		return fmt.Sprintf("S%02d-S%02d", info.Season, info.Seasons[len(info.Seasons)-1]), false
	case info.Season == 0 && len(info.Episodes) == 0:
		return "", true
	case info.Season == 0 && release.SpecialEpisodes(name) != nil: // it says season 0 itself
		return AdoptTarget{Episodes: sortedCopy(info.Episodes)}.marker(), false
	case info.Season == 0: // episode numbers with no season
		if slices.Equal(sortedCopy(info.Episodes), tg.Episodes) {
			return "", true
		}
		return AdoptTarget{Season: tg.Season, Episodes: sortedCopy(info.Episodes)}.marker(), false
	case info.Season != tg.Season || len(info.Episodes) == 0 || !slices.Equal(sortedCopy(info.Episodes), tg.Episodes):
		return AdoptTarget{Season: info.Season, Episodes: sortedCopy(info.Episodes)}.marker(), false
	}
	return "", true
}
