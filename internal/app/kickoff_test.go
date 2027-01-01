package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/scheduler"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

type oldMovies struct{}

func (oldMovies) Movie(_ context.Context, id int) (tmdb.Movie, error) {
	return tmdb.Movie{Details: tmdb.Details{ID: id, ReleaseDate: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)}}, nil
}
func (oldMovies) Show(context.Context, int) (tmdb.Show, error) { return tmdb.Show{}, nil }
func (oldMovies) Season(context.Context, int, int) (tmdb.Season, error) {
	return tmdb.Season{}, nil
}

// stoppedSearches is a Processor whose searches are all stopped by a delete.
type stoppedSearches struct{}

func (stoppedSearches) ProcessItem(context.Context, int64, int, int, bool) (requests.ItemResult, error) {
	return requests.ItemResult{}, requests.ErrSearchStopped
}
func (stoppedSearches) SendOverLimitPack(context.Context, int64, int) (requests.ItemResult, error) {
	return requests.ItemResult{}, requests.ErrNoSuchItem
}
func (stoppedSearches) RefreshBlocked(context.Context, int64, int64) (requests.RefreshResult, error) {
	return requests.RefreshResult{}, requests.ErrNotBlocked
}

// A kickoff stopped by a delete still says what it did before: the delete
// may not happen, and then the request is there with what was sent. Before,
// the summary was empty.
func TestAStoppedKickoffKeepsItsSummary(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	t.Cleanup(func() { st.Close() })
	req, _, err := st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 7, Title: "Lento"}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	pol := schedule.Policy{Delay: 12 * time.Hour, Fast: 6 * time.Hour, FastFor: 72 * time.Hour, DailyFor: 14 * 24 * time.Hour, Retry: 30 * time.Minute}
	s := &Searcher{Store: st, Scheduler: &scheduler.Scheduler{
		Store: st, TMDB: oldMovies{}, Items: stoppedSearches{}, Episode: pol, Movie: pol,
		MaxPerTick: 3, MetadataTTL: 24 * time.Hour,
		Now: func() time.Time { return time.Now().Add(time.Minute) },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}
	summary, err := s.Kickoff(context.Background(), req.ID)
	if !errors.Is(err, requests.ErrSearchStopped) {
		t.Errorf("err = %v, want ErrSearchStopped", err)
	}
	if want := "Cercata 1 voce."; summary != want {
		t.Errorf("summary = %q, want %q", summary, want)
	}
}
