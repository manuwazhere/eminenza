-- foreign_keys=off
-- The id of an indexer eliminated is never given to another one (message 558):
-- the times of its searches and the open pages go by the id, and those of the
-- old one would be taken for the new one's. AUTOINCREMENT is only allowed when a
-- table is created, so the table is rebuilt, as that of the requests in 009.
CREATE TABLE indexers_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  def_id TEXT NOT NULL,
  origin TEXT NOT NULL CHECK (origin IN ('catalog', 'local')),
  schema INTEGER NOT NULL,
  def_sha TEXT NOT NULL,
  def_yaml BLOB NOT NULL,
  name TEXT NOT NULL,
  base_url TEXT NOT NULL DEFAULT '',
  settings TEXT NOT NULL DEFAULT '{}',
  enabled INTEGER NOT NULL DEFAULT 1,
  solver TEXT NOT NULL DEFAULT 'auto' CHECK (solver IN ('auto', 'always', 'never')),
  timeout_s INTEGER CHECK (timeout_s IS NULL OR timeout_s > 0),
  added_at INTEGER NOT NULL,
  last_at INTEGER,
  last_ok INTEGER,
  last_count INTEGER,
  last_error TEXT,
  UNIQUE (def_id)
);

INSERT INTO indexers_new (id, def_id, origin, schema, def_sha, def_yaml, name, base_url, settings, enabled, solver, timeout_s, added_at, last_at, last_ok, last_count, last_error)
SELECT id, def_id, origin, schema, def_sha, def_yaml, name, base_url, settings, enabled, solver, timeout_s, added_at, last_at, last_ok, last_count, last_error FROM indexers;

DROP TABLE indexers;
ALTER TABLE indexers_new RENAME TO indexers;

-- Which ids were given before and eliminated is not known: the next ones are
-- far enough from them.
DELETE FROM sqlite_sequence WHERE name = 'indexers';
INSERT INTO sqlite_sequence (name, seq) SELECT 'indexers', max(id) + 100 FROM indexers HAVING count(*) > 0;
