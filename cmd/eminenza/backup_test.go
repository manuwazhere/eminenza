//go:build linux

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/backup"
	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

const killAtEnv = "EMINENZA_TEST_KILL_AT"

func ok(t *testing.T, errs ...error) {
	t.Helper()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

// oneFile is a .torrent of a file with this content, whose tracker counts who
// asks for peers.
func oneFile(name string, data []byte, tracker string) (meta []byte, hash string) {
	sum := sha1.Sum(data)
	info := fmt.Sprintf("d6:lengthi%de4:name%d:%s12:piece lengthi65536e6:pieces20:%se", len(data), len(name), name, sum[:])
	h := sha1.Sum([]byte(info))
	return fmt.Appendf(nil, "d8:announce%d:%s4:info%se", len(tracker), tracker, info), hex.EncodeToString(h[:])
}

// home is an installation with a film in the library and its torrent complete, a
// download halfway, and a film still searched for, due now.
type home struct {
	media  string // scarica, film, serie
	copies string
	whole  string // the hash of the complete torrent
	half   string
	asked  *atomic.Int64 // searches of the indexers
	env    []string      // the same at every start: TMDB, the indexers
}

func newHome(t *testing.T, root string) *home {
	t.Helper()
	ctx := t.Context()
	tm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/2") {
			io.WriteString(w, `{"id":2,"title":"Due","original_title":"Due","original_language":"it","release_date":"2002-01-02","runtime":100}`)
			return
		}
		io.WriteString(w, `{"page":1,"total_pages":1,"results":[]}`)
	}))
	t.Cleanup(tm.Close)
	h := &home{media: root + "/media", copies: root + "/copie", asked: new(atomic.Int64)}
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/indexer":
			io.WriteString(w, `[{"id": 7, "name": "tracker", "enable": true, "protocol": "torrent"}]`)
		case r.URL.Query().Get("t") == "caps":
			io.WriteString(w, `<caps><searching><search available="yes" supportedParams="q"/><movie-search available="yes" supportedParams="q,imdbid"/></searching></caps>`)
		case strings.HasPrefix(r.URL.Path, "/7/api"):
			h.asked.Add(1)
			io.WriteString(w, `<rss><channel></channel></rss>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(px.Close)
	h.env = []string{tmdbEnv + "=" + tm.URL, "PROWLARR_URL=" + px.URL, "PROWLARR_API_KEY=p", "SEARCH_PAUSE=0"}
	film := bytes.Repeat([]byte("film "), 2000)
	for _, d := range []string{"scarica", "film/Uno (2001)", "serie"} {
		ok(t, os.MkdirAll(h.media+"/"+d, 0o755))
	}
	ok(t, os.MkdirAll(h.copies, 0o755), os.WriteFile(h.media+"/scarica/Uno.mkv", film, 0o644), os.Link(h.media+"/scarica/Uno.mkv", h.media+"/film/Uno (2001)/Uno.mkv"))

	st, err := store.Open(filepath.Join(root, "data", store.DBFile))
	ok(t, err)
	for k, v := range map[string]string{config.TMDBKey: savedKey, config.DownloaderKey: "embedded", config.IndexersKey: "prowlarr", config.DownloadDirKey: h.media + "/scarica",
		config.MoviesDirKey: h.media + "/film", config.TVDirKey: h.media + "/serie", config.BackupDirKey: h.copies, "TORRENT_MAX_ACTIVE": "4"} {
		ok(t, st.SetSetting(ctx, k, v))
	}
	now := time.Now().Truncate(time.Second)
	uno, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 1, Title: "Uno", Year: 2001}, []store.Item{{}})
	ok(t, err)
	due, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 2, Title: "Due", Year: 2002}, []store.Item{{}})
	ok(t, err)
	ok(t, st.SetItem(ctx, due.ID, 0, 0, store.StateNotFound, "niente"), st.SetMeta(ctx, due.ID, "Due", now.AddDate(-1, 0, 0), now), st.SetMeta(ctx, uno.ID, "Uno", now.AddDate(-1, 0, 0), now),
		st.SaveSchedule(ctx, store.Schedule{RequestID: due.ID, AirAt: now.AddDate(-1, 0, 0), AnchorAt: now.Add(-48 * time.Hour), NextAt: now.Add(48 * time.Hour), Attempts: 1, State: store.ScheduleActive}))
	var whole, half []byte
	whole, h.whole = oneFile("Uno.mkv", film, "http://127.0.0.1:1/announce")
	half, h.half = oneFile("Mezzo.mkv", []byte("mai arrivato"), "http://127.0.0.1:1/announce")
	g, err := st.AddGrab(ctx, store.Grab{RequestID: uno.ID, ReleaseID: h.whole, InfoHash: h.whole, Title: "Uno.2001.1080p.ITA", Method: "torrent"})
	ok(t, err)
	g.State, g.Progress = store.GrabImported, 1
	ok(t, st.UpdateGrab(ctx, g), st.SetItem(ctx, uno.ID, 0, 0, store.StateSent, ""),
		st.AddImport(ctx, store.Import{RequestID: uno.ID, GrabID: g.ID, Source: h.media + "/scarica/Uno.mkv", Dest: h.media + "/film/Uno (2001)/Uno.mkv", Method: "hardlink"}),
		st.AddEngineTorrent(ctx, store.EngineTorrent{Hash: h.whole, V1: h.whole, Role: "managed", Metainfo: whole, ContentPath: h.media + "/scarica/Uno.mkv", AddedAt: now}),
		st.AddEngineTorrent(ctx, store.EngineTorrent{Hash: h.half, V1: h.half, Role: "manual", Metainfo: half, ContentPath: h.media + "/scarica/Mezzo.mkv", AddedAt: now}),
		st.OwnEngineTorrent(ctx, h.whole, nil, "", now), st.OwnEngineTorrent(ctx, h.half, nil, "", now), st.Close())
	h.query(t, root+"/data", `UPDATE engine_torrents SET complete_at = 5 WHERE hash = '`+h.whole+`'`)
	return h
}

func (h *home) query(t *testing.T, data, q string) {
	t.Helper()
	db, err := sql.Open("sqlite", store.DBPath(data))
	ok(t, err)
	defer db.Close()
	_, err = db.Exec(q)
	ok(t, err)
}

// copied runs the installation until it has made its copy, and gives its name.
func (h *home) copied(t *testing.T, root string) string {
	t.Helper()
	s := newSiteWith(t, root, h.env...)
	var name string
	until(t, "a copy", func() bool {
		l, _ := filepath.Glob(h.copies + "/eminenza-*.tar.gz")
		if len(l) > 0 {
			name = l[0]
		}
		return name != ""
	})
	if page := s.get("/impostazioni/copia"); !strings.Contains(page, "Ultima copia</dt><dd>alle ") || strings.Contains(page, "Dopo il ripristino") {
		t.Errorf("the page of the copies: %s", pageText(page))
	}
	if page := s.get("/stato"); !strings.Contains(page, "<dt>Copia di sicurezza</dt><dd>alle ") || strings.Contains(page, "vengono da una copia") {
		t.Errorf("Stato: %s", pageText(page))
	}
	s.stop()
	if b, err := os.ReadFile(h.copies + "/.eminenza-copie"); err != nil || len(b) == 0 {
		t.Errorf("no sign: %v", err)
	}
	return name
}

// alone is a folder with that copy only: an installation restored is another one
// and makes a copy of its own at once, the newest where the others are.
func alone(t *testing.T, copy string) string {
	t.Helper()
	dir := t.TempDir()
	b, err := os.ReadFile(copy)
	ok(t, err, os.WriteFile(filepath.Join(dir, filepath.Base(copy)), b, 0o600))
	return dir
}

// table are the rows of a query on the database of a copy or of a data folder.
func rowsOf(t *testing.T, path string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	ok(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	names, err := db.Query(`SELECT name FROM sqlite_schema WHERE type = 'table'`)
	ok(t, err)
	var tables []string
	for names.Next() {
		var n string
		ok(t, names.Scan(&n))
		tables = append(tables, n)
	}
	names.Close()
	out := map[string][]string{}
	for _, n := range tables {
		rows, err := db.Query(`SELECT * FROM ` + n)
		ok(t, err)
		cols, _ := rows.Columns()
		for rows.Next() {
			v := make([]any, len(cols))
			p := make([]any, len(cols))
			for i := range v {
				p[i] = &v[i]
			}
			ok(t, rows.Scan(p...))
			line := ""
			for i, c := range cols {
				if b, ok := v[i].([]byte); ok && len(b) > 60 {
					v[i] = fmt.Sprintf("%x", sha1.Sum(b)) // short, for a message
				}
				line += fmt.Sprintf("%s=%v|", c, v[i])
			}
			out[n] = append(out[n], line)
		}
		rows.Close()
		slices.Sort(out[n])
	}
	return out
}

func databaseOf(t *testing.T, copy string) string {
	t.Helper()
	f, err := os.Open(copy)
	ok(t, err)
	defer f.Close()
	z, err := gzip.NewReader(f)
	ok(t, err)
	for r := tar.NewReader(z); ; {
		e, err := r.Next()
		ok(t, err)
		if e.Name != store.DBFile {
			continue
		}
		p := filepath.Join(t.TempDir(), store.DBFile)
		b, err := io.ReadAll(r)
		ok(t, err, os.WriteFile(p, b, 0o600))
		return p
	}
}

// pageText is what a page says, for a message of a test.
func pageText(page string) string {
	_, m, _ := strings.Cut(page, "<main")
	m, _, _ = strings.Cut(m, "</main>")
	return strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(m, " ")), " ")
}

var hiddenField = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

func (s *pageSite) post(path string, form url.Values) (at, body string, status int) {
	s.t.Helper()
	resp, err := fresh.PostForm("http://"+s.addr+path, form)
	ok(s.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.Request.URL.Path, string(b), resp.StatusCode
}

// restore goes from the page of the first start to the confirmation, as a
// browser without scripts: with folders "" those of the copy stay.
func (s *pageSite) restore(copies, media string) {
	s.t.Helper()
	var folders map[string]string
	if media != "" {
		folders = map[string]string{config.DownloadDirKey: media + "/scarica", config.MoviesDirKey: media + "/film", config.TVDirKey: media + "/serie"}
	}
	s.restoreIn(copies, folders)
}

func (s *pageSite) restoreIn(copies string, folders map[string]string) {
	s.t.Helper()
	if at, page := s.where("/"); at != "/benvenuto" || !strings.Contains(page, `href="benvenuto/ripristina"`) {
		s.t.Fatalf("at %s: %s", at, pageText(page))
	}
	list := s.get("/benvenuto/ripristina?cartella=" + url.QueryEscape(copies))
	m := hiddenField.FindStringSubmatch(list)
	if m == nil {
		s.t.Fatalf("no copy: %s", pageText(list))
	}
	at, page, _ := s.post("/benvenuto/ripristina", url.Values{m[1]: {html.UnescapeString(m[2])}, "azione": {"apri"}})
	if at != "/benvenuto/ripristina/controllo" {
		s.t.Fatalf("at %s: %s", at, pageText(page))
	}
	form := url.Values{}
	if folders != nil {
		for k, d := range folders {
			ok(s.t, os.MkdirAll(d, 0o755))
			form.Set(k, d)
		}
		form.Set("azione", "controlla")
		_, page, _ = s.post("/benvenuto/ripristina/conferma", form)
	}
	for _, m := range regexp.MustCompile(`<input id="f-(\w+)" type="text" name="\w+" value="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	m = hiddenField.FindStringSubmatch(page)
	if m == nil || m[2] == "" || !strings.Contains(page, `value="conferma"`) {
		s.t.Fatalf("it cannot be confirmed: %s", pageText(page))
	}
	form.Set("azione", "conferma")
	form.Set("piano", "un altro")
	if _, page, status := s.post("/benvenuto/ripristina/conferma", form); status != http.StatusConflict || backup.Pending(s.data) {
		s.t.Fatalf("a plan not shown: %d %s", status, pageText(page))
	}
	form.Set("piano", m[2])
	if at, page, _ := s.post("/benvenuto/ripristina/conferma", form); at != "/benvenuto/attesa" {
		s.t.Fatalf("at %s: %s", at, pageText(page))
	}
}

