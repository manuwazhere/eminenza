package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

var quiet = slog.New(slog.DiscardHandler)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, p, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(p), 0o755))
	must(t, os.WriteFile(p, []byte(text), 0o600))
}

func query(t *testing.T, dataDir string, qs ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", store.DBPath(dataDir))
	must(t, err)
	defer db.Close()
	for _, q := range qs {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// env is an installation with a database that has a row with a path in every
// column of PathColumns, and a folder of copies.
type env struct {
	*Service
	media, copies string
	at            time.Time
}

func install(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	e := &env{media: root + "/media", copies: root + "/copie", at: time.Date(2026, 12, 31, 21, 0, 0, 0, time.Local)}
	data := root + "/data"
	must(t, os.MkdirAll(data, 0o700))
	must(t, os.MkdirAll(e.copies, 0o755))
	st, err := store.Open(store.DBPath(data))
	must(t, err)
	t.Cleanup(func() { st.Close() })
	m := e.media
	query(t, data,
		`INSERT INTO requests (id, kind, tmdb_id, title, created_at, updated_at) VALUES (1, 'movie', 10, 'Uno', 1, 1), (2, 'tv', 20, 'Due', 1, 1)`,
		`INSERT INTO imports (request_id, grab_id, season, episode, source, dest, method, at) VALUES
			(1, 1, 0, 0, '`+m+`/scarica/Uno.mkv', '`+m+`/film/Uno/Uno.mkv', 'hardlink', 1), (2, 2, 1, 1, '/downloads/Due.mkv', '`+m+`/serie/Due/Due.mkv', 'hardlink', 1)`,
		`INSERT INTO engine_torrents (hash, role, content_path, added_at, complete_at, refetch, removing) VALUES
			('aa', 'managed', '`+m+`/scarica/Uno.mkv', 1, 5, 1, 0), ('bb', 'managed', '`+m+`/scarica/Meta', 1, 0, 0, 0), ('cc', 'managed', '`+m+`/scarica/Via', 1, 5, 0, 2)`,
		`INSERT INTO library_replacements (request_id, new_grab_id, old_grab_id, dest) VALUES (1, 1, 9, '`+m+`/film/Uno/Uno.mkv')`,
		`INSERT INTO settings (key, value, updated_at) VALUES ('TMDB_READ_TOKEN', 'segreta', 1), ('NEW_INSTALL', '1', 1)`)
	write(t, data+"/link.key", strings.Repeat("k", 32))
	write(t, data+"/peer-port.json", `{"port":1}`)
	write(t, data+"/indexer/mio.yml", "id: mio\n")
	write(t, data+"/catalogo/elenco.json", "si riscarica")
	write(t, m+"/film/Uno/Uno.mkv", "film")
	write(t, m+"/serie/Due/Due.mkv", "serie")
	write(t, m+"/scarica/Uno.mkv", "film")
	e.Service = &Service{DataDir: data, Store: st, Version: "prova", Log: quiet, Now: func() time.Time { return e.at },
		Folder: func(context.Context) (string, error) { return e.copies, nil },
		InUse:  config.Config{Downloader: "embedded", IndexerMode: "embedded", DownloadDir: m + "/scarica", MoviesDir: m + "/film", TVDir: m + "/serie", QBTSavePath: "/downloads"}}
	return e
}

func (e *env) names(t *testing.T) []string {
	t.Helper()
	es, err := os.ReadDir(e.copies)
	must(t, err)
	var out []string
	for _, x := range es {
		out = append(out, x.Name())
	}
	return out
}

// dump is every row of every table, by table.
func dump(t *testing.T, path string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	var tables []string
	rows, err := db.Query(`SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY 1`)
	must(t, err)
	for rows.Next() {
		var n string
		must(t, rows.Scan(&n))
		tables = append(tables, n)
	}
	rows.Close()
	out := map[string][]string{}
	for _, n := range tables {
		out[n] = []string{}
		rows, err := db.Query(`SELECT * FROM ` + n)
		must(t, err)
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			must(t, rows.Scan(ptrs...))
			line := ""
			for i, c := range cols {
				line += fmt.Sprintf("%s=%v|", c, vals[i])
			}
			out[n] = append(out[n], line)
		}
		rows.Close()
		slices.Sort(out[n])
	}
	return out
}

func TestACopyADayTheLastSevenAndOnlyOurs(t *testing.T) {
	e := install(t)
	ctx := t.Context()
	var first string
	for d := range 9 {
		e.at = time.Date(2026, 12, 20+d, 9, 0, 0, 0, time.Local)
		must(t, e.Daily(ctx))
		must(t, e.Daily(ctx)) // the same day: nothing
		if d == 0 {
			first = e.Status().Name
			id, _ := e.id(ctx)
			// With a name of ours and something else inside; and of another.
			write(t, e.copies+"/eminenza-20200101-000000-"+id[:8]+".tar.gz", "altro")
			write(t, e.copies+"/eminenza-20200101-000000-00000000.tar.gz", "altro")
			write(t, e.copies+"/mio.txt", "mio")
			write(t, e.copies+"/.syncthing.eminenza-20200101-000000-"+id[:8]+".tar.gz.tmp", "a metà")
		}
	}
	e.at = e.at.Add(time.Hour)
	must(t, e.Make(ctx)) // takes the place of the one of the morning
	n := e.names(t)
	if len(n) != 7+3+1 || slices.Contains(n, first) || !slices.Contains(n, "mio.txt") || slices.ContainsFunc(n, func(s string) bool { return strings.HasSuffix(s, ".tmp") }) {
		t.Fatalf("files %q", n)
	}
	st := e.Status()
	if st.Error != "" || st.Name == "" || st.Making || !st.Next.After(e.at) || !slices.Contains(n, st.Name) {
		t.Errorf("status %+v", st)
	}
	fi, err := os.Stat(e.copies + "/" + st.Name)
	must(t, err)
	if fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}
	s, err := unpack(ctx, e.copies+"/"+st.Name, "")
	must(t, err)
	var names []string
	for _, f := range s.Files {
		names = append(names, f.Name)
	}
	if fmt.Sprint(names) != "[eminenza.db link.key peer-port.json indexer/mio.yml]" || s.Folders["MOVIES_DIR"] != e.media+"/film" {
		t.Errorf("sheet %+v", s)
	}
	t.Logf("a copy is %d bytes", fi.Size())
	if there(filepath.Join(e.DataDir, workDir)) {
		t.Error("the work folder is left")
	}
}

