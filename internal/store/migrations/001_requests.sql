-- A request is a movie or a show somebody asked for.
CREATE TABLE requests (
    id                INTEGER PRIMARY KEY,
    kind              TEXT    NOT NULL CHECK (kind IN ('movie', 'tv')),
    tmdb_id           INTEGER NOT NULL,
    title             TEXT    NOT NULL,
    original_title    TEXT    NOT NULL DEFAULT '',
    original_language TEXT    NOT NULL DEFAULT '',
    year              INTEGER NOT NULL DEFAULT 0,
    imdb_id           TEXT    NOT NULL DEFAULT '',
    tvdb_id           INTEGER NOT NULL DEFAULT 0,
    runtime           INTEGER NOT NULL DEFAULT 0, -- minutes: the movie, or a typical episode
    poster_path       TEXT    NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    UNIQUE (kind, tmdb_id)
);

-- What is wanted and where it stands: a movie is (0, 0); a season (n, 0);
-- an episode (n, e), added when a season is downloaded episode by episode.
CREATE TABLE request_items (
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    season     INTEGER NOT NULL,
    episode    INTEGER NOT NULL,
    state      TEXT    NOT NULL,
    note       TEXT    NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (request_id, season, episode)
);

-- The releases the last search found for an item, best first. Releases
-- left out by the filters are kept with the reason.
CREATE TABLE found_releases (
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    season     INTEGER NOT NULL,
    episode    INTEGER NOT NULL,
    release_id TEXT    NOT NULL,
    position   INTEGER NOT NULL,
    status     TEXT    NOT NULL CHECK (status IN ('accepted', 'rejected', 'filtered')),
    reason     TEXT    NOT NULL DEFAULT '', -- why rejected or filtered
    note       TEXT    NOT NULL DEFAULT '',
    title      TEXT    NOT NULL,
    indexers   TEXT    NOT NULL DEFAULT '',
    size       INTEGER NOT NULL DEFAULT 0,
    seeders    INTEGER NOT NULL DEFAULT 0,
    score      INTEGER NOT NULL DEFAULT 0,
    quality    TEXT    NOT NULL DEFAULT '',
    codec      TEXT    NOT NULL DEFAULT '',
    over_limit INTEGER NOT NULL DEFAULT 0,
    found_at   INTEGER NOT NULL,
    PRIMARY KEY (request_id, season, episode, release_id)
);

-- Releases that must never be tried again for a request.
CREATE TABLE discarded_releases (
    request_id   INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    release_id   TEXT    NOT NULL,
    title        TEXT    NOT NULL DEFAULT '',
    reason       TEXT    NOT NULL,
    discarded_at INTEGER NOT NULL,
    PRIMARY KEY (request_id, release_id)
);

-- Torrents sent to qBittorrent. A season pack is (n, 0).
CREATE TABLE grabs (
    id         INTEGER PRIMARY KEY,
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    season     INTEGER NOT NULL,
    episode    INTEGER NOT NULL,
    release_id TEXT    NOT NULL,
    info_hash  TEXT    NOT NULL,
    title      TEXT    NOT NULL,
    indexer    TEXT    NOT NULL DEFAULT '',
    size       INTEGER NOT NULL DEFAULT 0,
    score      INTEGER NOT NULL DEFAULT 0,
    quality    TEXT    NOT NULL DEFAULT '',
    method     TEXT    NOT NULL, -- torrent, magnet or existing
    sent_at    INTEGER NOT NULL,
    UNIQUE (request_id, release_id)
);
CREATE INDEX grabs_by_request ON grabs (request_id, season, episode);
CREATE INDEX grabs_by_hash ON grabs (info_hash);
