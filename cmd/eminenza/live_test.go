package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/qbt"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// liveSetup makes a movie request with one grab that the monitor saved at the
// given progress (state downloading), and a fake qBittorrent that now has the
// torrent at liveProgress.
func liveSetup(t *testing.T, savedProgress, liveProgress float64) (*fakeQBT, string) {
	t.Helper()
	hash := strings.Repeat("a", 40)
	f := &fakeQBT{torrents: []qbt.Torrent{{Hash: hash, Name: "Rosa", Category: "eminenza", State: "downloading", Progress: liveProgress, Size: 4 << 30}}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("QBT_URL", srv.URL)
	t.Setenv("QBT_CATEGORY", "eminenza")
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	r, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, ReleaseID: hash, InfoHash: hash, Title: "Rosa.1080p", Method: "torrent"})
	if err != nil {
		t.Fatal(err)
	}
	g.State, g.Progress = store.GrabDownloading, savedProgress
	if err := st.UpdateGrab(ctx, g); err != nil {
		t.Fatal(err)
	}
	st.SetItem(ctx, r.ID, 0, 0, store.StateSent, "")
	return f, hash
}

// snapshot is everything a read-only command must leave as it found it.
type snapshot struct {
	Grabs  []store.Grab
	Items  []store.Item
	Events []store.Event
}

func dbSnapshot(t *testing.T) snapshot {
	t.Helper()
	st, err := store.Open(filepath.Join(strings.TrimSpace(envDataDir()), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	var s snapshot
	rs, _ := st.Requests(ctx)
	for _, r := range rs {
		g, _ := st.Grabs(ctx, r.ID)
		i, _ := st.Items(ctx, r.ID)
		e, _ := st.Events(ctx, r.ID)
		s.Grabs, s.Items, s.Events = append(s.Grabs, g...), append(s.Items, i...), append(s.Events, e...)
	}
	return s
}

func envDataDir() string { return strings.TrimSpace(os.Getenv("DATA_DIR")) }

func runCmd(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := runRequest(args, &out, &out); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

// show and list read the state qBittorrent has now, not the last value the
// monitor saved, and write nothing.
func TestShowAndListUseLiveStateAndWriteNothing(t *testing.T) {
	f, _ := liveSetup(t, 0.24, 0.31)
	now := time.Date(2026, 10, 27, 18, 41, 0, 0, time.Local)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })
	before := dbSnapshot(t)

	show := runCmd(t, "show", "1")
	for _, want := range []string{"Download: 31% (letto da qBittorrent alle 18:41)", "download: in download, 31% (letto da qBittorrent alle 18:41)"} {
		if !strings.Contains(show, want) {
			t.Errorf("show lacks %q:\n%s", want, show)
		}
	}
	if strings.Contains(show, "24%") {
		t.Errorf("show still has the saved value:\n%s", show)
	}
	list := runCmd(t, "list")
	if !strings.Contains(list, "download 31%") || strings.Contains(list, "24%") || strings.Contains(list, "dato delle") ||
		!strings.Contains(list, "Download letti da qBittorrent alle 18:41.") {
		t.Errorf("list:\n%s", list)
	}
	if f.lists != 2 {
		t.Errorf("qBittorrent listed %d times for two commands, want one call each", f.lists)
	}
	if after := dbSnapshot(t); !reflect.DeepEqual(before, after) {
		t.Errorf("a read-only command changed the database:\nbefore %+v\nafter  %+v", before, after)
	}
	if len(f.added) != 0 || len(f.deletes) != 0 {
		t.Errorf("qBittorrent changed: added %v, deletes %v", f.added, f.deletes)
	}
}

// Live, a completed torrent is shown completed and a "missing" grab whose
// torrent is back is shown downloading; the database keeps what the monitor
// wrote, and a torrent that is not in the list is not marked missing.
func TestShowLiveDoesNotDecideForTheMonitor(t *testing.T) {
	f, hash := liveSetup(t, 0.5, 1)
	before := dbSnapshot(t)
	if out := runCmd(t, "list"); !strings.Contains(out, "scaricato, da importare") {
		t.Errorf("complete in qBittorrent, not imported yet:\n%s", out)
	}
	if after := dbSnapshot(t); !reflect.DeepEqual(before, after) {
		t.Errorf("database changed: %+v", after)
	}

	// The torrent is gone from the list: the saved value stays, nothing is marked.
	f.torrents = nil
	out := runCmd(t, "show", "1")
	if !strings.Contains(out, "download: in download, 50%") || strings.Contains(out, "scomparso") || strings.Contains(out, "non più in qBittorrent") {
		t.Errorf("torrent not in the list:\n%s", out)
	}
	if after := dbSnapshot(t); !reflect.DeepEqual(before, after) || after.Grabs[0].InfoHash != hash {
		t.Errorf("database changed: %+v", after)
	}
}

// If qBittorrent does not answer, the saved value is shown with the time of
// the last check, in the header and in the list.
func TestShowAndListWhenQBittorrentDoesNotAnswer(t *testing.T) {
	liveSetup(t, 0.24, 0.31)
	dead := httptest.NewServer(nil)
	dead.Close()
	t.Setenv("QBT_URL", dead.URL)
	before := dbSnapshot(t)
	at := before.Grabs[0].CheckedAt.In(time.Local).Format("15:04")

	show := runCmd(t, "show", "1")
	for _, want := range []string{"Download: 24% (dato salvato delle " + at + ", qBittorrent non risponde)", "download: in download, 24% (controllato il "} {
		if !strings.Contains(show, want) {
			t.Errorf("show lacks %q:\n%s", want, show)
		}
	}
	list := runCmd(t, "list")
	if !strings.Contains(list, "download 24%, dato delle "+at) || !strings.Contains(list, "qBittorrent non risponde") {
		t.Errorf("list:\n%s", list)
	}
	if after := dbSnapshot(t); !reflect.DeepEqual(before, after) {
		t.Error("database changed")
	}
}

// With nothing pending qBittorrent is not asked, and nothing is said about
// the age of the data.
func TestListDoesNotAskQBittorrentWithoutPendingDownloads(t *testing.T) {
	f, _ := liveSetup(t, 1, 1)
	st, _ := store.Open(filepath.Join(envDataDir(), "eminenza.db"))
	gs, _ := st.Grabs(context.Background(), 1)
	gs[0].State = store.GrabImported
	st.UpdateGrab(context.Background(), gs[0])
	st.Close()
	out := runCmd(t, "list")
	if f.lists != 0 || strings.Contains(out, "qBittorrent") || !strings.Contains(out, "importato") {
		t.Errorf("calls %d, output:\n%s", f.lists, out)
	}
}

// One read for the whole list, however many requests.
func TestListReadsQBittorrentOnce(t *testing.T) {
	f, _ := liveSetup(t, 0.1, 0.2)
	st, _ := store.Open(filepath.Join(envDataDir(), "eminenza.db"))
	for i := 2; i <= 4; i++ {
		h := strings.Repeat(fmt.Sprint(i), 40)
		r, _, _ := st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: i, Title: fmt.Sprint("Film ", i)}, []store.Item{{}})
		st.AddGrab(context.Background(), store.Grab{RequestID: r.ID, ReleaseID: h, InfoHash: h, Title: "x", Method: "torrent"})
		f.torrents = append(f.torrents, qbt.Torrent{Hash: h, Category: "eminenza", State: "downloading", Progress: 0.4})
	}
	st.Close()
	out := runCmd(t, "list")
	if f.lists != 1 || strings.Count(out, "download 40%") != 3 || !strings.Contains(out, "download 20%") {
		t.Errorf("calls %d, output:\n%s", f.lists, out)
	}
}

