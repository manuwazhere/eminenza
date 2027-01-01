-- A followed show is kept up to date over time: new episodes are searched
-- for as they air. all_seasons is set when the show was asked for with all
-- its seasons, so a season that appears later is taken on its own.
ALTER TABLE requests ADD COLUMN followed    INTEGER NOT NULL DEFAULT 0;
ALTER TABLE requests ADD COLUMN all_seasons INTEGER NOT NULL DEFAULT 0;