// same compares the data of before with those now, row by row; change is what
// the restore does to a row.
func sameRows(t *testing.T, before, now map[string][]string, change func(string) string) {
	t.Helper()
	for n, l := range before {
		if n == "settings" {
			continue
		}
		want := make([]string, len(l))
		for i, x := range l {
			if n == "engine_torrents" && strings.Contains(x, "complete_at=0") {
				x = strings.ReplaceAll(x, "paused=0", "paused=1")
			}
			want[i] = change(x)
		}
		slices.Sort(want)
		if !slices.Equal(now[n], want) {
			t.Errorf("%s:\n now %q\nwant %q", n, now[n], want)
		}
	}
	if len(now) != len(before) {
		t.Errorf("%d tables, were %d", len(now), len(before))
	}
}

// A copy starts a new installation again, with the server itself: on the same
// folders and on others, with the files there and with none; nothing is
// searched for or downloaded until «Riprendi», nor after it for what is missing.
func TestANewInstallationFromACopy(t *testing.T) {
	root := t.TempDir()
	h := newHome(t, root)
	made := h.copied(t, root)
	before := rowsOf(t, databaseOf(t, made))
	due := `UPDATE search_schedule SET next_at = 1`

	for name, media := range map[string]string{"the same folders": "", "others, without the files": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			// The first start has the environment of a new installation: the
			// address of Prowlarr comes later.
			s := newSiteWith(t, dir, h.env[0])
			first := s.boot()
			s.restore(alone(t, made), media)
			s.restarted(first)
			if at, page := s.where("/stato"); at != "/stato" || !strings.Contains(page, "Hai ripristinato la copia del "+time.Now().Format("02/01/2006")+" alle ") && !strings.Contains(page, "I dati vengono da una copia di sicurezza") {
				t.Fatalf("at %s: %s", at, pageText(page))
			}
			log := s.stop()
			if strings.Contains(log, "leaves files behind") || strings.Contains(log, savedKey) || strings.Contains(log, "download monitor started") {
				t.Errorf("%s", log)
			}
			change, where := func(x string) string { return x }, h.media
			if media != "" {
				change, where = func(x string) string { return strings.ReplaceAll(x, h.media+"/", media+"/") }, media
			}
			sameRows(t, before, rowsOf(t, store.DBPath(s.data)), change)

			// Started again it still waits, with a search due.
			h.query(t, s.data, due)
			asked := h.asked.Load()
			s = newSiteWith(t, dir, h.env...)
			if page := s.get("/stato"); !strings.Contains(page, "in attesa dopo il ripristino") {
				t.Errorf("Stato: %s", pageText(page))
			}
			page := s.get("/impostazioni/copia")
			missing := "0"
			if media != "" {
				missing = "2"
				if !strings.Contains(page, "Mancano 2 file su 2") {
					t.Errorf("what is missing: %s", pageText(page))
				}
			}
			if !strings.Contains(page, "Hai ripristinato la copia del "+time.Now().Format("02/01/2006")+" alle ") {
				t.Errorf("which copy: %s", pageText(page))
			}
			if !strings.Contains(page, "Download a metà: 1.") || !strings.Contains(page, `name="mancano" value="`+missing+`"`) {
				t.Errorf("%s", pageText(page))
			}
			time.Sleep(1500 * time.Millisecond)
			if n := h.asked.Load(); n != asked {
				t.Errorf("%d searches while it waits", n-asked)
			}
			if _, _, status := s.post("/impostazioni/copia/riprendi", url.Values{"mancano": {"9"}}); status != http.StatusConflict {
				t.Errorf("another number: %d", status)
			}
			boot := s.boot()
			if at, page, _ := s.post("/impostazioni/copia/riprendi", url.Values{"mancano": {missing}}); at != "/impostazioni/riavvia/attesa" {
				t.Fatalf("at %s: %s", at, pageText(page))
			}
			s.restarted(boot)
			until(t, "the search that was due", func() bool { return h.asked.Load() > asked })
			if page := s.get("/"); strings.Contains(page, "vengono da una copia") {
				t.Error("the notice stays")
			}
			time.Sleep(time.Second)
			log = s.stop()
			if !strings.Contains(log, "download monitor started") {
				t.Errorf("%s", log)
			}
			after := rowsOf(t, store.DBPath(s.data))
			if len(after["engine_torrents"]) != 2 || len(after["grabs"]) != 1 || !strings.Contains(after["grabs"][0], "state=imported") || strings.Contains(strings.Join(after["engine_torrents"], ""), "refetch=1") {
				t.Errorf("torrents %q\ngrabs %q", after["engine_torrents"], after["grabs"])
			}
			if es, _ := os.ReadDir(where + "/scarica"); len(es) != map[bool]int{true: 1, false: 0}[media == ""] {
				t.Errorf("in the downloads: %v", es)
			}
		})
	}
}

