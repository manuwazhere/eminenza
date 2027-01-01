-- The titles of an episode on TMDB, in Italian and in the original language of
-- the show, for the check of the number and the title in the names of the files
-- (message 556, 3). original_title is NULL until it is read, '' when there is
-- none, or when the show is Italian. The rows of before: read a few at a time by
-- the rounds of the scheduler.
ALTER TABLE episodes ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE episodes ADD COLUMN original_title TEXT;
