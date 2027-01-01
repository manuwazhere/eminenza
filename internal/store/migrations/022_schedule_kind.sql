-- search_schedule.kind: where a row comes from (D48). 'item' is the row of
-- an item of a request, the only kind there has been: the scheduler makes it
-- and searches it. 'library' is the row of a library entry that is searched
-- again for a better release (made later, by the library pass): the
-- scheduler keeps it as it is and never searches it as an item. The key
-- stays (request_id, season, episode), so one row only for the two origins.
ALTER TABLE search_schedule ADD COLUMN kind TEXT NOT NULL DEFAULT 'item' CHECK (kind IN ('item', 'library'));
