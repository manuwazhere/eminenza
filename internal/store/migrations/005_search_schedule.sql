-- When an episode, a season or a movie is searched for again by the
-- scheduler. A row is kept across restarts: air_at is the release date
-- (0 = unknown), anchor_at when the entry was created, followed or last
-- restarted by a search by hand; the intervals and the give-up limit count
-- from the later of air_at plus the delay and anchor_at.
CREATE TABLE search_schedule (
    request_id  INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    season      INTEGER NOT NULL,
    episode     INTEGER NOT NULL,
    air_at      INTEGER NOT NULL DEFAULT 0,
    anchor_at   INTEGER NOT NULL,
    last_at     INTEGER NOT NULL DEFAULT 0, -- last search, 0 = never
    next_at     INTEGER NOT NULL,
    attempts    INTEGER NOT NULL DEFAULT 0,
    state       TEXT    NOT NULL DEFAULT 'scheduled' CHECK (state IN ('scheduled', 'suspended')),
    last_result TEXT    NOT NULL DEFAULT '',
    last_note   TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (request_id, season, episode)
);
CREATE INDEX search_schedule_due ON search_schedule (state, next_at);
