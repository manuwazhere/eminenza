package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Found statuses.
const (
	FoundAccepted = "accepted" // can be downloaded
	FoundRejected = "rejected" // ranked and refused: score, quality, seeders...
	FoundFiltered = "filtered" // not the title asked for, or a partial pack
)

// FoundRelease is a release the search found for an item.
type FoundRelease struct {
	RequestID int64
	Season    int
	Episode   int
	ReleaseID string // indexer.Release.ID()
	Status    string
	Reason    string // why it was rejected or filtered, in Italian
	Note      string
	Title     string
	Indexers  string // comma-separated
	Size      int64
	Seeders   int  // 0 when not known
	NoSeeders bool // the seeders could not be read; -1 in the table
	// Leechers is nil when the indexer did not give them, and for the rows
	// saved before schema 29 (NULL in the column).
	Leechers  *int
	Score     int
	Quality   string
	Codec     string
	OverLimit bool
	FoundAt   time.Time

	// ReasonCode is Reason as a stable English word: scoring's RejectCode
	// for a rejected release, search.Code for a filtered one; "" for an
	// accepted one and for most rows saved before schema 26.
	ReasonCode string

	// Enough to send the release later without a new search.
	Indexer     string // the kept copy's
	GUID        string
	InfoHash    string
	DownloadURL string // without the API key (indexer.StorableLink)
	MagnetURL   string

	// Details is the page of the release on its indexer, http or https
	// (indexer.DetailsURL); "" when there is none and for the rows saved
	// before schema 27 (NULL in the column).
	Details string
}

