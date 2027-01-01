-- The bytes the embedded engine received (useful data) and sent, of all
-- time: those of the torrents kept, saved with them, and those of the
-- torrents removed. One row. The engine adds to it the new part of the
-- counters of each torrent in the transaction that saves the torrents, and
-- the part not saved of a torrent removed in the transaction that deletes
-- its row: a restart does not take it to zero, a removal never lowers it.
-- It starts with the counters of the torrents kept now; those removed
-- before are not known.
CREATE TABLE engine_totals (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    downloaded INTEGER NOT NULL,
    uploaded   INTEGER NOT NULL
);
INSERT INTO engine_totals (id, downloaded, uploaded)
    SELECT 1, COALESCE(SUM(downloaded), 0), COALESCE(SUM(uploaded), 0) FROM engine_torrents;
