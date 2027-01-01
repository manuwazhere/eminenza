package requests

import (
	"database/sql"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	_ "modernc.org/sqlite"
)

// RangeToPackWorld is the in-package show world for the tests of package
// requests_test (which may import scheduler; this package may not): an old
// grab of the key 1/1 with six episodes imported, a library row at 1/1 from a
// month ago, and a pack of the season on offer.
type RangeToPackWorld struct {
	Svc       *Service
	St        *store.Store
	RequestID int64
	Now       time.Time

	sw *showWorld
}

// NewRangeToPackWorld arms the world; the clock is fixed at Now.
func NewRangeToPackWorld(t *testing.T) *RangeToPackWorld {
	t.Helper()
	sw := newShowWorldAt(t, upShowOld, sixInOne, 1)
	t0 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	sw.now = t0
	past := t0.Add(-30 * 24 * time.Hour)
	// The imports of the old grab were stamped by the store with the real wall
	// clock: date them a month before Now, as in the live library, so the
	// result does not depend on when the test runs.
	db, err := sql.Open("sqlite", sw.path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE imports SET at = ?`, past.Unix())
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := sw.st.SaveSchedule(ctx, store.Schedule{RequestID: sw.req.ID, Season: 1, Episode: 1, AnchorAt: past, LastAt: past, NextAt: past.Add(7 * 24 * time.Hour),
		Attempts: 3, LastResult: "library_checked", LastNote: "vecchia nota", State: store.ScheduleActive, Kind: store.ScheduleLibrary}); err != nil {
		t.Fatal(err)
	}
	sw.results = []indexer.Release{rel(upShowPack, 6*gib, 10)}
	return &RangeToPackWorld{Svc: sw.svc, St: sw.st, RequestID: sw.req.ID, Now: t0, sw: sw}
}

// Upgrade is the real UpgradeItem of the old grab; it must send the pack.
func (w *RangeToPackWorld) Upgrade(t *testing.T) {
	t.Helper()
	res, err := w.sw.svc.UpgradeItem(ctx, w.RequestID, 1, 1)
	if err != nil || res.Status != UpgradeSent {
		t.Fatalf("upgrade = %+v, %v", res, err)
	}
}

// Searches reports how many indexer queries the world has seen.
func (w *RangeToPackWorld) Searches() int { return len(w.sw.ix.queries) }
