package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/view"
)

// ofTheRequest makes a torrent of the engine one of the requests, the
// download of the request of the env.
func (a *adoptEnv) ofTheRequest(t *testing.T, hash string, state store.GrabState) {
	t.Helper()
	if err := a.eng.Adopt(context.Background(), hash); err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.AddGrab(context.Background(), store.Grab{RequestID: a.req.ID, ReleaseID: "adopted:" + hash, InfoHash: hash, Title: "t",
		Method: requests.MethodAdopted, State: state}); err != nil {
		t.Fatal(err)
	}
}

func (a *adoptEnv) deleter(below requests.BelowMinimum) *requests.Deleter {
	d := NewDeleterWith(a.cfg, a.st, requests.DeleteAll, a.eng, slog.New(slog.DiscardHandler))
	d.BelowMinimum = below
	return d
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// «Elimina tutto» of a request whose torrent is complete and below the
// minimum, with the real engine: by default it seeds on to the minimum
// (retiring), its files on the disk, and the plan says why (the hardlink,
// the warning); by choice it goes now with its files.
func TestDeleteBelowTheMinimumWithTheEngine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, below := range []requests.BelowMinimum{requests.RetireInBackground, requests.RemoveNow} {
		a := newAdoptEnv(t)
		hash := a.addByHand(t)
		// At 100% the torrent may be checked still for a moment, and the
		// plan then waits for the end of the check.
		a.waitChecked(t, hash)
		a.ofTheRequest(t, hash, store.GrabCompleted)
		d := a.deleter(below)
		plan, err := d.Plan(ctx, a.req.ID, requests.DeleteAll)
		if err != nil {
			t.Fatal(err)
		}
		tp := plan.Torrents[0]
		text := view.DeletePlanText(plan)
		var all []string
		for _, sec := range text.Sections {
			all = append(all, sec.Title)
			all = append(all, sec.Lines...)
			all = append(all, sec.Live...)
		}
		joined := strings.Join(all, "\n")
		if below == requests.RetireInBackground {
			if !tp.Retire || tp.Remove {
				t.Fatalf("plan by default = %+v, want it left to seed", tp)
			}
			for _, want := range []string{"è sotto il minimo: resta e continua a condividere", "con l'hardlink, dalla libreria si toglie solo il collegamento",
				"se nessuno lo scarica, può restare a lungo", "rapporto attuale 0, minimo 1"} {
				if !strings.Contains(joined, want) {
					t.Errorf("plan lacks %q:\n%s", want, joined)
				}
			}
		} else if tp.Retire || !tp.Remove || !tp.DeleteFiles || !strings.Contains(joined, "rimozione forzata subito") {
			t.Fatalf("plan by choice = %+v\n%s", tp, joined)
		}
		out, err := d.Execute(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		film := filepath.Join(a.cfg.DownloadDir, filmName)
		tor := download.Torrent{}
		ts, _ := a.eng.ListAll(ctx)
		for _, x := range ts {
			if x.Has(hash) {
				tor = x
			}
		}
		if below == requests.RetireInBackground {
			if !out.Torrents[0].Retired || tor.Role != download.RoleRetiring || !exists(film) {
				t.Errorf("by default: outcome %+v, role %q, files there %v; want retiring with its files", out.Torrents[0], tor.Role, exists(film))
			}
		} else if !out.Torrents[0].Removed || tor.Hash != "" || exists(film) {
			t.Errorf("by choice: outcome %+v, torrent %+v, files there %v; want gone with its files", out.Torrents[0], tor, exists(film))
		}
	}
}

// Not complete, it goes at once, whatever the choice. A second torrent in
// the same folder is refused by the engine since the check of the places
// (ErrFilesTaken, 17 November): no other torrent has the files, so they go
// with the torrent removed by force. (Files another torrent has stay: the
// plan "li usa anche" is tested with fakes in internal/requests.)
func TestDeleteNotCompleteAndSharedWithTheEngine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdoptEnv(t)
	hash, _ := a.addWithoutData(t, "Incompleto")
	a.ofTheRequest(t, hash, store.GrabDownloading)
	plan, err := a.deleter(requests.RetireInBackground).Plan(ctx, a.req.ID, requests.DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := plan.Torrents[0]; tp.Retire || !tp.Remove || tp.Complete {
		t.Fatalf("plan of a torrent not complete = %+v, want it removed now", tp)
	}

	b := newAdoptEnv(t)
	shared := b.addByHand(t)
	b.ofTheRequest(t, shared, store.GrabCompleted)
	other := dotTorrentOf(t, filepath.Join(b.cfg.DownloadDir, filmName), 512<<10) // the same folder, by hand
	if err := b.eng.AddManual(ctx, download.AddOptions{Files: []download.TorrentFile{{Name: "other.torrent", Data: other}}}); !errors.Is(err, download.ErrFilesTaken) {
		t.Fatalf("second in the same folder = %v, want ErrFilesTaken", err)
	}
	plan, err = b.deleter(requests.RemoveNow).Plan(ctx, b.req.ID, requests.DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if tp := plan.Torrents[0]; !tp.Remove || !tp.DeleteFiles || strings.Contains(tp.Note, "li usa anche il torrent") {
		t.Fatalf("plan = %+v, want removed with its files", tp)
	}
	if _, err := b.deleter(requests.RemoveNow).Execute(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(b.cfg.DownloadDir, filmName)) {
		t.Error("the files stayed, though no other torrent has them")
	}
	if ts, _ := b.eng.ListAll(ctx); len(ts) != 0 {
		t.Errorf("torrents left = %+v, want none", ts)
	}
}

// The decision is what is confirmed: a torrent not complete at the plan
// (removed now) that completes before the yes (it would seed on) changes
// it: ErrDeleteChanged, nothing removed.
func TestDeleteDecisionChangedWithTheEngine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a := newAdoptEnv(t)
	hash, data := a.addWithoutData(t, "Completa dopo")
	a.ofTheRequest(t, hash, store.GrabDownloading)
	d := a.deleter(requests.RetireInBackground)
	plan, err := d.Plan(ctx, a.req.ID, requests.DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Torrents[0].Retire {
		t.Fatal("a torrent not complete planned to seed on")
	}
	// The data come: complete, below the minimum.
	path := filepath.Join(a.cfg.DownloadDir, "Completa dopo", "film.mkv")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Written aside and renamed: the first check of the add may still be
	// reading, and the mmap storage of the tests keeps the mapping of a file
	// read half written, short for good.
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
	if err := a.eng.Recheck(ctx, hash); err != nil {
		t.Fatal(err)
	}
	a.waitRole(t, hash, func(tor download.Torrent) bool { return tor.Progress == 1 })
	// At 100% the check may not be over yet (Execute refuses a torrent
	// being checked): what is confirmed is a torrent complete and checked.
	a.waitChecked(t, hash)
	if _, err := d.Execute(ctx, plan); !errors.Is(err, requests.ErrDeleteChanged) {
		t.Fatalf("Execute = %v, want ErrDeleteChanged", err)
	}
	if ts, _ := a.eng.ListAll(ctx); len(ts) != 1 || ts[0].Role != download.RoleManaged {
		t.Errorf("torrents = %+v, want it untouched", ts)
	}
}

// addWithoutData adds by hand the .torrent of a folder with one film whose
// data are not on the disk; it returns the hash and the data.
func (a *adoptEnv) addWithoutData(t *testing.T, name string) (string, []byte) {
	t.Helper()
	tmp := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 1<<20)
	rand.Read(data)
	if err := os.WriteFile(filepath.Join(tmp, "film.mkv"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 256 << 10}
	if err := info.BuildFromFilePath(tmp); err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{}
	var err error
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	if err := a.eng.AddManual(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Name: name + ".torrent", Data: buf.Bytes()}}}); err != nil {
		t.Fatal(err)
	}
	hash := mi.HashInfoBytes().HexString()
	a.waitRole(t, hash, func(tor download.Torrent) bool { return tor.Size > 0 })
	return hash, data
}

// addTorrentOf adds by hand a .torrent of a folder already in the folder of
// the downloads, with pieces of the length given, once checked.
// dotTorrentOf is a .torrent of the folder dir already on the disk.
func dotTorrentOf(t *testing.T, dir string, pieceLength int64) []byte {
	t.Helper()
	info := metainfo.Info{PieceLength: pieceLength}
	if err := info.BuildFromFilePath(dir); err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{}
	var err error
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
