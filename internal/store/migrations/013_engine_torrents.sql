-- The torrents of the embedded engine (DOWNLOADER=embedded), kept here and
-- not only in the engine's state folder: the role of each (managed by the
-- requests, added by hand, or retiring: its request deleted, seeding until
-- the minimum ratio), its metainfo, and what the engine cannot learn again
-- (the bytes moved in the runs before, the pause asked for, when it was first
-- complete). hash is the hash the engine lists it under: v1, or v2 cut to 40.
-- metainfo is the .torrent, NULL for a magnet whose metadata have not come.
-- trackers is a JSON array of tiers, by name as given. Times in Unix seconds,
-- 0 for none.
CREATE TABLE engine_torrents (
    hash         TEXT    PRIMARY KEY,
    v1           TEXT    NOT NULL DEFAULT '',
    v2           TEXT    NOT NULL DEFAULT '',
    role         TEXT    NOT NULL CHECK (role IN ('managed', 'manual', 'retiring')),
    metainfo     BLOB,
    magnet       TEXT    NOT NULL DEFAULT '',
    content_path TEXT    NOT NULL DEFAULT '',
    trackers     TEXT    NOT NULL DEFAULT '[]',
    added_at     INTEGER NOT NULL,
    complete_at  INTEGER NOT NULL DEFAULT 0,
    uploaded     INTEGER NOT NULL DEFAULT 0,
    downloaded   INTEGER NOT NULL DEFAULT 0,
    paused       INTEGER NOT NULL DEFAULT 0,
    ignore_max   INTEGER NOT NULL DEFAULT 0
);