// ReplaceFound replaces the releases found for an item with rels, which are
// kept in the given order.
func (s *Store) ReplaceFound(ctx context.Context, requestID int64, season, episode int, rels []FoundRelease) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM found_releases WHERE request_id = ? AND season = ? AND episode = ?`, requestID, season, episode); err != nil {
			return fmt.Errorf("clear found releases: %w", err)
		}
		now := s.unix()
		for i, r := range rels {
			over := 0
			if r.OverLimit {
				over = 1
			}
			seeders := r.Seeders
			if r.NoSeeders {
				seeders = -1
			}
			// A release listed twice (the same one found under two names) keeps the first.
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO found_releases
				(request_id, season, episode, release_id, position, status, reason, reason_code, note, title, indexers, size, seeders, score, quality, codec, over_limit, found_at,
				 indexer, guid, info_hash, download_url, magnet_url, details_url, leechers)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				requestID, season, episode, r.ReleaseID, i, r.Status, r.Reason, r.ReasonCode, r.Note, r.Title, r.Indexers, r.Size, seeders, r.Score, r.Quality, r.Codec, over, now,
				r.Indexer, r.GUID, r.InfoHash, r.DownloadURL, r.MagnetURL, r.Details, r.Leechers); err != nil {
				return fmt.Errorf("insert found release: %w", err)
			}
		}
		return nil
	})
}

// SetFoundHash gives the info hash read for a release of the saved search of
// an item, found at foundAt, that has none: its release ID stays. It reports
// false, and writes nothing, when that search is no longer the saved one, or
// the release has a hash.
func (s *Store) SetFoundHash(ctx context.Context, requestID int64, season, episode int, releaseID string, foundAt time.Time, hash string) (bool, error) {
	res, err := s.q().ExecContext(ctx, `UPDATE found_releases SET info_hash = ?
		WHERE request_id = ? AND season = ? AND episode = ? AND release_id = ? AND found_at = ? AND info_hash = ''`,
		hash, requestID, season, episode, releaseID, foundAt.Unix())
	if err != nil {
		return false, fmt.Errorf("save the hash of a found release: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("save the hash of a found release: %w", err)
	}
	return n > 0, nil
}

// Found returns the releases found for an item, best first.
func (s *Store) Found(ctx context.Context, requestID int64, season, episode int) ([]FoundRelease, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT release_id, status, reason, reason_code, note, title, indexers, size, seeders, score, quality, codec, over_limit, found_at,
		indexer, guid, info_hash, download_url, magnet_url, details_url, leechers
		FROM found_releases WHERE request_id = ? AND season = ? AND episode = ? ORDER BY position`, requestID, season, episode)
	if err != nil {
		return nil, fmt.Errorf("list found releases: %w", err)
	}
	defer rows.Close()
	var out []FoundRelease
	for rows.Next() {
		r := FoundRelease{RequestID: requestID, Season: season, Episode: episode}
		var over int
		var at int64
		var details sql.NullString
		var leechers sql.NullInt64
		if err := rows.Scan(&r.ReleaseID, &r.Status, &r.Reason, &r.ReasonCode, &r.Note, &r.Title, &r.Indexers, &r.Size, &r.Seeders, &r.Score, &r.Quality, &r.Codec, &over, &at,
			&r.Indexer, &r.GUID, &r.InfoHash, &r.DownloadURL, &r.MagnetURL, &details, &leechers); err != nil {
			return nil, fmt.Errorf("list found releases: %w", err)
		}
		r.OverLimit, r.FoundAt, r.Details = over != 0, fromUnix(at), details.String
		if leechers.Valid {
			n := int(leechers.Int64)
			r.Leechers = &n
		}
		if r.Seeders < 0 {
			r.Seeders, r.NoSeeders = 0, true
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Discard records that a release must never be tried again for a request.
// Discarding it twice keeps the first reason.
func (s *Store) Discard(ctx context.Context, requestID int64, releaseID, title, reason string) error {
	_, err := s.q().ExecContext(ctx, `INSERT OR IGNORE INTO discarded_releases (request_id, release_id, title, reason, discarded_at) VALUES (?, ?, ?, ?, ?)`,
		requestID, releaseID, title, reason, s.unix())
	if err != nil {
		return fmt.Errorf("discard release: %w", err)
	}
	return nil
}

// Discarded returns the IDs of the releases discarded for a request.
func (s *Store) Discarded(ctx context.Context, requestID int64) (map[string]bool, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT release_id FROM discarded_releases WHERE request_id = ?`, requestID)
	if err != nil {
		return nil, fmt.Errorf("list discarded releases: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list discarded releases: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// DiscardedReasons returns why each release discarded for a request was
// discarded, by release ID: the reason given to Discard, in Italian.
func (s *Store) DiscardedReasons(ctx context.Context, requestID int64) (map[string]string, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT release_id, reason FROM discarded_releases WHERE request_id = ?`, requestID)
	if err != nil {
		return nil, fmt.Errorf("list discarded releases: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, reason string
		if err := rows.Scan(&id, &reason); err != nil {
			return nil, fmt.Errorf("list discarded releases: %w", err)
		}
		out[id] = reason
	}
	return out, rows.Err()
}

// Grab is a torrent sent to qBittorrent.
type Grab struct {
	ID        int64
	RequestID int64
	Season    int
	Episode   int // 0 with a season: the whole season
	ReleaseID string
	InfoHash  string
	Title     string
	Indexer   string
	Size      int64
	Score     int
	Quality   string
	Method    string // "torrent", "magnet" or "existing" (already in qBittorrent)
	SentAt    time.Time

	// Where the torrent stands, updated by the download monitor.
	State      GrabState
	Progress   float64   // 0 to 1
	ProgressAt time.Time // last time the progress was seen growing (SentAt at first)
	CheckedAt  time.Time // last check; zero before the first
	Note       string    // in Italian

	// ExtraHashes are the other hashes the torrent is known by (the v2 hash
	// of a hybrid torrent, the v2 hash cut to 40 digits...), lower case.
	ExtraHashes []string

	// RemovePending: replaced by an adoption, its torrent still to go (the
	// removal was cut halfway). Read only: SetRemovePending changes it,
	// UpdateGrab never does.
	RemovePending bool

	// NoAltSearches counts the searches for the item of a blocked grab (or
	// of a season pack whose torrent is gone) that found no alternative
	// (D42); it goes back to 0 when the torrent moves again. Read only:
	// SetNoAltSearches changes it, UpdateGrab never does. It is only a
	// count: nothing reads it as a state.
	NoAltSearches int

	// Gives are the episodes of its season that the files of the torrent have,
	// in order, read before they are downloaded; none when they are not known
	// (see grabs.gives). Read only: SetGrabGives changes it, UpdateGrab never
	// does.
	Gives []int

	// Silent are the indexers that did not answer when it was chosen by the
	// program for a title marked 2160p: its item is searched again. SilentSince
	// is the send of the first download of the item so marked. Written when it is
	// sent, then only by SetGrabSilent.
	Silent      []string
	SilentSince time.Time
	// Untaken is what the last of those searches found and could not take, and
	// why, in Italian: it is tried again. Written only by SetGrabSilent.
	Untaken string

	// SetAside: its import is stopped for what its files are, and its episodes
	// are searched as if it were not there (EventImportSetAside after the last
	// EventImportError). Read only: no column has it.
	SetAside bool
}

// The kinds of event that say whether a failed import is set aside: the last
// of the two decides, so one that fails again, for another reason, is not.
const (
	EventImportError    = "import_error"
	EventImportSetAside = "import_set_aside"
)

// IDs lists every hash the torrent is known by, the primary one first.
func (g Grab) IDs() []string {
	return mergeIDs([]string{strings.ToLower(g.InfoHash)}, g.ExtraHashes)
}

// AddHashes records more hashes of the torrent; it reports whether any was new.
func (g *Grab) AddHashes(ids ...string) bool {
	known := g.IDs()
	merged := mergeIDs(known, ids)
	if len(merged) == len(known) {
		return false
	}
	g.ExtraHashes = nil
	for _, id := range merged {
		if !strings.EqualFold(id, g.InfoHash) {
			g.ExtraHashes = append(g.ExtraHashes, id)
		}
	}
	return true
}

func mergeIDs(a, b []string) []string {
	out := slices.Clone(a)
	for _, id := range b {
		id = strings.ToLower(strings.TrimSpace(id))
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// GrabState is where a torrent stands in qBittorrent.
type GrabState string

const (
	GrabDownloading  GrabState = "downloading"
	GrabStalled      GrabState = "stalled"   // blocked: no progress for STALL_HOURS and no alternative
	GrabCompleted    GrabState = "completed" // fully downloaded, not imported yet
	GrabImported     GrabState = "imported"
	GrabImportFailed GrabState = "import_failed" // see the note; retried on request
	GrabReplaced     GrabState = "replaced"      // blocked, removed and replaced by another release
	GrabMissing      GrabState = "missing"       // no longer in qBittorrent (removed by hand?)
	// GrabReserved is a grab recorded just before its torrent is sent to
	// qBittorrent, so that nothing else sends one for the same item. It
	// becomes downloading once sent; one left behind by a process that died
	// in between is settled by the monitor (see requests.settleReserved).
	GrabReserved GrabState = "reserved"
	// GrabHeld is a season pack that was blocked and found no alternative in
	// three searches (D42): its torrent stays in the downloader while the
	// episodes of the season are searched one by one. It covers the pack
	// target, not an episode, and is not a pack for Done or the table of the
	// seasons.
	GrabHeld GrabState = "held"
	// GrabPartial is a held pack that was worse than some episode and gave
	// only the episodes the library lacked (D42): for covering, Done and the
	// table of the seasons it is only the episodes of its imports, never a
	// pack, and it is not active (its torrent goes through dispose).
	GrabPartial GrabState = "partial"
)

// Active reports whether the monitor still has to follow the torrent: until
// it is imported.
func (s GrabState) Active() bool {
	return s == GrabDownloading || s == GrabStalled || s == GrabMissing || s == GrabCompleted || s == GrabHeld
}

// AddGrab records a grab. The same release twice for a request in the same
// season gives ErrDuplicate; in another season it is another grab (a pack of
// several seasons has one grab per season, migration 025).
func (s *Store) AddGrab(ctx context.Context, g Grab) (Grab, error) {
	now := s.unix()
	if g.State == "" {
		g.State = GrabDownloading
	}
	if err := s.forgetMap(ctx, g.RequestID, g.InfoHash); err != nil { // left by a replaced one whose torrent went
		return Grab{}, err
	}
	res, err := s.q().ExecContext(ctx, `INSERT INTO grabs (request_id, season, episode, release_id, info_hash, title, indexer, size, score, quality, method, sent_at, state, progress_at, extra_hashes, silent, silent_since)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (request_id, season, release_id) DO NOTHING`,
		g.RequestID, g.Season, g.Episode, g.ReleaseID, g.InfoHash, g.Title, g.Indexer, g.Size, g.Score, g.Quality, g.Method, now, g.State, now, strings.Join(g.ExtraHashes, " "), strings.Join(g.Silent, "\n"), silentUnix(g))
	if err != nil {
		return Grab{}, fmt.Errorf("add grab: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Grab{}, fmt.Errorf("add grab %s: %w", g.ReleaseID, ErrDuplicate)
	}
	g.ID, _ = res.LastInsertId()
	g.SentAt = fromUnix(s.unix())
	g.ProgressAt = g.SentAt
	return g, nil
}

// ResendGrab gives a grab replaced by hand (state replaced) a new life as the
// same release sent again (D40, «Usa questa» on a replaced release whose
// torrent is gone): the row keeps its id, its request and its release (the
// UNIQUE of the request and the season; a season already holding the release
// is refused by it), and takes the identity of the torrent just sent
// (hashes, title, size, method, indexer, score, quality, season, episode)
// with the state downloading, the progress at 0, the mark of the removal
// off and the first check not made yet (checked_at 0, so the first check of
// the monitor imports it if it is complete). It refuses, with ErrNotFound,
// a grab that is neither replaced nor of a failed import nor gone from the
// downloader (missing) any more; which of them may be is of the caller.
func (s *Store) ResendGrab(ctx context.Context, g Grab) (Grab, error) {
	now := s.unix()
	if err := s.forgetMap(ctx, g.RequestID, g.InfoHash); err != nil { // as AddGrab
		return Grab{}, err
	}
	res, err := s.q().ExecContext(ctx, `UPDATE grabs SET season = ?, episode = ?, info_hash = ?, extra_hashes = ?, title = ?, indexer = ?, size = ?, score = ?, quality = ?, method = ?,
		sent_at = ?, state = ?, progress = 0, progress_at = ?, checked_at = 0, note = '', remove_pending = 0, gives = '', silent = ?, silent_since = ?, untaken = ''
		WHERE id = ? AND request_id = ? AND release_id = ? AND state IN (?, ?, ?)`,
		g.Season, g.Episode, g.InfoHash, strings.Join(g.ExtraHashes, " "), g.Title, g.Indexer, g.Size, g.Score, g.Quality, g.Method,
		now, GrabDownloading, now, strings.Join(g.Silent, "\n"), silentUnix(g), g.ID, g.RequestID, g.ReleaseID, GrabReplaced, GrabImportFailed, GrabMissing)
	if err != nil {
		return Grab{}, fmt.Errorf("send grab %d again: %w", g.ID, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Grab{}, fmt.Errorf("send grab %d again: %w", g.ID, ErrNotFound)
	}
	g.State, g.Progress, g.Note, g.RemovePending, g.Gives = GrabDownloading, 0, "", false, nil
	g.SentAt = fromUnix(now)
	g.ProgressAt, g.CheckedAt = g.SentAt, time.Time{}
	return g, nil
}

// SetGrabState sets the state of a grab and nothing else.
func (s *Store) SetGrabState(ctx context.Context, id int64, state GrabState) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET state = ? WHERE id = ?`, state, id); err != nil {
		return fmt.Errorf("set state of grab %d: %w", id, err)
	}
	return nil
}

// SetGrabEpisode changes the item of a grab in its season: a pack recorded as
// the download of one episode becomes the one of the season (0). What its files
// have of it is read again.
func (s *Store) SetGrabEpisode(ctx context.Context, id int64, episode int) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET episode = ?, gives = '' WHERE id = ?`, episode, id); err != nil {
		return fmt.Errorf("set episode of grab %d: %w", id, err)
	}
	return nil
}

// SetGrabItem changes the episode a grab is a download of, in its season, with
// the title that says it. What its files have of it is read again.
func (s *Store) SetGrabItem(ctx context.Context, id int64, episode int, title string) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET episode = ?, title = ?, gives = '' WHERE id = ?`, episode, title, id); err != nil {
		return fmt.Errorf("set item of grab %d: %w", id, err)
	}
	return nil
}

// SetGrabMethod changes how a grab came to be: one of the program that a person
// chose again is theirs.
func (s *Store) SetGrabMethod(ctx context.Context, id int64, method string) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET method = ? WHERE id = ?`, method, id); err != nil {
		return fmt.Errorf("set method of grab %d: %w", id, err)
	}
	return nil
}

// SetRemovePending sets or clears the mark of a grab replaced by an
// adoption whose old torrent has still to go (see Grab.RemovePending).
func (s *Store) SetRemovePending(ctx context.Context, id int64, pending bool) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET remove_pending = ? WHERE id = ?`, pending, id); err != nil {
		return fmt.Errorf("set remove pending of grab %d: %w", id, err)
	}
	return nil
}

// RemovePendingGrabs returns the grabs whose old torrent has still to go,
// oldest first.
func (s *Store) RemovePendingGrabs(ctx context.Context) ([]Grab, error) {
	return s.queryGrabs(ctx, `remove_pending = 1`)
}

// ReservedGrabs returns the grabs recorded but not yet sent, oldest first.
func (s *Store) ReservedGrabs(ctx context.Context) ([]Grab, error) {
	return s.queryGrabs(ctx, `state = ?`, GrabReserved)
}

// DeleteGrab removes a grab recorded before its torrent was sent, when the
// send failed.
func (s *Store) DeleteGrab(ctx context.Context, id int64) error {
	return s.run(ctx, func(tx *Store) error {
		grabs, err := tx.queryGrabs(ctx, `id = ?`, id)
		if err != nil {
			return err
		}
		if _, err := tx.q().ExecContext(ctx, `DELETE FROM grabs WHERE id = ?`, id); err != nil {
			return fmt.Errorf("delete grab %d: %w", id, err)
		}
		for _, g := range grabs {
			if err := tx.forgetMap(ctx, g.RequestID, g.InfoHash); err != nil {
				return err
			}
		}
		return tx.DeleteReplacements(ctx, id)
	})
}

const grabColumns = `id, request_id, season, episode, release_id, info_hash, title, indexer, size, score, quality, method, sent_at, state, progress, progress_at, checked_at, note, extra_hashes, remove_pending, no_alt_searches, gives, silent, silent_since, untaken,
	state = '` + string(GrabImportFailed) + `' AND COALESCE((SELECT e.kind FROM events e WHERE e.request_id = grabs.request_id AND e.grab_id = grabs.id
		AND e.kind IN ('` + EventImportError + `', '` + EventImportSetAside + `') ORDER BY e.id DESC LIMIT 1), '') = '` + EventImportSetAside + `'`

func (s *Store) queryGrabs(ctx context.Context, where string, args ...any) ([]Grab, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT `+grabColumns+` FROM grabs WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list grabs: %w", err)
	}
	defer rows.Close()
	var out []Grab
	for rows.Next() {
		var g Grab
		var sent, progressAt, checked, silentSince int64
		var extra, gives, silent string
		if err := rows.Scan(&g.ID, &g.RequestID, &g.Season, &g.Episode, &g.ReleaseID, &g.InfoHash, &g.Title, &g.Indexer, &g.Size, &g.Score, &g.Quality, &g.Method, &sent,
			&g.State, &g.Progress, &progressAt, &checked, &g.Note, &extra, &g.RemovePending, &g.NoAltSearches, &gives, &silent, &silentSince, &g.Untaken, &g.SetAside); err != nil {
			return nil, fmt.Errorf("list grabs: %w", err)
		}
		g.Gives = parseGives(gives)
		g.Silent, g.SilentSince = splitNames(silent), optTime(silentSince)
		g.SentAt, g.ProgressAt = fromUnix(sent), fromUnix(progressAt)
		g.ExtraHashes = strings.Fields(extra)
		if checked != 0 {
			g.CheckedAt = fromUnix(checked)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// FailedGrabs returns the grabs of every request whose import failed.
func (s *Store) FailedGrabs(ctx context.Context) ([]Grab, error) {
	return s.queryGrabs(ctx, `state = ?`, GrabImportFailed)
}

// Grab returns the grab with the given id, or ErrNotFound.
func (s *Store) Grab(ctx context.Context, id int64) (Grab, error) {
	gs, err := s.queryGrabs(ctx, `id = ?`, id)
	if err != nil {
		return Grab{}, fmt.Errorf("get grab %d: %w", id, err)
	}
	if len(gs) == 0 {
		return Grab{}, fmt.Errorf("grab %d: %w", id, ErrNotFound)
	}
	return gs[0], nil
}

// Grabs returns the grabs of a request, oldest first.
func (s *Store) Grabs(ctx context.Context, requestID int64) ([]Grab, error) {
	return s.queryGrabs(ctx, `request_id = ?`, requestID)
}

// ActiveGrabs returns the grabs of every request the download monitor still
// follows (downloading, stalled, held, missing, or completed and not imported),
// oldest first.
func (s *Store) ActiveGrabs(ctx context.Context) ([]Grab, error) {
	return s.queryGrabs(ctx, `state IN (?, ?, ?, ?, ?)`, GrabDownloading, GrabStalled, GrabMissing, GrabCompleted, GrabHeld)
}

// LibraryGrabs returns the grabs of every request that stand for a file in
// the library: the imported ones, the partial ones, which gave some of their
// episodes only, and the replaced ones whose torrent is still to go (remove_pending) and that still have imports rows, which wait
// for the swap import of the grab that replaces them (D36); oldest first.
// The automatic replacement of D48 searches the items they hold.
func (s *Store) LibraryGrabs(ctx context.Context) ([]Grab, error) {
	return s.queryGrabs(ctx, `state IN (?, ?) OR (state = ? AND remove_pending = 1 AND EXISTS (SELECT 1 FROM imports WHERE imports.grab_id = grabs.id))`,
		GrabImported, GrabPartial, GrabReplaced)
}

// GrabsOfMethod returns the grabs of every request made with a method, in
// any state, oldest first: the ceilings of the automatic replacement of D48
// (one under way, two in 24 hours) are counted from those of the method
// upgrade, so they hold after a restart.
func (s *Store) GrabsOfMethod(ctx context.Context, method string) ([]Grab, error) {
	return s.queryGrabs(ctx, `method = ?`, method)
}

// GrabImportTimes returns, for each grab that has imports rows, when its
// last file was placed in the library.
func (s *Store) GrabImportTimes(ctx context.Context) (map[int64]time.Time, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT grab_id, MAX(at) FROM imports GROUP BY grab_id`)
	if err != nil {
		return nil, fmt.Errorf("import times of the grabs: %w", err)
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var id, at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("import times of the grabs: %w", err)
		}
		out[id] = fromUnix(at)
	}
	return out, rows.Err()
}

