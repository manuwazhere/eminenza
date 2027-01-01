-- requests.from_season: the season a followed show is followed from (D43).
-- The scheduler searches only the seasons from it on, and takes on the new
-- ones from it on; the seasons before it stay as they are (items,
-- downloads, files) and are not searched. 0 is no rule: only the seasons
-- asked for, as for a request without all_seasons. The requests asked for
-- with all their seasons are followed from the first. all_seasons stays in
-- the table, but is no longer read: a later schema takes it away.
ALTER TABLE requests ADD COLUMN from_season INTEGER NOT NULL DEFAULT 0;
UPDATE requests SET from_season = 1 WHERE all_seasons = 1;
