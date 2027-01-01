-- What was watched in the player (message 634): a row for a film or an
-- episode, for everybody. The key is the title and not imports.id, which is
-- given again to other files, nor the request, which may be eliminated and
-- made again. For a film season and episode are 0; a file with more episodes
-- has one row, of the first of them.
--
-- Three things that do not undo each other:
--   position_ms  where to go on from; 0 = from the beginning;
--   seen_at      when it was last watched to the end; NULL = never. It stays
--                when the film is watched again;
--   hidden_at    when it was taken away from «Continua a guardare» by hand;
--                NULL = it is not. Watching it again brings it back. The
--                position stays: who opens the film finds it.
-- watched_at is the last time any of it was watched: the last row of a show by
-- it is where the show is.
CREATE TABLE watched (
  kind TEXT NOT NULL CHECK (kind IN ('movie', 'tv')),
  tmdb_id INTEGER NOT NULL,
  season INTEGER NOT NULL DEFAULT 0,
  episode INTEGER NOT NULL DEFAULT 0,
  position_ms INTEGER NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  watched_at INTEGER NOT NULL,
  seen_at INTEGER,
  hidden_at INTEGER,
  PRIMARY KEY (kind, tmdb_id, season, episode)
) WITHOUT ROWID;
