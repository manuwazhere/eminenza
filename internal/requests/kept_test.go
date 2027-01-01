package requests

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
)

// keptRemover removes without the files and answers ErrFilesKept, as the
// embedded engine does when a torrent with files in the same place came
// after the decision.
type keptRemover struct{ TorrentRemover }

func (k keptRemover) Delete(ctx context.Context, hash string, files bool) error {
	if err := k.TorrentRemover.Delete(ctx, hash, false); err != nil {
		return err
	}
	if files {
		return fmt.Errorf("delete torrent %s: %w", hash, download.ErrFilesKept)
	}
	return nil
}

type keptTorrents struct{ Torrents }

func (k keptTorrents) Delete(ctx context.Context, hash string, files bool) error {
	return keptRemover{k.Torrents}.Delete(ctx, hash, files)
}

// The files kept by the engine at the removal are no failure: the
// deletion of the request goes on, with the torrent removed and its files
// kept, and the outcome says why.
func TestDeleteWithFilesKeptByTheEngine(t *testing.T) {
	t.Parallel()
	e := newDeleteEnv(t, downloadtest.Ours(download.Torrent{Hash: hash('a'), ContentPath: savePath + "/Film"}))
	id := e.request(t, 1, hash('a'))
	e.d.Torrents = keptRemover{e.d.Torrents}
	ctx := context.Background()
	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.d.Execute(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if o := out.Torrents[0]; !o.Removed || o.FilesDeleted || o.Err != nil || o.Note != "file tenuti: "+keptMeanwhile {
		t.Errorf("outcome = %+v, want removed, files kept", o)
	}
	if e.exists(t, id) {
		t.Error("the request stayed")
	}
}

// The monitor too: the blocked torrent is replaced, its note says the
// files stayed and why.
func TestMonitorWithFilesKeptByTheEngine(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	e.svc.Torrents = keptTorrents{e.svc.Torrents}
	e.now = e.now.Add(7 * time.Hour)
	g := e.check(t).Checks[0].Grab
	if !strings.Contains(g.Note, "rimosso senza toccare i file ("+keptMeanwhile+")") {
		t.Errorf("note = %q", g.Note)
	}
}