func TestACopyWhileTheProgramWrites(t *testing.T) {
	e := install(t)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan int)
	go func() {
		n := 0
		for ; ctx.Err() == nil; n++ { // two rows that are always together
			e.Store.Tx(context.Background(), func(tx *store.Store) error {
				tx.SetSetting(context.Background(), "A", fmt.Sprint(n))
				return tx.SetSetting(context.Background(), "B", fmt.Sprint(n))
			})
		}
		done <- n
	}()
	for range 5 {
		e.at = e.at.Add(time.Second)
		must(t, e.Make(t.Context()))
		dir := t.TempDir()
		_, err := unpack(t.Context(), filepath.Join(e.copies, e.Status().Name), dir)
		must(t, err)
		db, err := sql.Open("sqlite", filepath.Join(dir, dbName))
		must(t, err)
		var a, b sql.NullString
		must(t, db.QueryRow(`SELECT (SELECT value FROM settings WHERE key = 'A'), (SELECT value FROM settings WHERE key = 'B')`).Scan(&a, &b))
		db.Close()
		if a != b {
			t.Fatalf("half a transaction: %v %v", a, b)
		}
	}
	stop()
	if <-done < 5 {
		t.Error("nothing was written meanwhile")
	}
}

func TestAFullDiskAndAFolderThatGoesAndComesBack(t *testing.T) {
	e := install(t)
	ctx := t.Context()
	must(t, e.Daily(ctx))
	before := e.names(t)
	e.at = e.at.AddDate(0, 0, 1)
	e.write = func(dst io.Writer, src io.Reader) (int64, error) {
		n, _ := io.CopyN(dst, src, 100)
		return n, &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}
	}
	if err := e.Daily(ctx); !errors.Is(err, syscall.ENOSPC) || !strings.Contains(e.Status().Error, "spazio") {
		t.Fatalf("%v, %+v", err, e.Status())
	}
	if got := e.names(t); !slices.Equal(got, before) {
		t.Errorf("files %q", got)
	}
	e.write = nil

	away := e.copies + ".via"
	must(t, os.Rename(e.copies, away))
	if err := e.Daily(ctx); !errors.Is(err, ErrLost) || there(e.copies) {
		t.Fatalf("the folder is gone: %v", err)
	}
	must(t, os.Mkdir(e.copies, 0o755)) // the empty one under a disk
	if err := e.Daily(ctx); !errors.Is(err, ErrNoSign) || len(e.names(t)) != 0 || !e.Status().NoSign {
		t.Fatalf("the folder is empty: %v %q", err, e.names(t))
	}
	must(t, os.Remove(e.copies))
	must(t, os.Rename(away, e.copies))
	must(t, e.Daily(ctx))
	if got := e.names(t); len(got) != 3 || e.Status().Error != "" {
		t.Errorf("back: %q %+v", got, e.Status())
	}
}

