-- The season a followed show was followed from (D43, from_season) is no
-- longer read: seen_season (023) replaced it, and every season asked for is
-- searched. all_seasons, which 019 stopped reading, goes with it.
ALTER TABLE requests DROP COLUMN from_season;
ALTER TABLE requests DROP COLUMN all_seasons;