// The torrents of deleted requests that seed to the minimum ratio, over it since
// before «Riprendi», on folders with other names: nothing goes and the page says
// how many they are; then the whole one goes with its file, and the one with
// another file of the same size in its place stays, and so does the file.
func TestTheRetiringOfACopy(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	h := newHome(t, root)
	st, err := store.Open(filepath.Join(root, "data", store.DBFile))
	ok(t, err)
	content := bytes.Repeat([]byte("via! "), 2000)
	now := time.Now().Truncate(time.Second)
	hash := map[string]string{}
	for _, n := range []string{"Via.mkv", "Cambiato.mkv"} {
		data, hs := oneFile(n, content, "http://127.0.0.1:1/announce")
		hash[n] = hs
		ok(t, os.WriteFile(h.media+"/scarica/"+n, content, 0o644), st.AddEngineTorrent(ctx, store.EngineTorrent{Hash: hs, V1: hs, Role: "retiring", Metainfo: data,
			ContentPath: h.media + "/scarica/" + n, AddedAt: now, CompleteAt: now, OwnedAt: now, Uploaded: 3 * int64(len(content))}))
	}
	ok(t, st.SetSetting(ctx, "SEED_RATIO_MIN", "9"), st.Close())
	made := alone(t, h.copied(t, root))
	media := t.TempDir()
	folders := map[string]string{config.DownloadDirKey: media + "/giù", config.MoviesDirKey: media + "/film", config.TVDirKey: media + "/serie"}
	other := bytes.Repeat([]byte("mio! "), 2000)
	ok(t, os.Rename(h.media+"/scarica", media+"/giù"), os.Rename(h.media+"/film", media+"/film"), os.WriteFile(media+"/giù/Cambiato.mkv", other, 0o644))

	dir := t.TempDir()
	s := newSiteWith(t, dir, h.env[0])
	first := s.boot()
	s.restoreIn(made, folders)
	s.restarted(first)
	s.stop()
	h.query(t, s.data, `UPDATE settings SET value = '1' WHERE key = 'SEED_RATIO_MIN'`)
	roles := func() string {
		all := strings.Join(rowsOf(t, store.DBPath(s.data))["engine_torrents"], "\n")
		out := ""
		for _, n := range []string{"Via.mkv", "Cambiato.mkv"} {
			_, row, _ := strings.Cut(all, "hash="+hash[n]+"|")
			row, _, _ = strings.Cut(row, "\n")
			_, role, _ := strings.Cut(row, "|role=")
			role, _, _ = strings.Cut(role, "|")
			out += role + " "
		}
		return out
	}
	s = newSiteWith(t, dir, h.env...)
	if page := pageText(s.get("/impostazioni/copia")); !strings.Contains(page, "2 torrent di richieste eliminate continuano a seminare fino al rapporto minimo, poi si tolgono da soli con i file.") {
		t.Errorf("the page: %s", page)
	}
	time.Sleep(4 * time.Second)
	if _, err := os.Stat(media + "/giù/Via.mkv"); err != nil || roles() != "retiring retiring " {
		t.Fatalf("before «Riprendi»: %v, %s", err, roles())
	}
	boot := s.boot()
	s.post("/impostazioni/copia/riprendi", url.Values{"mancano": {"0"}})
	s.restarted(boot)
	until(t, "the whole one gone", func() bool {
		_, err := os.Stat(media + "/giù/Via.mkv")
		return errors.Is(err, fs.ErrNotExist) && roles() == " retiring "
	})
	time.Sleep(3 * time.Second)
	if b, err := os.ReadFile(media + "/giù/Cambiato.mkv"); err != nil || !bytes.Equal(b, other) || roles() != " retiring " {
		t.Errorf("the changed one: %v, %s", err, roles())
	}
	s.stop()
}

