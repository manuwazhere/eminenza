-- keyless filtered: migration 030 for the rows of found_releases saved
-- without a GUID (the releases the search left out, search.Unmatched, are
-- saved with their id, page and indexers only), whose id was "guid:" and a
-- GUID with a key (message 489: 5 rows on the server after 030). The test
-- is the one of 030 on the id itself. The new id is the one of
-- indexer.Release.ID after Clean: the info hash, else "guid:" and the
-- page, else "title:", the first of the indexers, "/" and the title. A row
-- whose new id another row of the item has already goes: it is a row left
-- out, shown only, and the next search of its item writes the list again.
-- Grabs and discarded rows with such an id were handled by 030.

CREATE TEMP TABLE keyless_rows AS
SELECT rowid AS rid,
       CASE WHEN info_hash <> '' THEN info_hash
            WHEN coalesce(details_url, '') <> '' THEN 'guid:' || details_url
            ELSE 'title:' || CASE WHEN instr(indexers, ',') > 0 THEN substr(indexers, 1, instr(indexers, ',') - 1) ELSE indexers END || '/' || title END AS new_id
FROM found_releases
WHERE (lower(release_id) LIKE 'guid:http://%' OR lower(release_id) LIKE 'guid:https://%')
  AND (lower(release_id) LIKE '%/download/%' OR lower(release_id) LIKE '%/download' OR lower(release_id) LIKE '%/download.%'
       OR lower(release_id) LIKE '%/dl/%' OR lower(release_id) LIKE '%/dl'
       OR lower(release_id) LIKE '%key=%' OR lower(release_id) LIKE '%token=%' OR lower(release_id) LIKE '%@%');

UPDATE OR IGNORE found_releases SET release_id = (SELECT k.new_id FROM keyless_rows k WHERE k.rid = found_releases.rowid)
WHERE rowid IN (SELECT rid FROM keyless_rows);

DELETE FROM found_releases
WHERE rowid IN (SELECT rid FROM keyless_rows)
  AND release_id NOT IN (SELECT new_id FROM keyless_rows k WHERE k.rid = found_releases.rowid);

DROP TABLE keyless_rows;
