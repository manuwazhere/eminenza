-- What TMDB says about a request, kept so the scheduler works from the
-- database and keeps working when TMDB is off.
--   tmdb_status     'Returning Series', 'Ended', 'Canceled'...; empty for movies
--   release_date    the movie's release date, a show's first air date; 0 = unknown
--   meta_checked_at when the metadata was last read in full; 0 = never
--   completed_at    an ended show with every season sent; 0 = not completed
ALTER TABLE requests ADD COLUMN tmdb_status     TEXT    NOT NULL DEFAULT '';
ALTER TABLE requests ADD COLUMN release_date    INTEGER NOT NULL DEFAULT 0;
ALTER TABLE requests ADD COLUMN meta_checked_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE requests ADD COLUMN completed_at    INTEGER NOT NULL DEFAULT 0;

-- A season of a show asked for, rewritten with its episodes in one
-- transaction each time it is read from TMDB.
CREATE TABLE seasons (
    request_id   INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    season       INTEGER NOT NULL,
    air_date     INTEGER NOT NULL DEFAULT 0, -- 0 = unknown
    refreshed_at INTEGER NOT NULL,
    PRIMARY KEY (request_id, season)
);

CREATE TABLE episodes (
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    season     INTEGER NOT NULL,
    episode    INTEGER NOT NULL,
    air_date   INTEGER NOT NULL DEFAULT 0, -- 0 = unknown or not scheduled
    runtime    INTEGER NOT NULL DEFAULT 0, -- minutes, 0 = unknown
    PRIMARY KEY (request_id, season, episode)
);
