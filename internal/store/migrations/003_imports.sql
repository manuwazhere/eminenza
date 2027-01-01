-- Files placed in the library, one row per file. Deleting from the library
-- removes exactly these files and nothing else.
CREATE TABLE imports (
    id         INTEGER PRIMARY KEY,
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    grab_id    INTEGER NOT NULL,
    season     INTEGER NOT NULL,
    episode    INTEGER NOT NULL, -- the first one when the file holds several
    source     TEXT    NOT NULL,
    dest       TEXT    NOT NULL UNIQUE,
    method     TEXT    NOT NULL, -- hardlink, copy or existing
    size       INTEGER NOT NULL DEFAULT 0,
    at         INTEGER NOT NULL
);
CREATE INDEX imports_by_request ON imports (request_id);
