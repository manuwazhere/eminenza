package app

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// With the embedded engine the command line reads no torrent (the engine is
// opened by serve only), and the reading says so in the name of the engine:
// its data are the saved ones because it is not read from here, not because
// it does not answer.
func TestFetchLiveWithTheEngineSaysItIsNotRead(t *testing.T) {
	t.Parallel()
	grabs := []store.Grab{{State: store.GrabDownloading}}
	lv := FetchLive(context.Background(), config.Config{Downloader: config.DownloaderEmbedded}, grabs, time.Now)
	if lv.OK || !lv.NotRead || lv.Source != "il motore integrato" {
		t.Fatalf("live = %+v, want not read, from the integrated engine", lv)
	}
	if got, want := lv.SavedSentence(), "Il motore integrato si legge solo dal servizio: i download sono quelli dell'ultimo controllo del monitor."; got != want {
		t.Errorf("SavedSentence = %q, want %q", got, want)
	}
}
