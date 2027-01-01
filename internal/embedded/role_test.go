package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A change of role the database does not take: the role in memory goes
// back, the database keeps the old one, and the error says it; for an
// adoption, a release and a retirement.
func TestRoleChangeNotSavedChangesNothing(t *testing.T) {
	t.Parallel()
	cfg, f := faultConfig(t)
	data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 1 << 20})
	e := newEngine(t, cfg)
	ctx := context.Background()
	if err := e.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	hash := mustHashes(t, data).V1
	role := func() (Role, string) {
		t.Helper()
		ts, _ := e.ListAll(ctx)
		rows, _ := f.Store.EngineTorrents(ctx)
		if len(ts) != 1 || len(rows) != 1 {
			t.Fatalf("torrents %+v, rows %+v", ts, rows)
		}
		return ts[0].Role, rows[0].Role
	}
	f.mu.Lock()
	f.failRole = true
	f.mu.Unlock()
	if err := e.Adopt(ctx, hash); !errors.Is(err, errDBFault) {
		t.Errorf("Adopt = %v, want the fault", err)
	}
	if mem, db := role(); mem != Manual || db != string(Manual) {
		t.Errorf("after a failed Adopt: %s in memory, %s in the database; want manual", mem, db)
	}

	f.mu.Lock()
	f.failRole = false
	f.mu.Unlock()
	if err := e.Adopt(ctx, hash); err != nil {
		t.Fatal(err)
	}
	if mem, db := role(); mem != Managed || db != string(Managed) {
		t.Errorf("after Adopt: %s in memory, %s in the database; want managed in both", mem, db)
	}
	settled(t, e, hash, 1)

	f.mu.Lock()
	f.failRole = true
	f.mu.Unlock()
	if err := e.Retire(ctx, hash); !errors.Is(err, errDBFault) {
		t.Errorf("Retire = %v, want the fault", err)
	}
	if err := e.Release(ctx, hash); !errors.Is(err, errDBFault) {
		t.Errorf("Release = %v, want the fault", err)
	}
	if mem, db := role(); mem != Managed || db != string(Managed) {
		t.Errorf("after a failed Retire and Release: %s in memory, %s in the database; want managed", mem, db)
	}
}
