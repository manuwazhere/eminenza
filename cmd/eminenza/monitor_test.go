package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

func TestPrintCheckReport(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	r, _, _ := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa"}, []store.Item{{}})
	rep := requests.CheckReport{
		Checks: []requests.Check{
			{Grab: store.Grab{RequestID: r.ID, Title: "Rosa.1080p", State: store.GrabReplaced, Progress: 0.3},
				Action: "bloccato, rimosso", Replacement: &store.Grab{Title: "Rosa.720p"}},
			{Grab: store.Grab{RequestID: r.ID, Title: "Rosa.2160p", State: store.GrabDownloading, Progress: 0.5}, Action: "in download"},
		},
		Orphans: []download.Torrent{{Name: "Orfano"}},
	}
	var out bytes.Buffer
	printCheckReport(ctx, &out, st, rep, true)
	got := out.String()
	for _, want := range []string{"Prova: nulla", "1 Il nome della rosa", "sostituito", "30%", "└ bloccato, rimosso",
		"inviata al suo posto: Rosa.720p", "in download", "50%", "orfani, non toccati", "- Orfano"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "in download") != 1 {
		t.Errorf("action equal to the state printed twice:\n%s", got)
	}
}

func TestMonitorArgs(t *testing.T) {
	var out bytes.Buffer
	if err := runMonitor([]string{"extra"}, &out, &out); err == nil {
		t.Error("monitor accepted an argument")
	}
}

func TestMonitorWaitIsShortOnlyWhileADownloadIsInProgress(t *testing.T) {
	five, fifteen := 5*time.Minute, 15*time.Second
	for name, c := range map[string]struct {
		inProgress bool
		active     time.Duration
		want       time.Duration
	}{
		"nothing in progress":                       {false, fifteen, five},
		"a download":                                {true, fifteen, fifteen},
		"fast checks switched off":                  {true, 0, five},
		"active longer than the interval is no use": {true, 10 * time.Minute, five},
	} {
		if got := monitorWait(c.inProgress, five, c.active); got != c.want {
			t.Errorf("%s: wait = %s, want %s", name, got, c.want)
		}
	}
}
