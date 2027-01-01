// Package indexer searches torrent indexers for releases.
//
// Indexer is implemented by the Prowlarr Torznab client and, later, by native
// adapters for single trackers.
package indexer

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MaxQueries is how many searches a movie or episode Query may cost on each
// indexer.
const MaxQueries = 6

// MaxSeasonQueries is the same cap for a whole-season search: two more than
// MaxQueries, room for the "Season 01" and "Stagione 1" searches of the first
// title without dropping any of the name searches of MaxQueries.
const MaxSeasonQueries = 8

// maxQueries is the cap that applies to q.
func maxQueries(q Query) int {
	n := MaxQueries
	if isSeasonSearch(q) {
		n = MaxSeasonQueries
	}
	if q.Max > 0 && q.Max < n {
		n = q.Max
	}
	return n
}

// isSpecial reports whether q asks for one special (an episode of season 0)
// of a show.
func isSpecial(q Query) bool {
	return q.TV && q.Season == 0 && q.Episode > 0
}

// isSeasonSearch reports whether q asks for a whole season of a show.
func isSeasonSearch(q Query) bool {
	return q.TV && q.Season > 0 && q.Episode == 0
}

// Query describes what to search for.
type Query struct {
	TV     bool
	Titles []string // search texts of the title, most useful first, without the year
	Year   int      // movies: the release year, also searched with each title
	IMDbID string   // "tt…", empty when unknown
	TMDBID int
	TVDBID int

	// TV only. Season 0 with Episode 0 searches every season; Episode 0 with
	// a season the whole season; Season 0 with an Episode a special (S00E05),
	// searched by text only: no id search and no season or ep parameter, which
	// some indexers read as absent when 0.
	Season  int
	Episode int

	// Text, when set, is searched as it is, alone and with no suffix, no
	// year and no ids: a free text of the user (the name of a special).
	Text string
	// Max, when set and below the usual cap, lowers the number of searches
	// each indexer is asked for this query.
	Max int
}

// Release is a torrent found by an indexer. DownloadURL and MagnetURL may
// embed credentials (API keys, passkeys): String and LogValue leave them out.
type Release struct {
	Indexer     string   // the indexer the kept copy comes from
	AlsoOn      []string // other indexers with the same release (same info hash or GUID)
	Title       string
	GUID        string
	InfoHash    string // lower-case hex, empty when unknown
	DownloadURL string
	MagnetURL   string
	Size        int64
	Seeders     int
	Peers       int
	// Grabs and Leechers are nil when the indexer did not give them (a zero
	// is a real zero). Leechers is peers minus seeders when only those two
	// are given and peers is not below seeders.
	Grabs    *int
	Leechers *int
	// NoSeeders and NoCategory say that the indexer has the field but it
	// could not be read: Seeders is 0 and Categories empty, not known.
	NoSeeders  bool
	NoCategory bool
	Published  time.Time
	Categories []int // Torznab categories (2000 movies, 5000 TV...), tracker-specific ones included
	// Details is the page of the release on the indexer (details and the
	// comments of its users), for a link of the pages: http or https only
	// (DetailsURL), "" when there is none.
	Details string
	// Twin is, for a release of Prowlarr merged with the same one of an
	// integrated indexer (INDEXERS=both), that one, with its sealed links: the
	// hash is read from it (HashSource). nil for every other release. Only in
	// memory, from a merge to the check of the copies: never saved, logged or
	// shown, and Download does not use it.
	Twin *Release
	// Others are the releases of the same torrent (ID) with another title that
	// a merge left out for this one, one for each title, the most seeders
	// first: the choice may take one of them when it refuses this title
	// (Names, message 500). Each has its own counts. Only in memory, as Twin.
	Others []Release
}

// Names are the release under each of its titles: itself, then the ones a
// merge left out (Others), all with the most seeders and leechers of the
// group: it is one swarm.
func (r Release) Names() []Release {
	out := append([]Release{r}, r.Others...)
	out[0].Others = nil
	seeders, leechers, unknown := 0, (*int)(nil), true
	for _, o := range out {
		seeders, unknown = max(seeders, o.Seeders), unknown && o.NoSeeders
		if o.Leechers != nil && (leechers == nil || *leechers < *o.Leechers) {
			leechers = o.Leechers
		}
	}
	for i := range out {
		out[i].Seeders, out[i].Leechers, out[i].NoSeeders = seeders, leechers, unknown
	}
	return out
}

