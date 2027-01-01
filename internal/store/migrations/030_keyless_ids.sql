-- keyless ids: a GUID that is a download link or carries a key never is the
-- id or the GUID of a release (indexer.Clean, message 488). Through
-- Prowlarr the GUID of some sites is the link of the .torrent with the key
-- of the user in its path, and it was saved as the GUID and, as
-- "guid:<GUID>", as the id of the release in found_releases, grabs and
-- discarded_releases (the form values of the pages came from there).
--
-- The id becomes what indexer.Release.ID gives after Clean: the info hash
-- of the row, else "guid:" and its page (details_url), else "title:", the
-- indexer, "/" and the title. The GUID becomes the page ('' without). The
-- same new id goes to the grabs and the discarded rows of the request with
-- the old one, so a grab and its row of the search stay together (taken,
-- releaseOfGrab). A row whose new id is already the id of another row of
-- the same item (the same page from the integrated indexer) leaves its
-- indexer names to that row and goes. A grab or a discarded row with an old
-- id and no row of the search takes its info hash, else "title:".
--
-- The test of a GUID is the one of indexer.Clean written for SQLite: an
-- http address with a step of its path "download", "download.…" or "dl",
-- or with a parameter named as a key. A row whose new id is its id stays
-- out of the map: only its GUID changes.
--
-- Changed after it ran once, on the server (21 December, 20:09Z): it also
-- took a GUID equal to the download link, which for many definitions is
-- the page of the release (the engine reads the magnet there), and a row
-- whose new id was its own went with the others; 22 rows of the saved
-- searches of the integrated indexers were lost there, until the next
-- search of their items (message 489).

CREATE TEMP TABLE keyless_map (
    request_id INTEGER NOT NULL,
    old_id     TEXT    NOT NULL,
    new_id     TEXT    NOT NULL,
    PRIMARY KEY (request_id, old_id)
);

CREATE TEMP VIEW keyed_found AS
SELECT rowid AS rid, request_id, season, episode, release_id, info_hash, indexer, title, guid,
       CASE WHEN info_hash <> '' THEN info_hash
            WHEN coalesce(details_url, '') <> '' THEN 'guid:' || details_url
            ELSE 'title:' || indexer || '/' || title END AS new_id
FROM found_releases
WHERE (lower(guid) LIKE 'http://%' OR lower(guid) LIKE 'https://%')
  AND (lower(guid) LIKE '%/download/%' OR lower(guid) LIKE '%/download' OR lower(guid) LIKE '%/download.%'
       OR lower(guid) LIKE '%/dl/%' OR lower(guid) LIKE '%/dl'
       OR lower(guid) LIKE '%key=%' OR lower(guid) LIKE '%token=%' OR lower(guid) LIKE '%@%');

INSERT OR IGNORE INTO keyless_map (request_id, old_id, new_id)
SELECT request_id, release_id, min(new_id) FROM keyed_found
WHERE release_id = 'guid:' || guid AND new_id <> release_id
GROUP BY request_id, release_id;

-- The rows of the search: the GUID first (also for a row whose id was the
-- info hash), then the id.
UPDATE found_releases SET guid = coalesce(details_url, '')
WHERE rowid IN (SELECT rid FROM keyed_found WHERE release_id <> 'guid:' || guid);

UPDATE OR IGNORE found_releases
SET release_id = (SELECT m.new_id FROM keyless_map m WHERE m.request_id = found_releases.request_id AND m.old_id = found_releases.release_id),
    guid = coalesce(details_url, '')
WHERE EXISTS (SELECT 1 FROM keyless_map m WHERE m.request_id = found_releases.request_id AND m.old_id = found_releases.release_id);

-- Left: the rows whose new id another row of the item already has.
UPDATE found_releases AS f
SET indexers = f.indexers || ',' || (SELECT o.indexers FROM found_releases o, keyless_map m
                                      WHERE o.request_id = f.request_id AND o.season = f.season AND o.episode = f.episode
                                        AND m.request_id = o.request_id AND m.old_id = o.release_id AND m.new_id = f.release_id)
WHERE EXISTS (SELECT 1 FROM found_releases o, keyless_map m
              WHERE o.request_id = f.request_id AND o.season = f.season AND o.episode = f.episode
                AND m.request_id = o.request_id AND m.old_id = o.release_id AND m.new_id = f.release_id
                AND instr(',' || f.indexers || ',', ',' || o.indexers || ',') = 0);

DELETE FROM found_releases
WHERE EXISTS (SELECT 1 FROM keyless_map m WHERE m.request_id = found_releases.request_id AND m.old_id = found_releases.release_id);

-- Grabs and discarded rows with a row of the search.
UPDATE OR IGNORE grabs SET release_id = (SELECT m.new_id FROM keyless_map m WHERE m.request_id = grabs.request_id AND m.old_id = grabs.release_id)
WHERE EXISTS (SELECT 1 FROM keyless_map m WHERE m.request_id = grabs.request_id AND m.old_id = grabs.release_id);

UPDATE OR IGNORE discarded_releases SET release_id = (SELECT m.new_id FROM keyless_map m WHERE m.request_id = discarded_releases.request_id AND m.old_id = discarded_releases.release_id)
WHERE EXISTS (SELECT 1 FROM keyless_map m WHERE m.request_id = discarded_releases.request_id AND m.old_id = discarded_releases.release_id);

DELETE FROM discarded_releases
WHERE EXISTS (SELECT 1 FROM keyless_map m WHERE m.request_id = discarded_releases.request_id AND m.old_id = discarded_releases.release_id);

-- Without a row of the search: the same test on the id. A discarded row
-- with such an id goes: no release can have it any more (Clean). A grab
-- whose new id another grab of the season has already gets its own number.
UPDATE OR IGNORE grabs SET release_id = CASE WHEN info_hash <> '' THEN info_hash ELSE 'title:' || indexer || '/' || title END
WHERE (lower(release_id) LIKE 'guid:http://%' OR lower(release_id) LIKE 'guid:https://%')
  AND (lower(release_id) LIKE '%/download/%' OR lower(release_id) LIKE '%/download' OR lower(release_id) LIKE '%/download.%'
       OR lower(release_id) LIKE '%/dl/%' OR lower(release_id) LIKE '%/dl'
       OR lower(release_id) LIKE '%key=%' OR lower(release_id) LIKE '%token=%' OR lower(release_id) LIKE '%@%');

UPDATE grabs SET release_id = 'grab:' || id
WHERE (lower(release_id) LIKE 'guid:http://%' OR lower(release_id) LIKE 'guid:https://%')
  AND (lower(release_id) LIKE '%/download/%' OR lower(release_id) LIKE '%/download' OR lower(release_id) LIKE '%/download.%'
       OR lower(release_id) LIKE '%/dl/%' OR lower(release_id) LIKE '%/dl'
       OR lower(release_id) LIKE '%key=%' OR lower(release_id) LIKE '%token=%' OR lower(release_id) LIKE '%@%');

DELETE FROM discarded_releases
WHERE (lower(release_id) LIKE 'guid:http://%' OR lower(release_id) LIKE 'guid:https://%')
  AND (lower(release_id) LIKE '%/download/%' OR lower(release_id) LIKE '%/download' OR lower(release_id) LIKE '%/download.%'
       OR lower(release_id) LIKE '%/dl/%' OR lower(release_id) LIKE '%/dl'
       OR lower(release_id) LIKE '%key=%' OR lower(release_id) LIKE '%token=%' OR lower(release_id) LIKE '%@%');

DROP VIEW keyed_found;
DROP TABLE keyless_map;
