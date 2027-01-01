package main

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

func TestDownloadSummary(t *testing.T) {
	g := func(state store.GrabState, progress float64) store.Grab {
		return store.Grab{State: state, Progress: progress}
	}
	for _, c := range []struct {
		name     string
		grabs    []store.Grab
		want     string
		imported bool
	}{
		{"none", nil, "nessun download", false},
		{"only a replaced one", []store.Grab{g(store.GrabReplaced, 0.4)}, "nessun download", false},
		{"downloading", []store.Grab{g(store.GrabDownloading, 0.12)}, "download 12%", false},
		{"average of two", []store.Grab{g(store.GrabDownloading, 0.2), g(store.GrabImported, 1)}, "1 importato, 1 in download 20%", false},
		{"all imported", []store.Grab{g(store.GrabImported, 1), g(store.GrabImported, 1)}, "importato", true},
		{"replaced does not count", []store.Grab{g(store.GrabReplaced, 0.3), g(store.GrabImported, 1)}, "importato", true},
		{"downloaded, not imported", []store.Grab{g(store.GrabCompleted, 1)}, "download scaricato, da importare", false},
		{"two downloaded, not imported", []store.Grab{g(store.GrabCompleted, 1), g(store.GrabCompleted, 1)}, "download scaricati, da importare", false},
		{"one imported, one downloaded", []store.Grab{g(store.GrabCompleted, 1), g(store.GrabImported, 1)}, "1 importato, 1 scaricato, da importare", false},
		{"import failed", []store.Grab{g(store.GrabImportFailed, 1)}, "download: import non riuscito", false},
		{"one imported, one failed", []store.Grab{g(store.GrabImportFailed, 1), g(store.GrabImported, 1)}, "1 importato, 1 import non riuscito", false},
		// The average counts only the downloads not imported yet.
		{"imported ones do not weigh", []store.Grab{g(store.GrabImported, 1), g(store.GrabImported, 1), g(store.GrabDownloading, 0.13)}, "2 importati, 1 in download 13%", false},
		{"two in progress", []store.Grab{g(store.GrabImported, 1), g(store.GrabDownloading, 0.1), g(store.GrabDownloading, 0.3)}, "1 importato, 2 in download 20%", false},
		{"one imported, one blocked", []store.Grab{g(store.GrabImported, 1), g(store.GrabStalled, 0.3)}, "1 importato, 1 bloccato (30%)", false},
		{"one imported, one gone", []store.Grab{g(store.GrabImported, 1), g(store.GrabMissing, 0.5)}, "1 importato, 1 torrent scomparso", false},
		{"imported next to a replaced one", []store.Grab{g(store.GrabImported, 1), g(store.GrabReplaced, 0.2), g(store.GrabDownloading, 0.13)}, "1 importato, 1 in download 13%", false},
		{"blocked", []store.Grab{g(store.GrabStalled, 0.3)}, "download bloccato (30%)", false},
		{"gone from qBittorrent", []store.Grab{g(store.GrabMissing, 0.5)}, "download: torrent scomparso", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, imported := view.DownloadSummary(c.grabs)
			if got != c.want || imported != c.imported {
				t.Errorf("downloadSummary = %q, %v; want %q, %v", got, imported, c.want, c.imported)
			}
		})
	}
}

// "Completata" needs the search over and every download imported.
func TestSearchPhase(t *testing.T) {
	states := []string{"S01 parziale"}
	for _, c := range []struct {
		concluded bool
		imported  bool
		want      string
	}{
		{false, false, "S01 parziale"},
		{false, true, "S01 parziale"}, // downloads imported, but the search is not over
		{true, false, "ricerca conclusa"},
		{true, true, "completata"},
	} {
		if got := view.SearchPhase(c.concluded, states, c.imported); got != c.want {
			t.Errorf("view.SearchPhase(concluded=%v, imported=%v) = %q, want %q", c.concluded, c.imported, got, c.want)
		}
	}
}
