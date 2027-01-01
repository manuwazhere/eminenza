-- Searches in a row that could not be done (Prowlarr or TMDB down). They are
-- not attempts: attempts and last_at only move when a search worked.
ALTER TABLE search_schedule ADD COLUMN failures INTEGER NOT NULL DEFAULT 0;
