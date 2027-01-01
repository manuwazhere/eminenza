-- Enough to send a release found earlier without searching again: the kept
-- copy's indexer and links. Download links are saved without the API key.
ALTER TABLE found_releases ADD COLUMN indexer      TEXT NOT NULL DEFAULT '';
ALTER TABLE found_releases ADD COLUMN guid         TEXT NOT NULL DEFAULT '';
ALTER TABLE found_releases ADD COLUMN info_hash    TEXT NOT NULL DEFAULT '';
ALTER TABLE found_releases ADD COLUMN download_url TEXT NOT NULL DEFAULT '';
ALTER TABLE found_releases ADD COLUMN magnet_url   TEXT NOT NULL DEFAULT '';

-- Where each torrent stands in qBittorrent. progress_at is the last time we
-- saw its progress grow: a torrent is blocked when it has not grown for
-- STALL_HOURS.
ALTER TABLE grabs ADD COLUMN state       TEXT    NOT NULL DEFAULT 'downloading';
ALTER TABLE grabs ADD COLUMN progress    REAL    NOT NULL DEFAULT 0;
ALTER TABLE grabs ADD COLUMN progress_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE grabs ADD COLUMN checked_at  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE grabs ADD COLUMN note        TEXT    NOT NULL DEFAULT '';
UPDATE grabs SET progress_at = sent_at;
CREATE INDEX grabs_by_state ON grabs (state);

-- What the app did on its own, for the log of a request in the interface:
-- stalled downloads, releases discarded and the ones chosen instead.
CREATE TABLE events (
    id         INTEGER PRIMARY KEY,
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    grab_id    INTEGER NOT NULL DEFAULT 0,
    kind       TEXT    NOT NULL,
    message    TEXT    NOT NULL, -- in Italian
    at         INTEGER NOT NULL
);
CREATE INDEX events_by_request ON events (request_id, id);
