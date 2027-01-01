-- The search running on the indexers, so that the next one starts only
-- SEARCH_PAUSE after its end, even when it lasts longer than the pause.
-- free_at is the earliest start given the end of the last search, in Unix
-- milliseconds; running is the claim of the search in progress (0: none),
-- running_until the time after which it no longer counts (a process killed
-- in the middle of a search), claims the claims given so far.
ALTER TABLE search_pace ADD COLUMN free_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE search_pace ADD COLUMN running INTEGER NOT NULL DEFAULT 0;
ALTER TABLE search_pace ADD COLUMN running_until INTEGER NOT NULL DEFAULT 0;
ALTER TABLE search_pace ADD COLUMN claims INTEGER NOT NULL DEFAULT 0;
