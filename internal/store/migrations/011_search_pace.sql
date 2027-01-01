-- The pace of the searches on the indexers (SEARCH_PAUSE), one for the whole
-- app and shared by its processes (the server, the command line): next_at is
-- the earliest time, in Unix milliseconds, at which the next search may start.
CREATE TABLE search_pace (
    id      INTEGER PRIMARY KEY CHECK (id = 1),
    next_at INTEGER NOT NULL
);
