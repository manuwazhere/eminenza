package requests

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
)

// Every search logs, for each indexer, one line with its queries and what
// each returned (or its error): never a URL or a key.
func TestSearchLogsTheQueriesOfEachIndexer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logged bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelInfo}))
	e.ix.statuses = []indexer.Status{
		{Indexer: "alpha", Planned: 2, Done: 1, Queries: []indexer.QueryStatus{
			{Params: `t=search q="heat 1995"`, Items: 12},
			{Params: `t=tvsearch tvdbid=1 season=1`, Err: errors.New("HTTP 500")},
		}, OnlyByID: new(3)},
		{Indexer: "beta", Planned: 1, Done: 1, Queries: []indexer.QueryStatus{{Params: `t=search q="heat"`, Items: 0}}},
	}
	m := e.movieRequest(t)
	if _, err := e.svc.Process(ctx, m.ID, false); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(logged.String(), "\n") {
		if strings.Contains(l, "indexer queries") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 {
		t.Fatalf("%d lines, want one per indexer:\n%s", len(lines), logged.String())
	}
	for _, want := range []string{`indexer=alpha`, `t=search q=\"heat 1995\": 12`, `tvdbid=1 season=1: error: HTTP 500`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("line %q lacks %q", lines[0], want)
		}
	}
	if !strings.Contains(lines[1], "indexer=beta") || !strings.Contains(lines[1], `: 0`) {
		t.Errorf("second line = %q", lines[1])
	}
	// How many releases only the search by ID brought, where it was made (message 601, 2).
	if !strings.Contains(lines[0], "only_by_id=3") || strings.Contains(lines[1], "only_by_id") {
		t.Errorf("only_by_id is not on the first line alone:\n%s\n%s", lines[0], lines[1])
	}
	for _, bad := range []string{"apikey", "http://", "https://"} {
		if strings.Contains(strings.ToLower(logged.String()), bad) {
			t.Errorf("the log has %q:\n%s", bad, logged.String())
		}
	}
}