// SetNoAltSearches sets the count of searches without an alternative of a
// grab (see Grab.NoAltSearches).
func (s *Store) SetNoAltSearches(ctx context.Context, id int64, n int) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET no_alt_searches = ? WHERE id = ?`, n, id); err != nil {
		return fmt.Errorf("set no_alt_searches of grab %d: %w", id, err)
	}
	return nil
}

// SetGrabGives sets the episodes the files of a grab have (see Grab.Gives).
func (s *Store) SetGrabGives(ctx context.Context, id int64, eps []int) error {
	if _, err := s.q().ExecContext(ctx, `UPDATE grabs SET gives = ? WHERE id = ?`, givesText(eps), id); err != nil {
		return fmt.Errorf("set gives of grab %d: %w", id, err)
	}
	return nil
}

// givesText is "1-5,7" for the episodes 1 to 5 and 7.
func givesText(eps []int) string {
	eps = slices.Clone(eps)
	slices.Sort(eps)
	eps = slices.Compact(eps)
	var parts []string
	for i := 0; i < len(eps); {
		j := i
		for j+1 < len(eps) && eps[j+1] == eps[j]+1 {
			j++
		}
		part := strconv.Itoa(eps[i])
		if j > i {
			part += "-" + strconv.Itoa(eps[j])
		}
		parts = append(parts, part)
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// parseGives reads givesText; none, as when they are not known, for a text that
// is not one.
func parseGives(text string) []int {
	if text == "" {
		return nil
	}
	var out []int
	for _, part := range strings.Split(text, ",") {
		a, b, isRange := strings.Cut(part, "-")
		first, err := strconv.Atoi(a)
		last := first
		if err == nil && isRange {
			last, err = strconv.Atoi(b)
		}
		if err != nil || first <= 0 || last < first || last-first > 10000 {
			return nil
		}
		for e := first; e <= last; e++ {
			out = append(out, e)
		}
	}
	return out
}

// UpdateGrab saves the download state of a grab and marks it checked now.
func (s *Store) UpdateGrab(ctx context.Context, g Grab) error {
	_, err := s.q().ExecContext(ctx, `UPDATE grabs SET state = ?, progress = ?, progress_at = ?, note = ?, checked_at = ?, extra_hashes = ? WHERE id = ?`,
		g.State, g.Progress, g.ProgressAt.Unix(), g.Note, s.unix(), strings.Join(g.ExtraHashes, " "), g.ID)
	if err != nil {
		return fmt.Errorf("update grab %d: %w", g.ID, err)
	}
	return nil
}

// Event is something the app did on its own for a request.
type Event struct {
	RequestID int64
	GrabID    int64 // 0 when not about a torrent
	Kind      string
	Message   string // in Italian
	At        time.Time
}

// AddEvent records an event.
func (s *Store) AddEvent(ctx context.Context, e Event) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO events (request_id, grab_id, kind, message, at) VALUES (?, ?, ?, ?, ?)`,
		e.RequestID, e.GrabID, e.Kind, e.Message, s.unix())
	if err != nil {
		return fmt.Errorf("add event: %w", err)
	}
	return nil
}

