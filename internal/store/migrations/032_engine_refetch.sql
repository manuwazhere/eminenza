-- engine_torrents.refetch: 1 for a complete torrent whose data the person
-- asked again («Scarica di nuovo») and that is not complete yet. At a start a
-- complete torrent with a file missing stays stopped and downloads nothing
-- (message 510, 4); one with this mark goes on. complete_at keeps the first
-- time it was complete. The rows of before: 0.
ALTER TABLE engine_torrents ADD COLUMN refetch INTEGER NOT NULL DEFAULT 0;
