-- The list of titles the person wants to keep an eye on, before (or without)
-- requesting them. One list for the whole app: there are no users. The title,
-- year and poster are kept so that the list shows without asking TMDB.
CREATE TABLE watchlist (
    kind        TEXT    NOT NULL CHECK (kind IN ('movie', 'tv')),
    tmdb_id     INTEGER NOT NULL,
    title       TEXT    NOT NULL,
    year        INTEGER NOT NULL DEFAULT 0,
    poster_path TEXT    NOT NULL DEFAULT '',
    added_at    INTEGER NOT NULL,
    PRIMARY KEY (kind, tmdb_id)
);
CREATE INDEX watchlist_added ON watchlist (added_at DESC);
