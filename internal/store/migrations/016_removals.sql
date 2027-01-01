-- Removals that survive a crash.
-- engine_torrents.removing: the embedded engine marks the row before it
-- drops a torrent (1: without its files, 2: with them) and deletes the row
-- last; a row found marked at the start is a removal cut halfway, which the
-- engine completes (the files too, for 2) instead of adding the torrent
-- again.
-- grabs.remove_pending: set in the transaction that marks a grab replaced
-- by an adoption whose old torrent has still to go, cleared once it went
-- (or was left to seed to the minimum, or is gone, or is not ours); a grab
-- found with it set is a replacement cut halfway, which the monitor
-- completes with the default decision.
ALTER TABLE engine_torrents ADD COLUMN removing INTEGER NOT NULL DEFAULT 0 CHECK (removing IN (0, 1, 2));
ALTER TABLE grabs ADD COLUMN remove_pending INTEGER NOT NULL DEFAULT 0;
