package app

import (
	"log/slog"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/requests"
)

// The scheduler of serve knows the blocked downloads whose alternative is
// being fetched: without it, it would search them again (message 531, 2).
func TestSchedulerKnowsTheAlternativesOnTheirWay(t *testing.T) {
	t.Parallel()
	if sc := NewScheduler(config.Config{}, nil, nil, &requests.Service{}, slog.New(slog.DiscardHandler)); sc.Seeking == nil || sc.Seeking(1) {
		t.Error("Scheduler.Seeking not wired to the service")
	}
}
