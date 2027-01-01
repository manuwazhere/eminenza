package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

const liveName = "debian-live-13.7.0-amd64-xfce"

// replaceSetup is a case seen in use: a request whose
// download is a torrent of the engine, complete and below the minimum ratio
// (nothing sent: ratio 0, minimum 1), and a torrent added by hand to link
// in its place with «sostituisci». It returns the hashes of the two, and
// the log of the service.
func replaceSetup(t *testing.T) (a *adoptEnv, old, newer string, logs *bytes.Buffer) {
	t.Helper()
	ctx := context.Background()
	a = newAdoptEnv(t)
	logs = &bytes.Buffer{}
	a.svc.Log = slog.New(slog.NewTextHandler(logs, nil))
	old = a.addNamed(t, liveName)
	if err := a.eng.Adopt(ctx, old); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.AddGrab(ctx, store.Grab{RequestID: a.req.ID, ReleaseID: "adopted:" + old, InfoHash: old, Title: liveName, Method: requests.MethodAdopted,
		State: store.GrabCompleted}); err != nil {
		t.Fatal(err)
	}
	newer = a.addByHand(t)
	return a, old, newer, logs
}

// The replaced torrent, complete and below the minimum, is left to seed to
// the minimum by default: the plan says its ratio and the minimum, the
// engine has it retiring with its files on the disk, the grab is replaced,
// the outcome and the log say so with the ratio and the minimum.
func TestReplaceBelowTheMinimumSeedsOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, old, newer, logs := replaceSetup(t)
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: newer, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Replaces) != 1 || !plan.Replaces[0].Seed.Retire || !plan.Replaces[0].Seed.BelowMinimumNow() {
		t.Fatalf("replaces = %+v", plan.Replaces)
	}
	note := plan.Replaces[0].Note
	for _, want := range []string{"completo, rapporto 0, sotto il minimo 1", "resta a seminare fino al minimo", "poi il motore lo toglie con i file"} {
		if !strings.Contains(note, want) {
			t.Errorf("note %q lacks %q", note, want)
		}
	}
	res, err := a.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Retired) != 1 || len(res.Removed) != 0 {
		t.Errorf("result = retired %v, removed %v", res.Retired, res.Removed)
	}
	if tor := a.waitRole(t, old, func(download.Torrent) bool { return true }); tor.Role != download.RoleRetiring {
		t.Errorf("role of the replaced torrent = %s, want retiring", tor.Role)
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DownloadDir, liveName)); err != nil {
		t.Errorf("files of the replaced torrent: %v, want on the disk", err)
	}
	gs := a.grabs(t)
	if len(gs) != 2 || gs[0].State != store.GrabReplaced || !strings.Contains(gs[0].Note, "resta a seminare fino al minimo") {
		t.Errorf("grabs = %+v", gs)
	}
	line := logLine(logs.String(), "replaced torrent left to seed to the minimum ratio")
	if n := strings.Count(line, " ratio="); n != 1 {
		t.Errorf("ratio %d times in the log line %q, want once", n, line)
	}
	for _, want := range []string{"ratio=0", "minimum=1", "complete=true", "retired=true"} {
		if !strings.Contains(line, want) {
			t.Errorf("log %q lacks %s", line, want)
		}
	}
	if text := strings.Join(view.AdoptOutcomeText(plan, res), "\n"); !strings.Contains(text, "resta a seminare fino al minimo di rapporto") {
		t.Errorf("outcome = %s", text)
	}
}

// Removed now, only on the explicit choice: it goes with its files, the
// plan and the log say it was below the minimum.
func TestReplaceBelowTheMinimumRemovedOnlyByChoice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, old, newer, logs := replaceSetup(t)
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: newer, Replace: true, ForceNow: true})
	if err != nil {
		t.Fatal(err)
	}
	if rp := plan.Replaces[0]; rp.Seed.Retire || !rp.Files || !strings.Contains(rp.Note, "tolto subito, come scelto") {
		t.Fatalf("replace = %+v", rp)
	}
	res, err := a.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || len(res.Retired) != 0 {
		t.Errorf("result = removed %v, retired %v", res.Removed, res.Retired)
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DownloadDir, liveName)); !os.IsNotExist(err) {
		t.Errorf("files of the replaced torrent: %v, want removed", err)
	}
	ts, _ := a.eng.ListAll(ctx)
	for _, tor := range ts {
		if tor.Has(old) {
			t.Errorf("the replaced torrent is still there: %+v", tor)
		}
	}
	line := logLine(logs.String(), "replaced torrent removed")
	if n := strings.Count(line, " ratio="); n != 1 {
		t.Errorf("ratio %d times in the log line %q, want once", n, line)
	}
	for _, want := range []string{"ratio=0", "minimum=1", "delete_files=true"} {
		if !strings.Contains(line, want) {
			t.Errorf("log %q lacks %s", line, want)
		}
	}
}

// The decision is what is confirmed: if it is not the same at the yes (the
// torrent replaced is gone meanwhile), nothing happens.
func TestReplaceDecisionChangedBeforeTheYes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, old, newer, _ := replaceSetup(t)
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Hash: newer, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	a.waitChecked(t, old)
	if err := a.eng.Remove(ctx, old, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.Adopt(ctx, plan); !errors.Is(err, requests.ErrAdoptChanged) {
		t.Errorf("confirmation = %v, want ErrAdoptChanged", err)
	}
	if gs := a.grabs(t); len(gs) != 1 || gs[0].State != store.GrabCompleted {
		t.Errorf("grabs = %+v, want as before", gs)
	}
}

// logLine is the line of the log with the message.
func logLine(log, msg string) string {
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, `msg="`+msg+`"`) {
			return l
		}
	}
	return ""
}