// Events returns the events of a request, oldest first.
func (s *Store) Events(ctx context.Context, requestID int64) ([]Event, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT grab_id, kind, message, at FROM events WHERE request_id = ? ORDER BY id`, requestID)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e := Event{RequestID: requestID}
		var at int64
		if err := rows.Scan(&e.GrabID, &e.Kind, &e.Message, &at); err != nil {
			return nil, fmt.Errorf("list events: %w", err)
		}
		e.At = fromUnix(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// GrabHashes returns the request of every hash of the grabs (the info hash
// and the other hashes, lower case), the lowest request when several share
// it: one query for a whole list of torrents (the Download section).
func (s *Store) GrabHashes(ctx context.Context) (map[string]int64, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT request_id, info_hash, extra_hashes FROM grabs ORDER BY request_id`)
	if err != nil {
		return nil, fmt.Errorf("hashes of the grabs: %w", err)
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id int64
		var hash, extra string
		if err := rows.Scan(&id, &hash, &extra); err != nil {
			return nil, fmt.Errorf("hashes of the grabs: %w", err)
		}
		for _, h := range append([]string{hash}, strings.Fields(extra)...) {
			h = strings.ToLower(h)
			if _, ok := out[h]; !ok && h != "" {
				out[h] = id
			}
		}
	}
	return out, rows.Err()
}