// The same number everywhere: the percentage is rounded, not cut, in the
// header, the line of the download, the list, the monitor and the orphans.
func TestPercentIsRoundedEverywhere(t *testing.T) {
	for _, c := range []struct {
		progress float64
		want     int
	}{{0.2351, 24}, {0.2349, 23}, {0.994, 99}, {0.996, 100}, {0, 0}, {1, 100}, {0.005, 1}} {
		if got := view.Percent(c.progress); got != c.want {
			t.Errorf("view.Percent(%v) = %d, want %d", c.progress, got, c.want)
		}
	}

	liveSetup(t, 0.2351, 0.2351)
	dead := httptest.NewServer(nil)
	dead.Close()
	t.Setenv("QBT_URL", dead.URL)
	show := runCmd(t, "show", "1")
	list := runCmd(t, "list")
	for name, out := range map[string]string{"show": show, "list": list} {
		if strings.Contains(out, "23%") || strings.Count(out, "24%") == 0 {
			t.Errorf("%s:\n%s", name, out)
		}
	}
	if strings.Count(show, "24%") != 2 { // the header and the line of the download
		t.Errorf("show:\n%s", show)
	}

	var mon, orph bytes.Buffer
	st, _ := store.Open(filepath.Join(envDataDir(), "eminenza.db"))
	gs, _ := st.Grabs(context.Background(), 1)
	printCheckReport(context.Background(), &mon, st, requests.CheckReport{Checks: []requests.Check{{Grab: gs[0], Action: "in download"}}}, true)
	st.Close()
	printOrphans(&orph, []requests.Orphan{{Torrent: download.Torrent{Hash: strings.Repeat("c", 40), Name: "O", Progress: 0.2351}}})
	if !strings.Contains(mon.String(), "24%") || strings.Contains(mon.String(), "23%") || !strings.Contains(orph.String(), "24%") {
		t.Errorf("monitor:\n%s\norphans:\n%s", mon.String(), orph.String())
	}
}
