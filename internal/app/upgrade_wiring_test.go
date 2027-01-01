package app

import (
	"log/slog"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/scheduler"
)

// saveRootOnly is a downloader that only says the folder of its downloads.
type saveRootOnly struct{ download.Downloader }

func (saveRootOnly) SaveRoot() string { return "/dl" }

// The three settings of the automatic replacement (D48) reach the service
// (the space to keep, in bytes) and the scheduler (the switch and the interval).
// The service is what the scheduler asks to replace and to close
// (scheduler.Upgrader, asserted in app.go).
func TestTheSettingsOfTheAutomaticReplacementReachTheServiceAndTheScheduler(t *testing.T) {
	t.Parallel()
	cfg := config.Config{AutoUpgrade: true, AutoUpgradeMinFree: 30, AutoUpgradeInterval: 48}
	st := openStore(t)
	svc, _, err := NewBareServiceWith(cfg, st, nil, saveRootOnly{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if svc.UpgradeMinFree != 30<<30 {
		t.Errorf("UpgradeMinFree = %d, want 30 GiB", svc.UpgradeMinFree)
	}
	sc := NewScheduler(cfg, st, nil, svc, slog.New(slog.DiscardHandler))
	if !sc.AutoUpgrade || sc.UpgradeEvery != 48*time.Hour {
		t.Errorf("scheduler: AutoUpgrade %v, UpgradeEvery %s, want on and 48 hours", sc.AutoUpgrade, sc.UpgradeEvery)
	}
	if _, ok := sc.Items.(scheduler.Upgrader); !ok {
		t.Errorf("the processor of the scheduler (%T) cannot replace library items", sc.Items)
	}
	if off := NewScheduler(config.Config{}, st, nil, svc, slog.New(slog.DiscardHandler)); off.AutoUpgrade {
		t.Error("the switch is on by default")
	}
}
