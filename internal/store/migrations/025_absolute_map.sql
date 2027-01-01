-- A pack of several seasons has one grab per season with the same torrent
-- (and the same release), so the uniqueness of a grab becomes per season:
-- the same release twice in the same season is still the same sending,
-- resumed. SQLite cannot change a UNIQUE in place, so the table is rebuilt
-- with its ids and every column; no table refers to grabs.
CREATE TABLE grabs_new (
    id              INTEGER PRIMARY KEY,
    request_id      INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    season          INTEGER NOT NULL,
    episode         INTEGER NOT NULL,
    release_id      TEXT    NOT NULL,
    info_hash       TEXT    NOT NULL,
    title           TEXT    NOT NULL,
    indexer         TEXT    NOT NULL DEFAULT '',
    size            INTEGER NOT NULL DEFAULT 0,
    score           INTEGER NOT NULL DEFAULT 0,
    quality         TEXT    NOT NULL DEFAULT '',
    method          TEXT    NOT NULL, -- torrent, magnet or existing
    sent_at         INTEGER NOT NULL,
    state           TEXT    NOT NULL DEFAULT 'downloading',
    progress        REAL    NOT NULL DEFAULT 0,
    progress_at     INTEGER NOT NULL DEFAULT 0,
    checked_at      INTEGER NOT NULL DEFAULT 0,
    note            TEXT    NOT NULL DEFAULT '',
    extra_hashes    TEXT    NOT NULL DEFAULT '',
    remove_pending  INTEGER NOT NULL DEFAULT 0,
    no_alt_searches INTEGER NOT NULL DEFAULT 0,
    UNIQUE (request_id, season, release_id)
);

INSERT INTO grabs_new (id, request_id, season, episode, release_id, info_hash, title, indexer, size, score, quality, method, sent_at,
    state, progress, progress_at, checked_at, note, extra_hashes, remove_pending, no_alt_searches)
SELECT id, request_id, season, episode, release_id, info_hash, title, indexer, size, score, quality, method, sent_at,
    state, progress, progress_at, checked_at, note, extra_hashes, remove_pending, no_alt_searches
FROM grabs;

DROP TABLE grabs;
ALTER TABLE grabs_new RENAME TO grabs;
CREATE INDEX grabs_by_request ON grabs (request_id, season, episode);
CREATE INDEX grabs_by_hash ON grabs (info_hash);
CREATE INDEX grabs_by_state ON grabs (state);

-- absolute_map: the CONFIRMED matching of the files of a pack in absolute
-- numbering (DuckTales 001 … 100) to the seasons and episodes of TMDB. One
-- row per file of the torrent: path is relative to the torrent, first and
-- last are the episodes the file holds in season (first = last for one
-- episode; a joined episode such as 051 = S01E51-E52 holds two). how says
-- who decided: auto (every row matched and one order only), confirmed (a
-- plan confirmed by hand). The import of each grab of the pack reads the
-- rows of its season, without asking TMDB.
CREATE TABLE absolute_map (
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    info_hash  TEXT    NOT NULL,
    path       TEXT    NOT NULL,
    season     INTEGER NOT NULL,
    first      INTEGER NOT NULL,
    last       INTEGER NOT NULL,
    how        TEXT    NOT NULL CHECK (how IN ('auto', 'confirmed')),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (request_id, info_hash, path),
    CHECK (first >= 1 AND last >= first)
);
CREATE INDEX absolute_map_by_season ON absolute_map (request_id, season);