// RequestsWithHashes returns the IDs of the requests with a grab that has any
// of the hashes (as its info hash or among its other hashes), lowest first.
// A hash of 64 digits (v2) also matches a grab known by its first 40.
func (s *Store) RequestsWithHashes(ctx context.Context, hashes ...string) ([]int64, error) {
	return s.requestsWith(ctx, "", hashes)
}

// RequestsHolding is RequestsWithHashes without the grabs that were replaced,
// which hold their torrent no more.
func (s *Store) RequestsHolding(ctx context.Context, hashes ...string) ([]int64, error) {
	return s.requestsWith(ctx, " AND state <> 'replaced'", hashes)
}

func (s *Store) requestsWith(ctx context.Context, and string, hashes []string) ([]int64, error) {
	var ids []string
	for _, h := range hashes {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		ids = append(ids, h)
		if len(h) == 64 {
			ids = append(ids, h[:40])
		}
	}
	var out []int64
	for _, h := range slices.Compact(slices.Sorted(slices.Values(ids))) {
		rows, err := s.q().QueryContext(ctx, `SELECT DISTINCT request_id FROM grabs WHERE (info_hash = ? COLLATE NOCASE OR (' ' || extra_hashes || ' ') LIKE ?)`+and+` ORDER BY request_id`,
			h, "% "+h+" %")
		if err != nil {
			return nil, fmt.Errorf("requests with hash %s: %w", h, err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("requests with hash %s: %w", h, err)
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	slices.Sort(out)
	return out, nil
}

// Import is a file placed in the library.
type Import struct {
	ID        int64
	RequestID int64
	GrabID    int64
	Season    int
	Episode   int
	Source    string
	Dest      string
	Method    string // "hardlink", "copy" or "existing"
	Size      int64
	At        time.Time
}

// AddImport records a file placed in the library. The same destination
// twice keeps the first row.
func (s *Store) AddImport(ctx context.Context, im Import) error {
	_, err := s.q().ExecContext(ctx, `INSERT OR IGNORE INTO imports (request_id, grab_id, season, episode, source, dest, method, size, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		im.RequestID, im.GrabID, im.Season, im.Episode, im.Source, im.Dest, im.Method, im.Size, s.unix())
	if err != nil {
		return fmt.Errorf("add import: %w", err)
	}
	return nil
}

// ForgetImport removes the row of a file that is not in the library any more.
func (s *Store) ForgetImport(ctx context.Context, id int64) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM imports WHERE id = ?`, id); err != nil {
		return fmt.Errorf("forget import %d: %w", id, err)
	}
	return nil
}

// Imports returns the files placed in the library for a request.
func (s *Store) Imports(ctx context.Context, requestID int64) ([]Import, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT id, grab_id, season, episode, source, dest, method, size, at FROM imports WHERE request_id = ? ORDER BY season, episode, id`, requestID)
	if err != nil {
		return nil, fmt.Errorf("list imports: %w", err)
	}
	defer rows.Close()
	var out []Import
	for rows.Next() {
		im := Import{RequestID: requestID}
		var at int64
		if err := rows.Scan(&im.ID, &im.GrabID, &im.Season, &im.Episode, &im.Source, &im.Dest, &im.Method, &im.Size, &at); err != nil {
			return nil, fmt.Errorf("list imports: %w", err)
		}
		im.At = fromUnix(at)
		out = append(out, im)
	}
	return out, rows.Err()
}

// LastImports returns, for each request that has imports, when the last file
// was placed in the library.
func (s *Store) LastImports(ctx context.Context) (map[int64]time.Time, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT request_id, MAX(at) FROM imports GROUP BY request_id`)
	if err != nil {
		return nil, fmt.Errorf("last imports: %w", err)
	}
	defer rows.Close()
	out := map[int64]time.Time{}
	for rows.Next() {
		var id, at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("last imports: %w", err)
		}
		out[id] = fromUnix(at)
	}
	return out, rows.Err()
}

// SentByIndexer counts, for each indexer name saved in the grabs, the
// torrents sent from it since the given time (message 466, the page
// Indexers): a torrent with several grabs (the seasons of a pack) counts
// once.
func (s *Store) SentByIndexer(ctx context.Context, since time.Time) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT indexer, count(DISTINCT info_hash) FROM grabs WHERE sent_at >= ? AND indexer != '' GROUP BY indexer`, since.Unix())
	if err != nil {
		return nil, fmt.Errorf("count the grabs by indexer: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, fmt.Errorf("count the grabs by indexer: %w", err)
		}
		out[name] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("count the grabs by indexer: %w", err)
	}
	return out, nil
}

// SealFoundLinks gives seal the download and magnet links of the releases
// found whose indexer and link mine says (the integrated indexers, message
// 488), and saves what it returns when it is another text. It returns how
// many rows changed. seal must leave a link already sealed as it is.
func (s *Store) SealFoundLinks(ctx context.Context, mine func(indexer, link string) bool, seal func(string) string) (int, error) {
	type row struct {
		id             int64
		dl, mg, d2, m2 string
	}
	var todo []row
	rows, err := s.q().QueryContext(ctx, `SELECT rowid, indexer, download_url, magnet_url FROM found_releases
		WHERE (download_url <> '' AND download_url NOT LIKE 'sealed:%') OR (magnet_url <> '' AND magnet_url NOT LIKE 'sealed:%')`)
	if err != nil {
		return 0, fmt.Errorf("links to seal: %w", err)
	}
	for rows.Next() {
		var r row
		var ix string
		if err := rows.Scan(&r.id, &ix, &r.dl, &r.mg); err != nil {
			rows.Close()
			return 0, fmt.Errorf("links to seal: %w", err)
		}
		r.d2, r.m2 = r.dl, r.mg
		if r.dl != "" && mine(ix, r.dl) {
			r.d2 = seal(r.dl)
		}
		if r.mg != "" && mine(ix, r.mg) {
			r.m2 = seal(r.mg)
		}
		if r.d2 != r.dl || r.m2 != r.mg {
			todo = append(todo, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("links to seal: %w", err)
	}
	if len(todo) == 0 {
		return 0, nil
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		for _, r := range todo {
			// Only a row still as it was read: a search may have replaced it.
			if _, err := tx.ExecContext(ctx, `UPDATE found_releases SET download_url = ?, magnet_url = ? WHERE rowid = ? AND download_url = ? AND magnet_url = ?`,
				r.d2, r.m2, r.id, r.dl, r.mg); err != nil {
				return fmt.Errorf("seal links: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(todo), nil
}