// The same disk seen from another place, and the folders with other names, as
// the last one too: the library is whole, its links with it, and nothing is
// downloaded again. The folder of the copies of before is not there: that is
// said, and stops neither the start nor the other settings; the one moved here
// by hand, without its hidden file, is chosen in Impostazioni and that is all.
func TestACopyOnFoldersWithOtherNames(t *testing.T) {
	root := t.TempDir()
	h := newHome(t, root)
	made := alone(t, h.copied(t, root))
	now := t.TempDir()
	folders := map[string]string{config.DownloadDirKey: now + "/dati/download", config.MoviesDirKey: now + "/dati/film", config.TVDirKey: now + "/dati/serie tv"}
	ok(t, os.MkdirAll(now+"/dati", 0o755), os.Rename(h.media+"/scarica", now+"/dati/download"), os.Rename(h.media+"/film", now+"/dati/film"),
		os.Rename(h.media+"/serie", now+"/dati/serie tv"), os.RemoveAll(h.copies), os.RemoveAll(h.media))
	film, torrent := now+"/dati/film/Uno (2001)/Uno.mkv", now+"/dati/download/Uno.mkv"
	linked := func() bool {
		a, err := os.Stat(film)
		ok(t, err)
		b, err := os.Stat(torrent)
		ok(t, err)
		return os.SameFile(a, b)
	}
	before, err := os.Stat(torrent)
	ok(t, err)

	dir := t.TempDir()
	s := newSiteWith(t, dir, h.env[0])
	first := s.boot()
	s.restoreIn(made, folders)
	s.restarted(first)
	page := s.get("/impostazioni/copia")
	if !strings.Contains(page, `name="mancano" value="0"`) {
		t.Fatalf("files missing: %s", pageText(page))
	}
	boot := s.boot()
	s.post("/impostazioni/copia/riprendi", url.Values{"mancano": {"0"}})
	s.restarted(boot)
	if page := s.get("/stato"); !strings.Contains(page, "<strong>Copia di sicurezza</strong>: La cartella delle copie non c") {
		t.Errorf("the folder of the copies of before: %s", pageText(page))
	}
	if _, page, status := s.post("/impostazioni", url.Values{"SEED_RATIO_MIN": {"2"}, "era.SEED_RATIO_MIN": {"1"}, config.BackupDirKey: {h.copies}, "era.BACKUP_DIR": {h.copies}}); status != http.StatusOK {
		t.Errorf("another setting: %d %s", status, pageText(page))
	}
	if _, page, status := s.post("/impostazioni", url.Values{config.BackupDirKey: {made}, "era.BACKUP_DIR": {h.copies}}); status != http.StatusOK {
		t.Errorf("the folder moved here: %d %s", status, pageText(page))
	}
	until(t, "a copy beside the one of before", func() bool { l, _ := filepath.Glob(made + "/eminenza-*.tar.gz"); return len(l) == 2 })
	time.Sleep(time.Second)
	s.stop()
	after, err := os.Stat(torrent)
	ok(t, err)
	if !linked() || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Error("the file is not the one of before, with its link")
	}
	rows := rowsOf(t, store.DBPath(s.data))
	for table, want := range map[string]string{"imports": "dest=" + film + "|", "engine_torrents": "content_path=" + torrent + "|"} {
		if all := strings.Join(rows[table], "\n"); !strings.Contains(all, want) || strings.Contains(all, root) {
			t.Errorf("%s: %s", table, all)
		}
	}
	for _, x := range rows["engine_torrents"] {
		if strings.Contains(x, h.whole) && (strings.Contains(x, "complete_at=0") || !strings.Contains(x, "paused=0") || !strings.Contains(x, "refetch=0")) {
			t.Errorf("the complete torrent: %s", x)
		}
	}
}

