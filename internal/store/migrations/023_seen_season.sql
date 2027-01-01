-- requests.seen_season: the highest season a followed show had when it was
-- followed, or the last one taken on since (block 1b, «Segui» simplified).
-- A followed show takes on the seasons TMDB lists past it; it never goes
-- down, so a season deleted while the show stays followed is not taken on
-- again. 0 for a show that is not followed, and for a movie.
--
-- It replaces the season a show was followed from (D43, from_season), which
-- is no longer read. The seasons asked for are all searched now, followed or
-- not, so the seasons that D43 kept aside are searched again.
-- from_season stays in the table until the code stops reading it.
ALTER TABLE requests ADD COLUMN seen_season INTEGER NOT NULL DEFAULT 0;
-- A show followed from a season N has seen the seasons before N (N - 1); one
-- followed with no rule (from_season 0) has seen those it asked for; and the
-- seasons it asked for were seen in any case.
UPDATE requests SET seen_season = MAX(from_season - 1, COALESCE((SELECT MAX(season) FROM request_items WHERE request_id = requests.id AND season > 0 AND episode = 0), 0))
 WHERE kind = 'tv' AND followed = 1;
