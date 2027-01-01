package requests

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// libraryEnv is an adoptEnv with a library, and a torrent that is half
// downloaded and followed by the monitor.
func libraryEnv(t *testing.T) (*adoptEnv, string, string, *bytes.Buffer) {
	t.Helper()
	e := newAdoptEnv(t)
	root := t.TempDir()
	n, err := library.ParseNaming("", "")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Library = &library.Importer{MoviesDir: filepath.Join(root, "movies"), TVDir: filepath.Join(root, "series"), Naming: n}
	save := filepath.Join(root, "downloads")
	e.svc.SavePath = save
	var logs bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	hash := e.ours(movieName, .5)
	e.qbt.Entries[0].SavePath = save
	p := filepath.Join(save, movieName, movieName+".mkv")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(strings.Repeat("x", 100)), 0o644)
	e.qbt.files = map[string][]download.File{hash: {{Name: movieName + "/" + movieName + ".mkv", Size: 100, Progress: 1, Wanted: true}}}
	e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hash})
	dest := filepath.Join(root, "movies", "Il nome della rosa (1986) [tmdbid-192]", "Il nome della rosa (1986).mkv")
	return e, hash, dest, &logs
}

func TestNothingIsImportedWhileQBittorrentMovesOrChecksTheFiles(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"moving", "checkingUP", "checkingResumeData", "allocating"} {
		t.Run(state, func(t *testing.T) {
			e, _, dest, _ := libraryEnv(t)
			ctx := context.Background()
			e.qbt.Entries[0].Progress = 1
			tell(&e.qbt.Entries[0], state)
			e.now = e.now.Add(time.Minute)
			rep, err := e.svc.Check(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			c := rep.Checks[0]
			if c.Grab.State != store.GrabDownloading || !strings.Contains(c.Action, "in completamento") {
				t.Errorf("check = %+v %q", c.Grab.State, c.Action)
			}
			if _, err := os.Stat(dest); err == nil {
				t.Fatal("imported from files that qBittorrent is still moving")
			}
			if got := e.events(t, e.movie); strings.Contains(got, "completed") || strings.Contains(got, "imported") {
				t.Errorf("events = %s", got)
			}
			if !Active(rep) {
				t.Error("a torrent that is settling is still a download in progress: it is looked at often")
			}
			// Done: now it is imported.
			tell(&e.qbt.Entries[0], "stalledUP")
			e.now = e.now.Add(15 * time.Second)
			rep, err = e.svc.Check(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Checks[0].Grab.State != store.GrabImported {
				t.Errorf("state = %s", rep.Checks[0].Grab.State)
			}
			if _, err := os.Stat(dest); err != nil {
				t.Error(err)
			}
			if Active(rep) {
				t.Error("an imported download is not in progress")
			}
		})
	}
}

func TestImportedLineHasTheSecondsSinceCompletedSeen(t *testing.T) {
	t.Parallel()
	e, _, _, logs := libraryEnv(t)
	ctx := context.Background()
	// Seen complete and imported in the same look: zero seconds.
	e.qbt.Entries[0].Progress, e.qbt.Entries[0].State = 1, download.StateActive
	e.now = e.now.Add(time.Minute)
	if _, err := e.svc.Check(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), `msg=imported`) || !strings.Contains(logs.String(), "seconds_since_completed_seen=0") {
		t.Errorf("log lacks the interval:\n%s", logs.String())
	}
}

func TestActiveSaysWhenThereIsADownloadInProgress(t *testing.T) {
	t.Parallel()
	dl := Check{Grab: store.Grab{State: store.GrabDownloading}}
	stalled := Check{Grab: store.Grab{State: store.GrabStalled}, Torrent: &download.Torrent{Progress: .3}}
	done := Check{Grab: store.Grab{State: store.GrabImported}, Torrent: &download.Torrent{Progress: 1}}
	failed := Check{Grab: store.Grab{State: store.GrabImportFailed}, Torrent: &download.Torrent{Progress: 1}}
	notDone := Check{Grab: store.Grab{State: store.GrabCompleted}, Torrent: &download.Torrent{Progress: .8}}
	for name, c := range map[string]struct {
		checks []Check
		want   bool
	}{
		"nothing":                  {nil, false},
		"downloading":              {[]Check{dl}, true},
		"only blocked":             {[]Check{stalled}, false},
		"only finished":            {[]Check{done, failed}, false},
		"a finished and a running": {[]Check{done, dl}, true},
		"a torrent not complete":   {[]Check{notDone}, true},
	} {
		if got := Active(CheckReport{Checks: c.checks}); got != c.want {
			t.Errorf("%s: Active = %v, want %v", name, got, c.want)
		}
	}
}

func TestSendingATorrentWakesTheMonitor(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	select {
	case <-e.svc.Woken():
		t.Fatal("woken before anything was sent")
	default:
	}
	hash := e.ours(movieName, .1)
	e.mustAdopt(t, AdoptRequest{RequestID: e.movie.ID, Hash: hash})
	select {
	case <-e.svc.Woken():
	case <-time.After(time.Second):
		t.Error("an adoption did not wake the monitor")
	}
	// Waking many times does not pile up: one look is enough, and Wake never blocks.
	for i := 0; i < 5; i++ {
		e.svc.Wake()
	}
	<-e.svc.Woken()
	select {
	case <-e.svc.Woken():
		t.Error("wake-ups piled up")
	default:
	}
}
