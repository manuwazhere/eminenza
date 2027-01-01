//go:build linux

package main

import (
	"bytes"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// packOf is oneFile for a folder with these files, all in one piece.
func packOf(folder string, names []string, data [][]byte, tracker string) (meta []byte, hash string) {
	files := ""
	for i, n := range names {
		files += fmt.Sprintf("d6:lengthi%de4:pathl%d:%see", len(data[i]), len(n), n)
	}
	sum := sha1.Sum(bytes.Join(data, nil))
	info := fmt.Sprintf("d5:filesl%se4:name%d:%s12:piece lengthi65536e6:pieces20:%se", files, len(folder), folder, sum[:])
	h := sha1.Sum([]byte(info))
	return fmt.Appendf(nil, "d8:announce%d:%s4:info%se", len(tracker), tracker, info), hex.EncodeToString(h[:])
}

// The whole way with the program itself: a copy, every film and every episode
// lost with their downloads, the restore, «Riprendi» with what is missing, the
// data from a seeder of this machine, and the library is whole again, each file a
// hardlink; the counts of what was sent stay and nothing is searched. Before it,
// «Scarica di nuovo» alone is what it was: among the downloads, not in the library.
func TestTheWholeLibraryBackFromItsTorrents(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	h := newHome(t, root)
	h.env = append(h.env, "MONITOR_ACTIVE_SECONDS=5")

	// The seeder has the film of home and a pack of two episodes.
	var peer string
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "d8:intervali60e5:peers6:%se", peer)
	}))
	defer tracker.Close()
	announce := tracker.URL + "/announce"
	film := bytes.Repeat([]byte("film "), 2000)
	eps := [][]byte{bytes.Repeat([]byte("prima "), 1500), bytes.Repeat([]byte("seconda "), 1700)}
	names := []string{"Serie.S01E01.mkv", "Serie.S01E02.mkv"}
	filmMeta, filmHash := oneFile("Uno.mkv", film, announce)
	packMeta, packHash := packOf("Serie.S01", names, eps, announce)
	if filmHash != h.whole {
		t.Fatal("not the film of home")
	}
	seeds := t.TempDir()
	ok(t, os.WriteFile(seeds+"/Uno.mkv", film, 0o644), os.Mkdir(seeds+"/Serie.S01", 0o755))
	ok(t, os.MkdirAll(h.media+"/scarica/Serie.S01", 0o755), os.MkdirAll(h.media+"/serie/Serie/Stagione 01", 0o755))
	for i, n := range names {
		ok(t, os.WriteFile(seeds+"/Serie.S01/"+n, eps[i], 0o644), os.WriteFile(h.media+"/scarica/Serie.S01/"+n, eps[i], 0o644),
			os.Link(h.media+"/scarica/Serie.S01/"+n, h.media+"/serie/Serie/Stagione 01/"+n))
	}
	seedDB, err := store.Open(filepath.Join(t.TempDir(), store.DBFile))
	ok(t, err)
	defer seedDB.Close()
	seeder, err := embedded.New(embedded.Config{DownloadDir: seeds, StateDir: t.TempDir(), Bind: "127.0.0.1", DNS: "127.0.0.1:1", Offline: true, DB: seedDB})
	ok(t, err)
	defer seeder.Close()
	for _, m := range [][]byte{filmMeta, packMeta} {
		ok(t, seeder.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: m}}}))
	}
	for _, a := range seeder.ListenAddrs() {
		if a, is := a.(*net.TCPAddr); is {
			peer = string([]byte{127, 0, 0, 1, byte(a.Port >> 8), byte(a.Port)})
		}
	}

	// The installation: the same torrents, complete, in the library.
	data := filepath.Join(root, "data")
	st, err := store.Open(store.DBPath(data))
	ok(t, err)
	now := time.Now()
	show, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 3, Title: "Serie", Year: 2003}, []store.Item{{Season: 1}})
	ok(t, err)
	ok(t, st.ReplaceSeason(ctx, show.ID, 1, now.AddDate(-1, 0, 0), []store.Episode{{Season: 1, Episode: 1, AirDate: now.AddDate(-1, 0, 0)}, {Season: 1, Episode: 2, AirDate: now.AddDate(-1, 0, 0)}}, now),
		st.SetItem(ctx, show.ID, 1, 0, store.StateSent, ""), st.SetMeta(ctx, show.ID, "Serie", now.AddDate(-1, 0, 0), now))
	g, err := st.AddGrab(ctx, store.Grab{RequestID: show.ID, Season: 1, ReleaseID: packHash, InfoHash: packHash, Title: "Serie.S01.1080p.ITA", Method: "torrent"})
	ok(t, err)
	g.State, g.Progress = store.GrabImported, 1
	ok(t, st.UpdateGrab(ctx, g))
	for i, n := range names {
		ok(t, st.AddImport(ctx, store.Import{RequestID: show.ID, GrabID: g.ID, Season: 1, Episode: i + 1, Source: h.media + "/scarica/Serie.S01/" + n,
			Dest: h.media + "/serie/Serie/Stagione 01/" + n, Method: "hardlink", Size: int64(len(eps[i]))}))
	}
	ok(t, st.AddEngineTorrent(ctx, store.EngineTorrent{Hash: packHash, V1: packHash, Role: "managed", Metainfo: packMeta, ContentPath: h.media + "/scarica/Serie.S01", AddedAt: now}),
		st.OwnEngineTorrent(ctx, packHash, nil, "", now), st.Close())
	db, err := sql.Open("sqlite", store.DBPath(data))
	ok(t, err)
	_, err = db.Exec(`UPDATE engine_torrents SET metainfo = ? WHERE hash = ?`, filmMeta, filmHash)
	ok(t, err)
	_, err = db.Exec(`UPDATE engine_torrents SET trackers = ? WHERE hash IN (?, ?)`, `[["`+announce+`"]]`, filmHash, packHash)
	ok(t, err)
	_, err = db.Exec(`UPDATE engine_torrents SET complete_at = 5, uploaded = 70000, downloaded = ? WHERE hash = ?`, len(eps[0])+len(eps[1]), packHash)
	ok(t, err, db.Close())
	made := h.copied(t, root)

	media := []string{h.media + "/film/Uno (2001)/Uno.mkv", h.media + "/serie/Serie/Stagione 01/" + names[0], h.media + "/serie/Serie/Stagione 01/" + names[1]}
	source := []string{h.media + "/scarica/Uno.mkv", h.media + "/scarica/Serie.S01/" + names[0], h.media + "/scarica/Serie.S01/" + names[1]}
	lost := func() {
		for _, d := range []string{"/scarica", "/film", "/serie"} {
			ok(t, os.RemoveAll(h.media+d), os.Mkdir(h.media+d, 0o755))
		}
	}
	there := func(l []string) (n int) {
		for _, p := range l {
			if _, err := os.Stat(p); err == nil {
				n++
			}
		}
		return n
	}
	wait := func(s *pageSite, what string, is func() bool) {
		t.Helper()
		for end := time.Now().Add(60 * time.Second); !is(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("not in time: %s\n%s", what, s.stop())
			}
		}
	}

	// inside does by itself a part of what a button does, with the engine and the
	// service of the program on the data of an installation that is stopped.
	inside := func(t *testing.T, data string, do func(svc *requests.Service, copies *backup.Service)) {
		t.Helper()
		env := map[string]string{"DATA_DIR": data, "TORRENT_BIND": "127.0.0.1", "TORRENT_DNS": "127.0.0.1:1", "INDEXER_CATALOG_URL": "http://127.0.0.1:1", "TORRENT_UPNP": "false"}
		for _, e := range h.env {
			k, v, _ := strings.Cut(e, "=")
			env[k] = v
		}
		log := slog.New(slog.NewTextHandler(io.Discard, nil))
		st, err := store.OpenExisting(store.DBPath(data))
		ok(t, err)
		defer st.Close()
		setup, err := app.ReadSetup(ctx, func(k string) string { return env[k] }, st, true)
		ok(t, err)
		if !setup.Restored {
			t.Fatal("not restored")
		}
		dl, closeDL, err := app.OpenDownloader(setup.Config, st)
		ok(t, err)
		defer func() { ok(t, closeDL()) }()
		tc, err := newTMDB(setup.Config)
		ok(t, err)
		svc, _, err := app.NewServiceWith(setup.Config, st, tc, dl, log)
		ok(t, err)
		do(svc, app.NewBackup(setup, st, log))
	}
	restored := func(t *testing.T) (dir string) {
		t.Helper()
		lost()
		dir = t.TempDir()
		s := newSiteWith(t, dir, h.env[0])
		first := s.boot()
		s.restore(alone(t, made), "")
		s.restarted(first)
		s.stop()
		return dir
	}

	// whole: the three files are back, each a hardlink of the one downloaded.
	whole := func(t *testing.T, s *pageSite) {
		t.Helper()
		wait(s, "the library", func() bool { return there(media) == 3 })
		time.Sleep(time.Second)
		for i := range media {
			a, aerr := os.Stat(source[i])
			b, berr := os.Stat(media[i])
			if aerr != nil || berr != nil || !os.SameFile(a, b) {
				t.Errorf("%s: %v, %v", media[i], aerr, berr)
			}
		}
		if got, err := os.ReadFile(media[2]); err != nil || !bytes.Equal(got, eps[1]) {
			t.Errorf("other bytes: %v", err)
		}
	}
	const files = "impostazioni/copia/file"
	// planned goes to the plan by the link with these words, and has its form as
	// the browser sends it with the box ticked.
	planned := func(t *testing.T, s *pageSite, words, button string) url.Values {
		t.Helper()
		page := s.get("/impostazioni/copia")
		if !strings.Contains(page, `href="`+files+`">`+words+`</a>`) {
			t.Fatalf("no «%s»: %s", words, pageText(page))
		}
		page = s.get("/" + files)
		text := pageText(page)
		for _, w := range []string{"Mancano 3 file di 2 titoli.", "2 titoli: si riscarica lo stesso torrent", "non c'è nessuno dei file che dovrebbero esserci"} {
			if !strings.Contains(strings.ReplaceAll(text, "&#39;", "'"), w) {
				t.Errorf("no %q in %s", w, text)
			}
		}
		_, form, ok := strings.Cut(page, `<form method="post" action="`+files+`">`)
		form, _, _ = strings.Cut(form, "</form>")
		if !ok || !strings.Contains(form, ` type="submit">`+button+`</button>`) {
			t.Fatalf("no button «%s»: %s", button, page)
		}
		sent := url.Values{}
		for _, m := range regexp.MustCompile(`<input type="(?:hidden|checkbox)" name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(form, -1) {
			sent.Set(m[1], html.UnescapeString(m[2]))
		}
		return sent
	}
	with := func(form url.Values, name, value string) url.Values {
		out := maps.Clone(form)
		out.Set(name, value)
		return out
	}

	t.Run("riprendi e riscarica", func(t *testing.T) {
		asked := h.asked.Load()
		dir := restored(t)
		s := newSiteWith(t, dir, h.env...)
		const words = "Riprendi e riscarica quello che manca"
		form := planned(t, s, words, words)
		// Refused, by either of the two: it waits still.
		for name, f := range map[string]url.Values{"without the yes": with(form, "sicuro", ""), "another number": with(form, "mancano", "99"), "another plan": with(form, "piano", "x")} {
			if _, page, status := s.post("/"+files, f); status != http.StatusConflict || !strings.Contains(page, words) {
				t.Errorf("%s: %d %s", name, status, pageText(page))
			}
		}
		if n := there(source); n != 0 {
			t.Errorf("%d files came with nothing confirmed", n)
		}
		boot := s.boot()
		if at, page, _ := s.post("/"+files, form); at != "/impostazioni/riavvia/attesa" || !strings.Contains(page, `data-back="`+files+`?ripartita="`) {
			t.Fatalf("at %s: %s", at, pageText(page))
		}
		s.restarted(boot)
		whole(t, s)
		until(t, "nothing left to do", func() bool {
			return strings.Contains(s.get("/"+files), "✓ I 3 file della libreria ci sono tutti.")
		})
		s.stop()
		if n := h.asked.Load(); n != asked {
			t.Errorf("%d searches", n-asked)
		}
		rows := rowsOf(t, store.DBPath(s.data))
		if len(rows["grabs"]) != 2 || strings.Count(strings.Join(rows["grabs"], ""), "state=imported") != 2 || strings.Contains(strings.Join(rows["settings"], ""), "REFILL") {
			t.Errorf("grabs %q\nsettings %q", rows["grabs"], rows["settings"])
		}
		// What was sent stays; what was received is added to what was there.
		if l := strings.Join(rows["engine_torrents"], "\n"); !strings.Contains(l, "|uploaded=70000|") || !strings.Contains(l, fmt.Sprintf("|downloaded=%d|", 2*(len(eps[0])+len(eps[1])))) {
			t.Errorf("%s", l)
		}

		// Lost again, with no restore: from «Controlla i file della libreria».
		lost()
		s = newSiteWith(t, dir, h.env...)
		until(t, "the plan", func() bool { return strings.Contains(s.get("/"+files), "si riscarica lo stesso torrent") })
		form = planned(t, s, "Controlla i file della libreria", "Riscarica quello che manca")
		boot = s.boot()
		at, page, status := s.post("/"+files, form)
		if at != "/"+files || status != http.StatusOK || !strings.Contains(page, "onfermat") {
			t.Fatalf("at %s, %d: %s", at, status, pageText(page))
		}
		whole(t, s)
		if s.boot() != boot {
			t.Error("it restarted")
		}
		s.stop()
		if n := h.asked.Load(); n != asked {
			t.Errorf("%d searches the second time", n-asked)
		}
	})

	t.Run("riprendi, e scarica di nuovo dai download", func(t *testing.T) {
		dir := restored(t)
		inside(t, filepath.Join(dir, "data"), func(svc *requests.Service, copies *backup.Service) {
			p, err := svc.PlanRefill(ctx)
			ok(t, err)
			_, err = svc.StartRefill(ctx, p.Token, true) // a start that ended there, before the wait went
			ok(t, err)
			w, err := copies.Waits(ctx)
			ok(t, err, copies.Resume(ctx, w.Missing))
		})
		s := newSiteWith(t, dir, h.env...)
		s.get("/stato")
		time.Sleep(7 * time.Second) // two rounds
		if n := there(source); n != 0 {
			t.Errorf("%d files downloaded with «Riprendi» alone", n)
		}
		if _, body, status := s.post("/download/azione", url.Values{"azione": {"riscarica"}, "h": {filmHash, packHash}}); status != http.StatusOK || strings.Contains(body, "errors\":[\"") {
			t.Fatalf("%d %s", status, body)
		}
		wait(s, "the downloads", func() bool { return there(source) == 3 })
		time.Sleep(12 * time.Second)
		if n := there(media); n != 0 {
			t.Errorf("%d files in the library", n)
		}
		s.stop()
	})
}
