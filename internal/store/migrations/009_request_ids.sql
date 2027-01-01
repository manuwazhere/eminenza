-- foreign_keys=off
-- The ids of requests are never reused: a link to a request that was deleted
-- must not open another one. SQLite only allows AUTOINCREMENT when a table
-- is created, so the table is rebuilt (the procedure from the SQLite
-- documentation, which needs foreign keys off while the old table is dropped,
-- otherwise the cascades would empty every table that refers to it).
CREATE TABLE requests_new (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    kind              TEXT    NOT NULL CHECK (kind IN ('movie', 'tv')),
    tmdb_id           INTEGER NOT NULL,
    title             TEXT    NOT NULL,
    original_title    TEXT    NOT NULL DEFAULT '',
    original_language TEXT    NOT NULL DEFAULT '',
    year              INTEGER NOT NULL DEFAULT 0,
    imdb_id           TEXT    NOT NULL DEFAULT '',
    tvdb_id           INTEGER NOT NULL DEFAULT 0,
    runtime           INTEGER NOT NULL DEFAULT 0,
    poster_path       TEXT    NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    followed          INTEGER NOT NULL DEFAULT 0,
    all_seasons       INTEGER NOT NULL DEFAULT 0,
    tmdb_status       TEXT    NOT NULL DEFAULT '',
    release_date      INTEGER NOT NULL DEFAULT 0,
    meta_checked_at   INTEGER NOT NULL DEFAULT 0,
    completed_at      INTEGER NOT NULL DEFAULT 0,
    UNIQUE (kind, tmdb_id)
);

INSERT INTO requests_new (id, kind, tmdb_id, title, original_title, original_language, year, imdb_id, tvdb_id, runtime, poster_path,
                          created_at, updated_at, followed, all_seasons, tmdb_status, release_date, meta_checked_at, completed_at)
SELECT id, kind, tmdb_id, title, original_title, original_language, year, imdb_id, tvdb_id, runtime, poster_path,
       created_at, updated_at, followed, all_seasons, tmdb_status, release_date, meta_checked_at, completed_at
FROM requests;

DROP TABLE requests;
ALTER TABLE requests_new RENAME TO requests;