// restored takes the last copy of e, confirms it with folders and gives the
// data folder of a new installation, still to be started.
func (e *env) prepared(t *testing.T, folders map[string]string) (data string, p Plan) {
	t.Helper()
	data = t.TempDir()
	st, err := store.Open(store.DBPath(data))
	must(t, err)
	must(t, st.SetSetting(t.Context(), "PRIMA", "1"))
	must(t, st.Close())
	write(t, data+"/link.key", "di prima")
	write(t, data+"/torrent/state", "di prima")
	r := &Restore{DataDir: data, Log: quiet}
	l, err := r.Sources(t.Context(), e.copies)
	if err != nil || len(l) == 0 || l[0].Error != "" {
		t.Fatalf("%+v, %v", l, err)
	}
	_, err = r.Take(t.Context(), l[0].Path)
	must(t, err)
	p, err = r.Plan(t.Context(), folders)
	must(t, err)
	if err := r.Confirm(t.Context(), folders, "", "altro"); !errors.Is(err, ErrPlanChanged) {
		t.Fatalf("another plan confirmed: %v", err)
	}
	must(t, r.Confirm(t.Context(), folders, "", p.Token))
	return data, p
}

// expected are the rows of the copy after Adapt, by hand.
func expected(rows map[string][]string, change func(string) string, set map[string]string) map[string][]string {
	out := map[string][]string{}
	for n, l := range rows {
		out[n] = []string{}
		for _, x := range l {
			if n == "settings" {
				continue
			}
			if n == "engine_torrents" {
				x = strings.ReplaceAll(strings.ReplaceAll(x, "refetch=1", "refetch=0"), "removing=2", "removing=1")
				if strings.Contains(x, "complete_at=0") || strings.Contains(x, "owned_at=0") {
					x = strings.ReplaceAll(x, "paused=0", "paused=1")
				}
			}
			out[n] = append(out[n], change(x))
		}
		slices.Sort(out[n])
	}
	for k, v := range set {
		out["settings"] = append(out["settings"], k+"="+v)
	}
	slices.Sort(out["settings"])
	return out
}

func checkRows(t *testing.T, e *env, data string, folders map[string]string, change func(string) string) {
	t.Helper()
	got := dump(t, store.DBPath(data))
	var set []string
	for _, x := range got["settings"] {
		f := strings.Split(x, "|")
		k, v := strings.TrimPrefix(f[0], "key="), strings.TrimPrefix(f[1], "value=")
		if k != config.RestoredMark {
			set = append(set, k+"="+v)
		}
	}
	slices.Sort(set)
	if len(got["settings"]) != len(set)+1 {
		t.Error("the data do not say that they come from a copy")
	}
	got["settings"] = set
	// Who it is changes: it is another installation from now on.
	st, err := store.OpenExisting(store.DBPath(data))
	must(t, err)
	defer st.Close()
	now, err := st.Settings(t.Context())
	must(t, err)
	id, _ := e.id(t.Context())
	if now[config.BackupIDMark] == id || len(now[config.BackupIDMark]) != 32 || now[config.FromCopyMark] == "" {
		t.Errorf("settings %q", now)
	}
	want := map[string]string{config.TMDBKey: "segreta", config.BackupIDMark: now[config.BackupIDMark], config.BackupOldIDMark: id, config.FromCopyMark: now[config.FromCopyMark], config.BackupFolderMark: e.copies, config.DownloaderKey: "embedded", config.IndexersKey: "embedded"}
	maps.Copy(want, folders)
	w := expected(dump(t, store.DBPath(e.DataDir)), change, want)
	for n := range w {
		if !slices.Equal(got[n], w[n]) {
			t.Errorf("%s:\n got %q\nwant %q", n, got[n], w[n])
		}
	}
	if len(got) != len(w) {
		t.Errorf("%d tables, want %d", len(got), len(w))
	}
}

