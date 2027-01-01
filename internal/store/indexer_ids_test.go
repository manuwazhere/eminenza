package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Migration 036 (message 558): the id of an indexer eliminated is not given to
// another one; those there keep theirs, with their cookies.
func TestAnIndexerIDIsNotGivenAgain(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "eminenza.db")
	atVersion(t, path, 35)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO indexers (id, def_id, origin, schema, def_sha, def_yaml, name, settings, enabled, timeout_s, added_at) VALUES
			(1, 'uno', 'catalog', 11, 's', x'01', 'Uno', '{"a":"b"}', 0, 20, 5), (4, 'quattro', 'local', 11, 's', x'02', 'Quattro', '{}', 1, NULL, 6)`,
		`INSERT INTO indexer_cookies (indexer_id, host, cookies, user_agent, solved_at) VALUES (4, 'h', 'c', 'u', 7)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n, cookies, bad int
	if err := st.db.QueryRow(`SELECT (SELECT count(*) FROM indexers WHERE id = 1 AND def_id = 'uno' AND settings = '{"a":"b"}' AND enabled = 0 AND timeout_s = 20 AND def_yaml = x'01' OR id = 4 AND origin = 'local' AND timeout_s IS NULL),
		(SELECT count(*) FROM indexer_cookies WHERE indexer_id = 4), (SELECT count(*) FROM pragma_foreign_key_check)`).Scan(&n, &cookies, &bad); err != nil || n != 2 || cookies != 1 || bad != 0 {
		t.Fatalf("%d indexers, %d cookies, %d broken keys, %v", n, cookies, bad, err)
	}
	last := int64(4)
	for range 3 {
		id, err := st.AddIndexer(ctx, Indexer{DefID: "nuovo", Origin: "catalog", Schema: 11, DefSHA: "s", DefYAML: []byte("x"), Name: "Nuovo"})
		if err != nil {
			t.Fatal(err)
		}
		if id <= last {
			t.Errorf("the id %d was given already (up to %d)", id, last)
		}
		last = id
		if err := st.DeleteIndexer(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	// The cookies go with their indexer still.
	if err := st.DeleteIndexer(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT count(*) FROM indexer_cookies`).Scan(&cookies); err != nil || cookies != 0 {
		t.Errorf("%d cookies left, %v", cookies, err)
	}
}
