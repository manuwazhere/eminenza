-- The quality of a title (message 654): 0 follows the settings, 1080 is never
-- more by itself, 2160 is that first, also over the size limit.
ALTER TABLE requests ADD COLUMN quality INTEGER NOT NULL DEFAULT 0 CHECK (quality IN (0, 1080, 2160));

-- The last search of an item, also one that found nothing (found_releases has
-- no row then): what a release over the size limit waits for (message 656).
--   silent       the indexers on that did not answer, one per line; '' = all did;
--   waits_since  since when the searches of the item have had one silent, or
--                since a release was sent for it; 0 = the last one had none.
CREATE TABLE item_searches (
  request_id INTEGER NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
  season INTEGER NOT NULL DEFAULT 0,
  episode INTEGER NOT NULL DEFAULT 0,
  searched_at INTEGER NOT NULL,
  silent TEXT NOT NULL DEFAULT '',
  waits_since INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (request_id, season, episode)
) WITHOUT ROWID;

-- A download of a title marked 2160p, sent by the program while an indexer was
-- silent: its item is searched again for a lighter 2160p, or for one (656, 2).
--   silent        those indexers, one per line;
--   silent_since  when the first download of the item so marked was sent;
--   untaken       what the last search again found and could not take, and why
--                 (message 660), in Italian.
-- With silent and untaken both '' it is not to be searched again.
ALTER TABLE grabs ADD COLUMN silent TEXT NOT NULL DEFAULT '';
ALTER TABLE grabs ADD COLUMN silent_since INTEGER NOT NULL DEFAULT 0;
ALTER TABLE grabs ADD COLUMN untaken TEXT NOT NULL DEFAULT '';