func (e *env) folders(m string) map[string]string {
	return map[string]string{"DOWNLOAD_DIR": m + "/scarica", "MOVIES_DIR": m + "/film", "TV_DIR": m + "/serie"}
}

func TestARestoreOnTheSameFoldersHasTheSameRows(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	data, p := e.prepared(t, nil)
	if p.Moved || p.Found != 3 || p.Missing != 1 || !p.Opened.KeySet { // «Via» was being removed
		t.Errorf("plan %+v", p)
	}
	r, err := Apply(data, quiet)
	must(t, err)
	if !r.Done || !there(r.Aside+"/eminenza.db") || !there(r.Aside+"/torrent/state") || there(data+"/ripristino") {
		t.Fatalf("%+v", r)
	}
	if b, _ := os.ReadFile(r.Aside + "/link.key"); string(b) != "di prima" {
		t.Errorf("link.key put aside: %q", b)
	}
	checkRows(t, e, data, e.folders(e.media), func(s string) string { return s })
	if r, err = Apply(data, quiet); err != nil || r.Done {
		t.Errorf("done twice: %+v, %v", r, err)
	}
}

func TestARestoreOnOtherFoldersChangesThePathsAlone(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	now := t.TempDir()
	write(t, now+"/film/Uno/Uno.mkv", "film")
	data, p := e.prepared(t, e.folders(now))
	if !p.Moved || p.Found != 1 || p.Missing != 3 || p.Example == "" {
		t.Errorf("plan %+v", p)
	}
	_, err := Apply(data, quiet)
	must(t, err)
	// /downloads is where qBittorrent had them before the engine.
	checkRows(t, e, data, e.folders(now), func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, "source=/downloads/", "source="+now+"/scarica/"), e.media+"/", now+"/")
	})
}

func TestTwoFoldersThatTradePlacesAndAPathOutside(t *testing.T) {
	e := install(t)
	m := e.media
	query(t, e.DataDir, `INSERT INTO imports (request_id, grab_id, season, episode, source, dest, method, at) VALUES (2, 3, 1, 2, '', '`+m+`/film/Due/Due.mkv', 'copy', 1)`)
	must(t, e.Make(t.Context()))
	f := map[string]string{"MOVIES_DIR": m + "/serie", "TV_DIR": m + "/film"}
	data, _ := e.prepared(t, f)
	_, err := Apply(data, quiet)
	must(t, err)
	if d := strings.Join(dump(t, store.DBPath(data))["imports"], "\n"); !strings.Contains(d, "dest="+m+"/serie/Uno/Uno.mkv") || !strings.Contains(d, "dest="+m+"/film/Due/Due.mkv") || !strings.Contains(d, "dest="+m+"/serie/Due/Due.mkv") {
		t.Error(d)
	}

	// Where a file came from is only a memory: one of a folder of long ago
	// stays as it is and stops nothing.
	query(t, e.DataDir, `UPDATE imports SET source = '/di-una-volta/x.mkv' WHERE grab_id = 3`)
	e.at = e.at.Add(time.Minute)
	must(t, e.Make(t.Context()))
	data, _ = e.prepared(t, f)
	_, err = Apply(data, quiet)
	must(t, err)
	if d := strings.Join(dump(t, store.DBPath(data))["imports"], "\n"); !strings.Contains(d, "source=/di-una-volta/x.mkv|dest="+m+"/serie/Due/Due.mkv") {
		t.Error(d)
	}

	query(t, e.DataDir, `INSERT INTO imports (request_id, grab_id, season, episode, source, dest, method, at) VALUES (2, 4, 1, 3, '', '/altrove/x.mkv', 'copy', 1)`)
	e.at = e.at.Add(time.Minute)
	must(t, e.Make(t.Context()))
	r := &Restore{DataDir: t.TempDir(), Log: quiet}
	_, err = r.Take(t.Context(), filepath.Join(e.copies, e.Status().Name))
	must(t, err)
	if _, err := r.Plan(t.Context(), f); !errors.Is(err, ErrOutside) {
		t.Errorf("a path stays behind: %v", err)
	}
	if err := r.Confirm(t.Context(), f, "", ""); !errors.Is(err, ErrOutside) || there(r.DataDir+"/ripristino/diario.json") {
		t.Errorf("confirmed: %v", err)
	}
	if _, err := r.Plan(t.Context(), nil); err != nil {
		t.Errorf("the same folders: %v", err)
	}
}

