package web

import (
	"context"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// Research records the entry asked for and answers what the test set, after
// researchGate is closed when there is one.
func (f *fakeSearcher) Research(ctx context.Context, id int64, season, episode int, _ bool) (requests.ResearchResult, error) {
	f.researchMu.Lock()
	f.researched = append(f.researched, [3]int64{id, int64(season), int64(episode)})
	gate, res, err := f.researchGate, f.researchResult, f.researchErr
	f.researchMu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return requests.ResearchResult{}, ctx.Err()
		}
	}
	return res, err
}

func (f *fakeSearcher) researchedList() [][3]int64 {
	f.researchMu.Lock()
	defer f.researchMu.Unlock()
	return append([][3]int64(nil), f.researched...)
}
