package web

import (
	"errors"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// engineLister is the fake downloader named as the embedded engine.
type engineLister struct{ *fakeLister }

func (engineLister) Label() string { return "il motore integrato" }
func (engineLister) Kind() string  { return "embedded" }

// The panel of a request says where it stands in one status (R11, 30
// November): no badge, no phase of the search, no line of the downloads and
// no note of where their numbers come from; the bar with the speed stays.
// With the saved data it ends with «· qBittorrent offline» or «· motore
// offline».
func TestPanelShowsOneStatus(t *testing.T) {
	e := newEnv(t)
	r := e.addMovie()
	g := e.addGrab(r, hash40("a"), store.GrabDownloading, .3)
	e.lister.torrents = []download.Torrent{{Hash: g.InfoHash, State: download.StateActive, Progress: .42, DLSpeed: 4_200_000, ETA: 720}}
	panel := e.panelOf(r)
	for _, part := range []string{`<p class="pstate pframe k-downloading">In download 42%, 4,0 MiB/s, tra 12 min</p>`, `class="dlbar`} {
		if !strings.Contains(panel, part) {
			t.Errorf("the panel has no %q:\n%s", part, panel)
		}
	}
	for _, part := range []string{`class="badge`, "ricerca conclusa", "completata", `class="dlline"`, "letto da", "dato salvato"} {
		if strings.Contains(panel, part) {
			t.Errorf("the panel still has %q", part)
		}
	}
	// qBittorrent does not answer: the saved data, said in the status.
	e.lister.err = svcerr.New("qBittorrent", svcerr.Unreachable, errors.New("refused"))
	e.now = e.now.Add(10e9) // past the reading kept
	panel = e.panelOf(r)
	if !strings.Contains(panel, `<p class="pstate pframe k-downloading">In download 30% · qBittorrent offline</p>`) {
		t.Errorf("qBittorrent down, the panel:\n%s", panel)
	}

	// The embedded engine that is not read: «motore».
	f := newEnvWith(t, func(o *Options) { o.Torrents = engineLister{&fakeLister{err: errors.New("closed")}} })
	r = f.addMovie()
	f.addGrab(r, hash40("b"), store.GrabDownloading, .3)
	if panel := f.panelOf(r); !strings.Contains(panel, `<p class="pstate pframe k-downloading">In download 30% · motore offline</p>`) {
		t.Errorf("the engine not read, the panel:\n%s", panel)
	}
}