// kill -9 of the server while it puts the copy in place: the next start ends
// the work, and until then no command opens a database.
func TestARestoreKilled(t *testing.T) {
	root := t.TempDir()
	h := newHome(t, root)
	made := h.copied(t, root)
	before := rowsOf(t, databaseOf(t, made))
	for _, step := range []string{"aside eminenza.db", "journal", "place eminenza.db", "done"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			s := newSiteWith(t, dir, h.env[0], killAtEnv+"="+step)
			s.restore(alone(t, made), "")
			_, log := s.ended()
			if st := s.cmd.ProcessState.Sys().(syscall.WaitStatus); !st.Signaled() || st.Signal() != syscall.SIGKILL {
				t.Fatalf("it ended with %v: %s", s.cmd.ProcessState, log)
			}
			if step != "done" {
				if release, err := app.LockCommand(s.data); !errors.Is(err, app.ErrRestorePending) {
					if err == nil {
						release()
					}
					t.Errorf("a command halfway: %v", err)
				}
			}
			s = newSiteWith(t, dir, h.env...)
			if at, _ := s.where("/stato"); at != "/stato" {
				t.Errorf("at %s", at)
			}
			s.stop()
			sameRows(t, before, rowsOf(t, store.DBPath(s.data)), func(x string) string { return x })
			if _, err := os.Stat(s.data + "/ripristino"); !os.IsNotExist(err) {
				t.Errorf("what was prepared is left: %v", err)
			}
			if l, _ := filepath.Glob(s.data + "/messi-da-parte/*/" + store.DBFile); len(l) != 1 {
				t.Errorf("the data of before: %q", l)
			}
		})
	}
}

