package requests_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scheduler"
)

// D48 end to end: a real UpgradeItem (range 1/1 replaced by a pack) followed
// by a real round of the scheduler on the same store. The round must leave the
// row of the old grab postponed, with its note, and must not search again. (The
// test of the scheduler package, TestTheRoundLeavesALibraryRowPutOffByAReplacementNotDue,
// is about the round alone and writes the row by hand; this is the one that
// goes through the real adoption.)
func TestARealRangeToPackUpgradeLeavesTheNextRoundAlone(t *testing.T) {
	t.Parallel()
	w := requests.NewRangeToPackWorld(t)
	w.Upgrade(t)
	before := w.Searches()
	pol := schedule.Policy{Delay: 12 * time.Hour, Fast: 6 * time.Hour, FastFor: 72 * time.Hour, DailyFor: 14 * 24 * time.Hour, GiveUp: 90 * 24 * time.Hour, Retry: 30 * time.Minute}
	sc := &scheduler.Scheduler{
		Store: w.St, TMDB: w.Svc.TMDB, Items: w.Svc, Episode: pol, Movie: pol,
		MaxPerTick: 3, MetadataTTL: 24 * time.Hour, AutoUpgrade: true, UpgradeEvery: 7 * 24 * time.Hour,
		Now: func() time.Time { return w.Now },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	var _ scheduler.Upgrader = w.Svc
	rep, err := sc.Tick(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, le := range rep.Library {
		if le.Request.ID == w.RequestID {
			seen = true
		}
		if le.Request.ID == w.RequestID && (le.Due || le.Full || le.Searched) {
			t.Errorf("entry = %+v, want not due, not full, not searched", le)
		}
	}
	if !seen {
		t.Errorf("library = %+v, want the entry of the item", rep.Library)
	}
	rows, err := w.St.Schedules(context.Background(), w.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Season != 1 || rows[0].Episode != 1 {
		t.Fatalf("rows = %+v, want only the 1/1 row", rows)
	}
	if rows[0].LastResult != requests.ResultLibraryReplacing || !strings.HasPrefix(rows[0].LastNote, "sostituzione avviata il ") {
		t.Errorf("row = %+v, want the replacing result and its note kept", rows[0])
	}
	if got := w.Searches(); got != before {
		t.Errorf("indexer queries = %d, want %d: the round searched again", got, before)
	}
}