// Stopped after each step, and started again: always whole, the old data aside.
func TestARestoreStoppedAtEveryStep(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	defer func() { StopAt = func(string) error { return nil } }()
	killed := errors.New("killed")
	for n, steps := 1, 0; ; n++ {
		data, _ := e.prepared(t, nil)
		steps = 0
		StopAt = func(string) error {
			if steps++; steps == n {
				return killed
			}
			return nil
		}
		_, err := Apply(data, quiet)
		StopAt = func(string) error { return nil }
		if err == nil {
			if n < 15 {
				t.Fatalf("only %d steps", n-1)
			}
			t.Logf("%d steps", n-1)
			return
		}
		if !errors.Is(err, killed) {
			t.Fatal(err)
		}
		if _, err := Apply(data, quiet); err != nil {
			t.Fatalf("step %d: %v", n, err)
		}
		aside, _ := filepath.Glob(data + "/messi-da-parte/*/eminenza.db")
		if len(aside) != 1 || !strings.Contains(fmt.Sprint(dump(t, aside[0])["settings"]), "PRIMA") {
			t.Fatalf("step %d: the data of before are not aside: %q", n, aside)
		}
		checkRows(t, e, data, e.folders(e.media), func(s string) string { return s })
	}
}

// A file that does not go in place: everything comes back, also when that is
// stopped at every step.
func TestARestoreThatFailsLeavesTheDataOfBefore(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	defer func() { StopAt = func(string) error { return nil } }()
	killed := errors.New("killed")
	for n := 1; ; n++ {
		data, _ := e.prepared(t, nil)
		was := dump(t, store.DBPath(data))
		steps, failing := 0, false
		StopAt = func(s string) error {
			if s == "journal" { // the last of the files is lost
				os.Remove(data + "/ripristino/dati/indexer/mio.yml")
			}
			if failing = failing || strings.HasPrefix(s, "unplace"); failing {
				if steps++; steps == n {
					return killed
				}
			}
			return nil
		}
		r, err := Apply(data, quiet)
		StopAt = func(string) error { return nil }
		finished := err == nil
		if !finished {
			if !errors.Is(err, killed) {
				t.Fatal(err)
			}
			r, err = Apply(data, quiet)
			must(t, err)
		}
		b, _ := os.ReadFile(data + "/link.key")
		if r.Done || r.Error == "" || string(b) != "di prima" || !there(data+"/torrent/state") || fmt.Sprint(dump(t, store.DBPath(data))) != fmt.Sprint(was) {
			t.Fatalf("stop %d: %+v, link.key %q", n, r, b)
		}
		if finished {
			t.Logf("%d steps back", n-1)
			return
		}
	}
}

