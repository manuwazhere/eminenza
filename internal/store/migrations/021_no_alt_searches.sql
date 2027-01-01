-- grabs.no_alt_searches: how many searches for a blocked season pack (or a
-- pack whose torrent is gone) found no alternative (D42). At the third the
-- pack is held (state held) or, if its torrent is gone, discarded. It lives
-- in the database so that a restart does not forget it; UpdateGrab never
-- writes it (Store.SetNoAltSearches does), and nothing reads it as a state.
ALTER TABLE grabs ADD COLUMN no_alt_searches INTEGER NOT NULL DEFAULT 0;
