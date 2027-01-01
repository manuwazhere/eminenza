-- magnet ids: a GUID that is a magnet is never the id or the GUID of a release
-- (indexer.Clean, message 558): the trackers of the magnet can carry the key of
-- the user, and both are shown and saved in clear.
--
-- The id becomes what indexer.Release.ID gives after Clean: the info hash of the
-- row, else the one in the magnet (40 hexadecimal digits: base32 cannot be read
-- here), else "guid:" and the page, else "title:", the indexer, "/" and the
-- title. A row found without a hash takes the one of its magnet.
--
-- No row of a search and no grab goes: one whose new id another has already gets
-- its own number ("row:", "grab:"). A discarded release stays so by its hash; one
-- whose magnet has none is one that no release can be any more, and goes.
UPDATE found_releases SET details_url = '' WHERE lower(details_url) LIKE 'magnet:%';

UPDATE found_releases
SET info_hash = lower(substr(guid, instr(lower(guid), 'urn:btih:') + 9, 40))
WHERE info_hash = '' AND lower(guid) LIKE 'magnet:%' AND instr(lower(guid), 'urn:btih:') > 0
  AND length(substr(guid, instr(lower(guid), 'urn:btih:') + 9, 40)) = 40
  AND lower(substr(guid, instr(lower(guid), 'urn:btih:') + 9, 40)) NOT GLOB '*[^0-9a-f]*';

UPDATE found_releases SET guid = coalesce(details_url, '') WHERE lower(guid) LIKE 'magnet:%';

UPDATE OR IGNORE found_releases
SET release_id = CASE WHEN info_hash <> '' THEN info_hash
                      WHEN coalesce(details_url, '') <> '' THEN 'guid:' || details_url
                      ELSE 'title:' || indexer || '/' || title END
WHERE lower(release_id) LIKE 'guid:magnet:%';

UPDATE found_releases SET release_id = 'row:' || rowid WHERE lower(release_id) LIKE 'guid:magnet:%';

UPDATE OR IGNORE grabs
SET release_id = CASE WHEN info_hash <> '' THEN info_hash ELSE 'title:' || indexer || '/' || title END
WHERE lower(release_id) LIKE 'guid:magnet:%';

UPDATE grabs SET release_id = 'grab:' || id WHERE lower(release_id) LIKE 'guid:magnet:%';

UPDATE OR IGNORE discarded_releases
SET release_id = lower(substr(release_id, instr(lower(release_id), 'urn:btih:') + 9, 40))
WHERE lower(release_id) LIKE 'guid:magnet:%' AND instr(lower(release_id), 'urn:btih:') > 0
  AND length(substr(release_id, instr(lower(release_id), 'urn:btih:') + 9, 40)) = 40
  AND lower(substr(release_id, instr(lower(release_id), 'urn:btih:') + 9, 40)) NOT GLOB '*[^0-9a-f]*';

DELETE FROM discarded_releases WHERE lower(release_id) LIKE 'guid:magnet:%';