// From the browser: whole, halfway, and a file that is something else. And from
// another site, or once the installation is done, nothing.
func TestACopyFromTheBrowser(t *testing.T) {
	root := t.TempDir()
	h := newHome(t, root)
	b, err := os.ReadFile(h.copied(t, root))
	ok(t, err)
	s := newSiteWith(t, t.TempDir(), h.env[0])
	s.get("/healthz")
	send := func(b []byte, cut int, head ...string) (*http.Response, string) {
		t.Helper()
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		p, _ := m.CreateFormFile("copia", "copia.tar.gz")
		p.Write(b)
		m.Close()
		r, _ := http.NewRequest("POST", "http://"+s.addr+"/benvenuto/ripristina/carica", bytes.NewReader(body.Bytes()[:body.Len()-cut]))
		r.Header.Set("Content-Type", m.FormDataContentType())
		for i := 0; i+1 < len(head); i += 2 {
			r.Header.Set(head[i], head[i+1])
		}
		resp, err := fresh.Do(r)
		ok(t, err)
		defer resp.Body.Close()
		page, _ := io.ReadAll(resp.Body)
		return resp, string(page)
	}
	if resp, _ := send(b, 0, "Origin", "http://altro.example"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("another site: %d", resp.StatusCode)
	}
	r, _ := http.NewRequest("POST", "http://"+s.addr+"/benvenuto/ripristina", strings.NewReader("azione=apri&percorso=/x"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Host = "altro.example"
	if resp, err := fresh.Do(r); err != nil || resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("another name: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}
	if resp, page := send([]byte("non una copia"), 0); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "non è una copia di Eminenza") {
		t.Errorf("something else: %d %s", resp.StatusCode, pageText(page))
	}
	if resp, page := send(b, len(b)/2); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "non è arrivato tutto") {
		t.Errorf("halfway: %d %s", resp.StatusCode, pageText(page))
	}
	if resp, page := send(b, 0); resp.Request.URL.Path != "/benvenuto/ripristina/controllo" || !strings.Contains(page, "2 film, 0 serie, 2 torrent") {
		t.Errorf("whole: %s %s", resp.Request.URL, pageText(page))
	}
	if log := s.stop(); strings.Contains(log, savedKey) {
		t.Error("the key is in the log")
	}
	s = newSiteWith(t, root, h.env...)
	s.get("/healthz")
	if resp, _ := send(b, 0); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an installation in use: %d", resp.StatusCode)
	}
	s.stop()
}