// DetailsURL is the page of a release on its indexer: the comments of
// Torznab, else the GUID when it is an address (Alfa, LagoTorrents and
// MagnetoDue give their page there; The Pirate Bay a magnet), else "".
// Only an absolute http or https address with a host: the value comes from
// outside and goes in a link.
func DetailsURL(comments, guid string) string {
	for _, v := range []string{comments, guid} {
		v = strings.TrimSpace(v)
		u, err := url.Parse(v)
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil && !hasKey(u) {
			return v
		}
	}
	return ""
}

// ID returns a stable identity for the release: its info hash when known,
// otherwise its GUID.
func (r Release) ID() string {
	switch {
	case r.InfoHash != "":
		return r.InfoHash
	case r.GUID != "":
		return "guid:" + r.GUID
	}
	return "title:" + r.Indexer + "/" + r.Title
}

// Indexers returns every indexer that has the release, the kept copy's first.
func (r Release) Indexers() []string { return append([]string{r.Indexer}, r.AlsoOn...) }

func (r Release) String() string {
	return fmt.Sprintf("%s [%s, %d seeders, %d bytes]", r.Title, r.Indexer, r.Seeders, r.Size)
}

// LogValue implements slog.LogValuer without the download links.
func (r Release) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("title", r.Title),
		slog.String("indexer", r.Indexer),
		slog.String("id", r.ID()),
		slog.Int("seeders", r.Seeders),
		slog.Int64("size", r.Size),
	)
}

// Prefer says which link of a release Download tries first (GRAB_PREFER).
// The other is the fallback; a release with one link only uses that one.
type Prefer string

const (
	PreferMagnet  Prefer = "magnet"
	PreferTorrent Prefer = "torrent"
)

// Payload is what to hand to the torrent client: a .torrent file, or a
// magnet link when the file could not be fetched.
type Payload struct {
	Torrent    []byte
	Magnet     string
	TorrentErr error // why the .torrent was not used, when Magnet is set
}

// QueryStatus tells how one search went.
type QueryStatus struct {
	Params  string // the search sent, without credentials, e.g. `t=search q="heat 1995"`
	Items   int    // items in the answer
	Elapsed time.Duration
	Err     error
}

// DropReason tells why an item never became a candidate.
type DropReason int

const (
	DropInvalid   DropReason = iota + 1 // no title, or no .torrent or magnet link
	DropDuplicate                       // same release (info hash or GUID) kept from another answer
)

// Dropped is an item left out before ranking.
type Dropped struct {
	Title  string
	Reason DropReason
	KeptBy string // DropDuplicate: the release kept instead, "title [indexer]"
}

// Status tells how a search went on one indexer.
type Status struct {
	Indexer  string
	Planned  int // searches planned
	Done     int // searches that answered
	Queries  []QueryStatus
	Items    int // items received
	Releases int // valid items
	Distinct int // distinct valid releases (the same one may come from several searches)
	Dropped  []Dropped
	Elapsed  time.Duration

	// Disabled is set when Prowlarr refused to query the indexer because it
	// disabled it after recent failures; the search skipped it from then on.
	Disabled string

	// Timeout is the limit that was hit when the indexer timed out: the
	// request timeout, or the search timeout when SearchTimedOut is set.
	Timeout        time.Duration
	SearchTimedOut bool
	Errors         []error // other failures; the other searches still ran

	// Attrs counts, for each torznab:attr name (lower case) in the answers,
	// the items that have it, summed over the searches on the indexer.
	Attrs map[string]int

	// OnlyByID is how many distinct releases (Release.ID) only the search by
	// ID of an integrated indexer brought: none of its texts did. nil when no
	// search by ID answered.
	OnlyByID *int
}

// TimeoutText says how a search went out of time ("" when it did not): with
// nothing in hand, or with the releases read before.
func (s Status) TimeoutText() string {
	switch {
	case s.Timeout <= 0:
		return ""
	case s.Releases > 0:
		return fmt.Sprintf("tempo scaduto dopo %s: tenute le release già lette (%d)", s.Timeout, s.Releases)
	}
	return fmt.Sprintf("nessuna risposta entro %s", s.Timeout)
}

// OK reports whether every planned search answered.
func (s Status) OK() bool { return s.Timeout == 0 && len(s.Errors) == 0 && s.Disabled == "" }

// Indexer is a source of releases.
type Indexer interface {
	Name() string
	// Search runs q and reports how it went on each underlying indexer. The
	// error is only for failures that prevent any search.
	Search(ctx context.Context, q Query) ([]Release, []Status, error)
	// Download gets what to send for r: its magnet link or its .torrent, in
	// the order of the configured preference, falling back to the other.
	Download(ctx context.Context, r Release) (Payload, error)
}

