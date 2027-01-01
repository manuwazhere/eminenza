-- indexers: the indexers of the embedded engine of definitions (M7). The
-- definition confirmed is kept whole in def_yaml with its sha (the git blob
-- hash of the catalog), so a catalog downloaded again or removed does not
-- change it. base_url '' is the first of the links of the definition;
-- settings the values of its settings by name, as JSON; timeout_s NULL is
-- INDEXER_TIMEOUT. The last_* columns tell how the last search went (one
-- row per indexer, overwritten: the history is in the log).
CREATE TABLE indexers (
  id INTEGER PRIMARY KEY,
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

-- indexer_cookies: what a challenge solver got for a host of an indexer,
-- cookies and user agent together (they go on the next requests to that
-- host together, until a challenge comes back).
CREATE TABLE indexer_cookies (
  indexer_id INTEGER NOT NULL REFERENCES indexers(id) ON DELETE CASCADE,
  host TEXT NOT NULL,
  cookies TEXT NOT NULL,
  user_agent TEXT NOT NULL,
  solved_at INTEGER NOT NULL,
  PRIMARY KEY (indexer_id, host)
);
