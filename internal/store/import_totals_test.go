package store

import (
	"errors"
	"path/filepath"
	"testing"
)

// The import of the state file into a database whose torrents were emptied
// by hand and its totals not: refused (ErrEngineTotalsKept), nothing kept;
// with the totals emptied too it goes, and the totals are those of the
// torrents imported.
func TestImportRefusedWithTotalsNotAtZero(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if _, err := st.db.Exec(`UPDATE engine_totals SET downloaded = 500, uploaded = 50`); err != nil {
		t.Fatal(err)
	}
	ts := []EngineTorrent{{Hash: "aa", V1: "aa", Role: "managed", Magnet: "m", Downloaded: 100, Uploaded: 10}}
	if err := st.ImportEngineTorrents(ctx, ts); !errors.Is(err, ErrEngineTotalsKept) {
		t.Fatalf("import = %v, want ErrEngineTotalsKept", err)
	}
	if rows, _ := st.EngineTorrents(ctx); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
	if _, err := st.db.Exec(`UPDATE engine_totals SET downloaded = 0, uploaded = 0`); err != nil {
		t.Fatal(err)
	}
	if err := st.ImportEngineTorrents(ctx, ts); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.EngineTotals(ctx); got != (EngineMoved{Downloaded: 100, Uploaded: 10}) {
		t.Errorf("totals = %+v", got)
	}
}
