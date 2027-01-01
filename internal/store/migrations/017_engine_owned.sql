-- engine_torrents.owned_at: when the embedded engine judged the files of a
-- torrent its own (none on the disk, or every piece on them matching by
-- hash) and before it asked for any piece; 0 for a torrent not judged yet
-- (being checked, in conflict with files of other contents, or a magnet
-- whose metadata have not come). Only a torrent with it is trusted at a
-- start; the others are judged again. The rows kept before this migration
-- with their metadata are taken as judged: the binaries that wrote them
-- had no judgement, every torrent owned the files at its paths. A magnet
-- without metadata was never judged: it is, when its metadata come.
ALTER TABLE engine_torrents ADD COLUMN owned_at INTEGER NOT NULL DEFAULT 0;
UPDATE engine_torrents SET owned_at = MAX(added_at, 1) WHERE metainfo IS NOT NULL;