// Each is implemented by indexers that can hand over the result of each
// underlying indexer as soon as it is done, before the whole search ends. The
// calls of each are serialised, each gets the releases of that indexer alone
// (not deduplicated against the others) and its Status; the return value is
// the one of Indexer.Search. Indexer is not changed: use a type assertion.
type Each interface {
	SearchEach(ctx context.Context, q Query, each func(rs []Release, st Status)) ([]Release, []Status, error)
}

type askedKey struct{}

// WithAsked is ctx for a SearchEach that is to tell how many indexers it asks,
// as soon as it knows and before any call of each; f nil: it tells nobody.
func WithAsked(ctx context.Context, f func(n int)) context.Context {
	return context.WithValue(ctx, askedKey{}, f)
}

// TellAsked says that the search of ctx asks n indexers, to who wants to know
// (WithAsked). An Each that cannot say it never calls it.
func TellAsked(ctx context.Context, n int) {
	if f, _ := ctx.Value(askedKey{}).(func(n int)); f != nil {
		f(n)
	}
}

// AttrsLine renders Status.Attrs for a log line, sorted by name:
// "grabs:100,infohash:97". It is empty for an empty map.
func AttrsLine(attrs map[string]int) string {
	parts := make([]string, 0, len(attrs))
	for _, k := range slices.Sorted(maps.Keys(attrs)) {
		parts = append(parts, k+":"+strconv.Itoa(attrs[k]))
	}
	return strings.Join(parts, ",")
}

// Dedup merges releases with the same ID, keeping the one with the most
// seeders, in order of first appearance. The kept release lists the other
// indexers that have it in AlsoOn, and the ones left out with another title
// in Others.
func Dedup(rs []Release) []Release {
	kept, _ := dedup(rs)
	return kept
}

// filled is r with what it does not know and o, the same torrent, does: the
// size, and the seeders and the category that could not be read.
func filled(r, o Release) Release {
	if r.Size <= 0 {
		r.Size = o.Size
	}
	if r.NoSeeders && !o.NoSeeders {
		r.Seeders, r.NoSeeders = max(r.Seeders, o.Seeders), false
	}
	if r.NoCategory && !o.NoCategory {
		r.Categories, r.NoCategory = o.Categories, false
	}
	return r
}

type duplicate struct {
	lost, kept Release
}

// dedup is Dedup that also returns the releases it dropped.
func dedup(rs []Release) ([]Release, []duplicate) {
	best := map[string]int{} // ID -> index in rs of the release kept
	var order []string
	for i, r := range rs {
		id := r.ID()
		j, ok := best[id]
		if !ok {
			best[id] = i
			order = append(order, id)
		} else if r.Seeders > rs[j].Seeders {
			best[id] = i
		}
	}
	also := map[string][]string{}
	for _, r := range rs {
		id := r.ID()
		if keeper := rs[best[id]].Indexer; r.Indexer != keeper && !slices.Contains(also[id], r.Indexer) {
			also[id] = append(also[id], r.Indexer)
		}
	}
	kept := make([]Release, 0, len(order))
	for _, id := range order {
		r := rs[best[id]]
		for _, o := range rs {
			if o.ID() == id {
				r = filled(r, o)
			}
		}
		r.AlsoOn = also[id]
		r.Others = nil
		kept = append(kept, r)
	}
	otherTitles(kept, rs)
	var dups []duplicate
	for i, r := range rs {
		if j := best[r.ID()]; j != i {
			dups = append(dups, duplicate{lost: r, kept: rs[j]})
		}
	}
	return kept, dups
}

// otherTitles sets the Others of the releases kept by a merge of rs: for
// each other title of the group, those of the Others already there included,
// the one with the most seeders, completed as a kept release is (completed).
func otherTitles(kept, rs []Release) {
	groups := map[string][]Release{}
	for _, r := range rs {
		groups[r.ID()] = append(append(groups[r.ID()], r), r.Others...)
	}
	for i, k := range kept {
		group := groups[k.ID()]
		var others []Release
		for _, m := range group {
			if m.Title == k.Title {
				continue
			}
			j := slices.IndexFunc(others, func(o Release) bool { return o.Title == m.Title })
			if j < 0 {
				others = append(others, m)
			} else if m.Seeders > others[j].Seeders {
				others[j] = m
			}
		}
		slices.SortStableFunc(others, func(a, b Release) int { return cmp.Compare(b.Seeders, a.Seeders) })
		for j := range others {
			others[j] = completed(others[j], group)
			others[j].Others = nil
		}
		kept[i].Others = others
	}
}

// isTorrentFile reports whether b looks like a bencoded .torrent file.
func isTorrentFile(b []byte) bool {
	return len(b) > 0 && b[0] == 'd' && strings.Contains(string(b), "4:info")
}
