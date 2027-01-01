package requests_test

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/scheduler"
)

// With the give-up limit as long as RETRY_DAILY_DAYS, what is found only over the
// limit while an indexer is silent is taken at the end of the daily band, not
// given up just before: a film, and the last choice of a season.
func TestWhatWaitedIsTakenBeforeGivingUp(t *testing.T) {
	t.Parallel()
	for _, show := range []bool{false, true} {
		for _, days := range []int{15, 14} { // 15, the control
			w, season := requests.NewWaitWorld(t, show, 0), 0
			if show {
				season = 1
				w.Finds(0, "Fake.Show.S01.ITA.1080p.WEB-DL.x264-OVER", 60)
			} else {
				w.Finds(0, over1080, 60)
			}
			w.Silent(true)
			bands := requests.WaitBands
			bands.GiveUp = time.Duration(days) * 24 * time.Hour
			start := w.Clock
			for len(w.Taken(t)) == 0 && w.Clock.Sub(start) < 20*24*time.Hour {
				round(t, w, &scheduler.Scheduler{Store: w.Store, TMDB: w.TMDB, Items: w.Svc, Episode: bands, Movie: bands,
					MetadataTTL: 1000 * time.Hour, MaxPerTick: 20, Now: func() time.Time { return w.Clock }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
				w.Clock = w.Clock.Add(time.Hour)
			}
			switch after := w.Clock.Sub(start); {
			case len(w.Taken(t)) == 0:
				t.Errorf("show %v, given up after %d days: after 20 nothing was taken: %q", show, days, w.Note(t, season, 0))
			case after < bands.DailyFor:
				t.Errorf("show %v, given up after %d days: taken after %s, before the end of the daily band", show, days, after)
			}
		}
	}
}