// The folder of the copies changed while serve runs, gone, and empty.
func TestTheFolderOfTheCopies(t *testing.T) {
	root := t.TempDir()
	h := newHome(t, root)
	h.query(t, root+"/data", `DELETE FROM settings WHERE key = 'BACKUP_DIR'`)
	s := newSiteWith(t, root, h.env...)
	if page := s.get("/impostazioni/copia"); !strings.Contains(page, "Le copie sono spente") {
		t.Errorf("off: %s", pageText(page))
	}
	_, page, _ := s.post("/impostazioni", url.Values{config.BackupDirKey: {h.copies}, "era.BACKUP_DIR": {""}})
	if !strings.Contains(page, "applicato subito: cartella delle copie") || strings.Contains(page, "Riavvia ora") {
		t.Errorf("chosen: %s", pageText(page))
	}
	copies := func() int { l, _ := filepath.Glob(h.copies + "/eminenza-*.tar.gz"); return len(l) }
	until(t, "a copy without a restart", func() bool { return copies() == 1 })
	for _, bad := range []string{s.data + "/copie", h.media + "/film/copie", h.media + "/scarica"} {
		if _, _, status := s.post("/impostazioni", url.Values{config.BackupDirKey: {bad}, "era.BACKUP_DIR": {h.copies}}); status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", bad, status)
		}
	}
	// The disk goes away: said, nothing made, and the other folders still change.
	ok(t, os.Rename(h.copies, root+"/via"))
	if _, page, _ := s.post("/impostazioni/copia/adesso", nil); !strings.Contains(page, "forse il disco è staccato") {
		t.Errorf("gone: %s", pageText(page))
	}
	if page := s.get("/stato"); !strings.Contains(page, "<strong>Copia di sicurezza</strong>: La cartella delle copie non c") {
		t.Errorf("Stato: %s", pageText(page))
	}
	if _, page, status := s.post("/impostazioni", url.Values{config.TVDirKey: {h.media + "/serie2"}, "era.TV_DIR": {h.media + "/serie"}, config.BackupDirKey: {h.copies}, "era.BACKUP_DIR": {h.copies}}); status != http.StatusUnprocessableEntity || strings.Count(page, "Questa cartella non c&#39;è") != 1 {
		t.Errorf("another folder: %d", status)
	}
	// The page looks at the folders as they are written: not at the one of the
	// copies, which has not changed, nor does it offer to make it.
	if _, look, _ := s.post("/impostazioni/cartelle", url.Values{config.TVDirKey: {h.media + "/serie"}, config.BackupDirKey: {h.copies}}); !strings.Contains(look, `"ok":true`) || !strings.Contains(look, `"mancano":[]`) {
		t.Errorf("the look at the folders: %s", look)
	}
	// The empty folder under the disk: the person says it is the right one.
	ok(t, os.Mkdir(h.copies, 0o755))
	if _, page, _ := s.post("/impostazioni/copia/adesso", nil); !strings.Contains(page, "È la cartella giusta") || !strings.Contains(page, "è vuota o non è quella di prima") || strings.Contains(page, "Si riprova da soli") || copies() != 0 {
		t.Errorf("no sign: %s", pageText(page))
	}
	if page := s.get("/stato"); !strings.Contains(page, `<a href="impostazioni/copia">Guarda le copie</a>`) {
		t.Errorf("Stato without the way to the copies: %s", pageText(page))
	}
	s.post("/impostazioni/copia/riconosci", nil)
	until(t, "a copy in the folder told", func() bool { return copies() == 1 })
	if os.Geteuid() != 0 {
		ok(t, os.Chmod(h.copies, 0))
		if _, page, _ := s.post("/impostazioni/copia/adesso", nil); !strings.Contains(page, "mancano i permessi") {
			t.Errorf("not readable: %s", pageText(page))
		}
		ok(t, os.Chmod(h.copies, 0o755))
	}
	s.stop()
}

// The rounds of the terminal wait too.
func TestTheRoundsOfTheTerminalAfterARestore(t *testing.T) {
	dir := migratedDir(t)
	st, err := store.Open(store.DBPath(dir))
	ok(t, err, st.SetSetting(t.Context(), config.RestoredMark, "2026-12-31T21:00:00Z"), st.Close())
	t.Setenv("DATA_DIR", dir)
	for name, f := range map[string]func([]string, io.Writer, io.Writer) error{"monitor": runMonitor, "schedule": runSchedule} {
		if err := f(nil, io.Discard, io.Discard); !errors.Is(err, backup.ErrRestored) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
