-- Who chooses the release of a title (message 684): 0 the program, 1 the
-- person, and then the program searches and sends nothing by itself.
ALTER TABLE requests ADD COLUMN by_hand INTEGER NOT NULL DEFAULT 0 CHECK (by_hand IN (0, 1));