func TestCopiesThatAreRefused(t *testing.T) {
	e := install(t)
	ctx := t.Context()
	must(t, e.Make(ctx))
	good := filepath.Join(e.copies, e.Status().Name)
	whole, err := os.ReadFile(good)
	must(t, err)
	tree := t.TempDir()
	sheet, err := unpack(ctx, good, tree)
	must(t, err)

	data := t.TempDir()
	r := &Restore{DataDir: data, Log: quiet}
	refused := func(name string, b []byte, want error) {
		t.Helper()
		if _, err := r.Open(ctx, strings.NewReader(string(b))); !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
		if _, ok := r.Opened(); ok || there(data+"/ripristino") {
			t.Errorf("%s: something is left", name)
		}
	}
	refused("empty", nil, ErrNotACopy)
	refused("a text", []byte("ciao"), ErrNotACopy)
	refused("cut", whole[:len(whole)/2], ErrDamaged)
	bent := slices.Clone(whole)
	bent[len(bent)/2] ^= 0xff
	refused("a byte", bent, ErrDamaged)

	// Archives made by hand.
	custom := func(s Sheet, extra ...tar.Header) []byte {
		var b strings.Builder
		zw := gzip.NewWriter(&b)
		tw := tar.NewWriter(zw)
		j, _ := json.Marshal(s)
		must(t, tw.WriteHeader(&tar.Header{Name: sheetName, Size: int64(len(j)), Typeflag: tar.TypeReg, Mode: 0o600}))
		tw.Write(j)
		for _, h := range extra {
			must(t, tw.WriteHeader(&h))
		}
		for _, f := range s.Files {
			c, _ := os.ReadFile(filepath.Join(tree, f.Name))
			must(t, tw.WriteHeader(&tar.Header{Name: f.Name, Size: int64(len(c)), Typeflag: tar.TypeReg, Mode: 0o600}))
			tw.Write(c)
		}
		tw.Close()
		zw.Close()
		return []byte(b.String())
	}
	if _, err := r.Open(ctx, strings.NewReader(string(custom(sheet)))); err != nil {
		t.Fatalf("the good one: %v", err)
	}
	refused("a link", custom(sheet, tar.Header{Name: "link.key", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}), ErrDamaged)
	refused("a file not of the sheet", custom(sheet, tar.Header{Name: "../fuori", Typeflag: tar.TypeReg}), ErrDamaged)
	for _, n := range []string{"../fuori", "/etc/x", "indexer/../../x", "indexer/..", "altro.txt", "serve.lock"} {
		s := sheet
		s.Files = append(slices.Clone(sheet.Files), File{Name: n})
		refused(n, custom(s), ErrDamaged)
	}
	s := sheet
	s.Files = slices.Clone(sheet.Files)
	s.Files[0].Size = maxDB + 1
	refused("huge", custom(s), ErrTooBig)
	s = sheet
	s.Files = slices.Clone(sheet.Files)
	s.Files[1].SHA256 = strings.Repeat("0", 64) // the archive itself is whole
	refused("another sum", custom(s), ErrDamaged)
	s = sheet
	s.Format = format + 1
	refused("another format", custom(s), ErrNewer)

	// The schema: a newer one is refused, an older one brought to this version.
	schema := func(qs ...string) []byte {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(tree, dbName))
		must(t, err)
		for _, q := range qs {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		db.Close()
		s := sheet
		s.Files = slices.Clone(sheet.Files)
		s.Files[0].SHA256, s.Files[0].Size, err = hashOf(filepath.Join(tree, dbName))
		must(t, err)
		return custom(s)
	}
	refused("a newer schema", schema(`PRAGMA user_version = 9999`), ErrNewer)
	old := schema(`ALTER TABLE requests DROP COLUMN by_hand`, `PRAGMA user_version = 38`)
	if _, err := r.Open(ctx, strings.NewReader(string(old))); err != nil {
		t.Fatalf("an older schema: %v", err)
	}
	if n, err := store.CheckFile(ctx, data+"/ripristino/aperta/eminenza.db"); err != nil || n < 39 {
		t.Errorf("not migrated: %d, %v", n, err)
	}
}

// The state of the engine out of the data folder, with something in it: it is of
// other torrents, and a restore would not put it aside.
func TestARestoreWithTheStateOfTheEngineElsewhere(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	state := t.TempDir()
	r := &Restore{DataDir: t.TempDir(), StateDir: state, Log: quiet}
	_, err := r.Take(t.Context(), filepath.Join(e.copies, e.Status().Name))
	must(t, err)
	p, err := r.Plan(t.Context(), nil)
	must(t, err)
	write(t, state+"/torrent.bolt", "di altri")
	if _, err := r.Plan(t.Context(), nil); !errors.Is(err, ErrState) {
		t.Errorf("plan: %v", err)
	}
	if err := r.Confirm(t.Context(), nil, "", p.Token); !errors.Is(err, ErrState) || Pending(r.DataDir) {
		t.Errorf("confirm: %v", err)
	}
	r.StateDir = r.DataDir + "/torrent/" // its place: what is there goes aside
	write(t, r.StateDir+"torrent.bolt", "di prima")
	must(t, r.Confirm(t.Context(), nil, "", p.Token))
}
