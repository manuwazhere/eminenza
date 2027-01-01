package requests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/store"
)

// reservedRequest is a movie request whose only grab is reserved: a send is
// halfway, the torrent not in qBittorrent yet.
func (e *deleteEnv) reservedRequest(t *testing.T, h string) (int64, store.Grab) {
	t.Helper()
	id := e.request(t, 1)
	g, err := e.st.AddGrab(context.Background(), store.Grab{RequestID: id, ReleaseID: h, InfoHash: h, Title: "Release " + h[:1], Method: "torrent", State: store.GrabReserved})
	if err != nil {
		t.Fatal(err)
	}
	return id, g
}

// A plan read while a send is halfway does not say the torrent is gone, and
// its confirmation, after the send ended, removes nothing (the plan changed):
// the next plan removes the torrent. Before, the plan said "non è più in
// qBittorrent" and the confirmation deleted the request, leaving the torrent
// just sent in the category with no request (an orphan).
func TestDeletePlanReadDuringASend(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newDeleteEnv(t)
	h := hash('a')
	id, g := e.reservedRequest(t, h)

	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	tp := planFor(t, plan, h)
	if tp.Gone || tp.Remove || strings.Contains(tp.Note, "non è più fra i download") || !strings.Contains(tp.Note, "invio del torrent in corso") {
		t.Errorf("plan during the send: %+v", tp)
	}

	// The send ends: the torrent is in qBittorrent, the grab downloading.
	e.qbt.Entries = append(e.qbt.Entries, downloadtest.Ours(download.Torrent{Hash: h, Name: "Release", ContentPath: savePath + "/Release"}))
	if err := e.st.SetGrabState(ctx, g.ID, store.GrabDownloading); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Execute(ctx, plan); !errors.Is(err, ErrDeleteChanged) {
		t.Fatalf("confirmation of the plan read during the send: err = %v, want ErrDeleteChanged", err)
	}
	if !e.exists(t, id) || len(e.qbt.deletes) != 0 {
		t.Fatalf("something was deleted: request %v, deletes %v", e.exists(t, id), e.qbt.deletes)
	}

	plan, err = e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := planFor(t, plan, h); !tp.Remove {
		t.Fatalf("the next plan keeps the torrent: %+v", tp)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if e.exists(t, id) || len(e.qbt.Entries) != 0 {
		t.Errorf("request left %v, torrents left %+v", e.exists(t, id), e.qbt.Entries)
	}
}

// A grab still reserved long after its send (the process died halfway and
// the monitor did not settle it yet) is no send in progress: the plan says
// the send was left halfway, and the confirmation goes through, once.
func TestDeletePlanWithAnOldReservation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newDeleteEnv(t)
	h := hash('a')
	id, _ := e.reservedRequest(t, h)
	e.d.Now = func() time.Time { return time.Now().Add(reservedGrace + time.Minute) }

	plan, err := e.d.Plan(ctx, id, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	tp := planFor(t, plan, h)
	if tp.Remove || !strings.Contains(tp.Note, "invio rimasto a metà: il torrent potrebbe non esserci") {
		t.Errorf("plan: %+v", tp)
	}
	if _, err := e.d.Execute(ctx, plan); err != nil {
		t.Fatalf("confirmation: %v", err)
	}
	if e.exists(t, id) {
		t.Error("the request is still there")
	}
}
