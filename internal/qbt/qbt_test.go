package qbt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// fakeQBT is a minimal in-memory imitation of the qBittorrent WebUI API v2.
type fakeQBT struct {
	t *testing.T

	mu          sync.Mutex
	user, pass  string // empty user = IP whitelisted, no auth required
	sessions    map[string]bool
	nextSID     int
	loginCalls  int
	categories  map[string]category
	torrents    []Torrent
	ignoreQuery bool // simulate a server that ignores ?category=
	addForms    []map[string]string
	addFiles    [][]string // per add request: "name:content" of each uploaded torrent
	addResponse string
	deleteForms []map[string]string
	calls       []string
	// v5 answers torrents/add as qBittorrent 5.2.3 (checked on 3 November
	// 2026): 200 with JSON when a torrent is added, 409 Conflict when none
	// is (conflict, or a torrent already there with createOnAdd).
	v5       bool
	conflict bool
	invalid  bool // with v5: 415, a .torrent not valid

	// For the contract of package download (downloader_test.go):
	files map[string][]File // files by hash; nil = one fixed file for any torrent
	// createOnAdd: an accepted add lists its magnets and .torrent files, and
	// an add of a torrent already there, in any category, lists nothing and
	// is refused: "Fails." with 200 as qBittorrent 4.x answers, 409 Conflict
	// with v5, as 5.2.3 does (checked on 3 November 2026).
	createOnAdd    bool
	removeOnDelete bool // a delete takes the torrent off the list
	failDelete     bool // torrents/delete answers 500 and removes nothing
}

func newFake(t *testing.T) (*fakeQBT, *httptest.Server) {
	f := &fakeQBT{
		t:           t,
		sessions:    map[string]bool{},
		categories:  map[string]category{},
		addResponse: "Ok.",
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeQBT) expireSessions() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions = map[string]bool{}
}

func (f *fakeQBT) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	endpoint := strings.TrimPrefix(r.URL.Path, "/api/v2/")
	f.calls = append(f.calls, endpoint)

	// CSRF check as done by qBittorrent: Origin, if present, must match the host.
	if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("Referer") == "" {
		f.t.Errorf("%s: missing Referer header", endpoint)
	}

	if endpoint == "auth/login" {
		f.loginCalls++
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.PostForm.Get("username") != f.user || r.PostForm.Get("password") != f.pass {
			w.Write([]byte("Fails."))
			return
		}
		f.nextSID++
		sid := "sid-" + strconv.Itoa(f.nextSID)
		f.sessions[sid] = true
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: sid, Path: "/"})
		w.Write([]byte("Ok."))
		return
	}

	if f.user != "" {
		c, err := r.Cookie("SID")
		if err != nil || !f.sessions[c.Value] {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
	}

	switch endpoint {
	case "app/version":
		w.Write([]byte("v5.0.4"))
	case "torrents/categories":
		json.NewEncoder(w).Encode(f.categories)
	case "torrents/createCategory", "torrents/editCategory":
		r.ParseForm()
		name := r.PostForm.Get("category")
		_, exists := f.categories[name]
		if endpoint == "torrents/createCategory" && exists || endpoint == "torrents/editCategory" && !exists {
			http.Error(w, "Conflict", http.StatusConflict)
			return
		}
		f.categories[name] = category{Name: name, SavePath: r.PostForm.Get("savePath")}
	case "torrents/add":
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			f.t.Errorf("torrents/add: not a multipart form: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		form := map[string]string{}
		for k, v := range r.MultipartForm.Value {
			form[k] = v[0]
		}
		f.addForms = append(f.addForms, form)
		if f.v5 && f.invalid {
			http.Error(w, "Torrent file is not valid", http.StatusUnsupportedMediaType)
			return
		}
		if f.v5 {
			if f.conflict || f.createOnAdd && !f.create(form, r.MultipartForm.File["torrents"]) {
				http.Error(w, "Conflict", http.StatusConflict)
				return
			}
			w.Write([]byte(`{"added_torrent_ids":["4c5bbc9f8c0e2a3a1a0b8a51a7e1a1c2f0e9d8c7"],"failure_count":0,"pending_count":0,"success_count":1}`))
			return
		}
		var files []string
		for _, fh := range r.MultipartForm.File["torrents"] {
			fd, err := fh.Open()
			if err != nil {
				f.t.Fatal(err)
			}
			data, _ := io.ReadAll(fd)
			fd.Close()
			files = append(files, fh.Filename+":"+string(data))
		}
		f.addFiles = append(f.addFiles, files)
		if f.createOnAdd && f.addResponse == "Ok." && !f.create(form, r.MultipartForm.File["torrents"]) {
			w.Write([]byte("Fails."))
			return
		}
		w.Write([]byte(f.addResponse))
	case "torrents/info":
		cat, filter := r.URL.Query()["category"]
		hashes, byHash := r.URL.Query()["hashes"]
		var out []Torrent
		for _, t := range f.torrents {
			if f.ignoreQuery || (!filter || t.Category == cat[0]) && (!byHash || strings.EqualFold(t.Hash, hashes[0])) {
				out = append(out, t)
			}
		}
		json.NewEncoder(w).Encode(out)
	case "torrents/files":
		if f.files != nil {
			json.NewEncoder(w).Encode(f.files[r.URL.Query().Get("hash")])
			return
		}
		json.NewEncoder(w).Encode([]File{{Name: "Ours/ours.mkv", Size: 10, Progress: 1, Priority: 1}})
	case "torrents/delete":
		if f.failDelete {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		r.ParseForm()
		f.deleteForms = append(f.deleteForms, map[string]string{
			"hashes": r.PostForm.Get("hashes"), "deleteFiles": r.PostForm.Get("deleteFiles"),
		})
		if f.removeOnDelete {
			f.torrents = slices.DeleteFunc(f.torrents, func(t Torrent) bool { return t.Hash == r.PostForm.Get("hashes") })
		}
	default:
		http.NotFound(w, r)
	}
}

func newClient(t *testing.T, srv *httptest.Server, user, pass, savePath string) *Client {
	t.Helper()
	c, err := New(Options{URL: srv.URL + "/", User: user, Pass: pass, Category: "eminenza", SavePath: savePath})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestNoAuthNeverLogsIn(t *testing.T) {
	f, srv := newFake(t)
	c := newClient(t, srv, "", "", "")
	ctx := context.Background()

	if err := c.Login(ctx); err != nil {
		t.Fatalf("Login: %v", err)
	}
	v, err := c.Version(ctx)
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if v != "v5.0.4" {
		t.Errorf("Version = %q", v)
	}
	if f.loginCalls != 0 {
		t.Errorf("loginCalls = %d, want 0 without credentials", f.loginCalls)
	}
}

func TestNoAuthNotWhitelisted(t *testing.T) {
	f, srv := newFake(t)
	f.user, f.pass = "admin", "secret" // server requires auth, client has none
	c := newClient(t, srv, "", "", "")

	_, err := c.Version(context.Background())
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
	if f.loginCalls != 0 {
		t.Errorf("loginCalls = %d, want 0", f.loginCalls)
	}
}

func TestLoginSuccessAndCookieReuse(t *testing.T) {
	f, srv := newFake(t)
	f.user, f.pass = "admin", "secret"
	c := newClient(t, srv, "admin", "secret", "")
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := c.Version(ctx); err != nil {
			t.Fatalf("Version #%d: %v", i, err)
		}
	}
	if f.loginCalls != 1 {
		t.Errorf("loginCalls = %d, want 1 (session cookie reused)", f.loginCalls)
	}
}

func TestLoginWrongCredentials(t *testing.T) {
	f, srv := newFake(t)
	f.user, f.pass = "admin", "secret"
	c := newClient(t, srv, "admin", "wrong", "")

	if err := c.Login(context.Background()); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("Login err = %v, want ErrLoginFailed", err)
	}
	if _, err := c.Version(context.Background()); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("Version err = %v, want ErrLoginFailed", err)
	}
}

func TestLoginErrorDoesNotLeakPassword(t *testing.T) {
	f, srv := newFake(t)
	f.user, f.pass = "admin", "secret"
	c := newClient(t, srv, "admin", "my-wrong-password", "")

	err := c.Login(context.Background())
	if err == nil || strings.Contains(err.Error(), "my-wrong-password") {
		t.Fatalf("err = %v", err)
	}
}

func TestReloginOnExpiredSession(t *testing.T) {
	f, srv := newFake(t)
	f.user, f.pass = "admin", "secret"
	c := newClient(t, srv, "admin", "secret", "")
	ctx := context.Background()

	if _, err := c.Version(ctx); err != nil {
		t.Fatalf("Version: %v", err)
	}
	f.expireSessions()
	if _, err := c.Version(ctx); err != nil {
		t.Fatalf("Version after expiry: %v", err)
	}
	if f.loginCalls != 2 {
		t.Errorf("loginCalls = %d, want 2", f.loginCalls)
	}
}

func TestEnsureCategory(t *testing.T) {
	ctx := context.Background()

	t.Run("creates missing category without save path", func(t *testing.T) {
		f, srv := newFake(t)
		c := newClient(t, srv, "", "", "")
		res, err := c.EnsureCategory(ctx)
		if err != nil || res != CategoryCreated {
			t.Fatalf("EnsureCategory = %v, %v; want created", res, err)
		}
		if got := f.categories["eminenza"]; got.SavePath != "" {
			t.Errorf("save path = %q, want empty", got.SavePath)
		}
		res, err = c.EnsureCategory(ctx)
		if err != nil || res != CategoryUnchanged {
			t.Fatalf("second EnsureCategory = %v, %v; want unchanged", res, err)
		}
	})

	t.Run("creates missing category with save path", func(t *testing.T) {
		f, srv := newFake(t)
		c := newClient(t, srv, "", "", "/downloads/eminenza")
		if res, err := c.EnsureCategory(ctx); err != nil || res != CategoryCreated {
			t.Fatalf("EnsureCategory = %v, %v; want created", res, err)
		}
		if got := f.categories["eminenza"]; got.SavePath != "/downloads/eminenza" {
			t.Errorf("save path = %q", got.SavePath)
		}
	})

	t.Run("updates existing category with different save path", func(t *testing.T) {
		f, srv := newFake(t)
		f.categories["eminenza"] = category{Name: "eminenza", SavePath: "/old"}
		c := newClient(t, srv, "", "", "/downloads/eminenza")
		if res, err := c.EnsureCategory(ctx); err != nil || res != CategoryUpdated {
			t.Fatalf("EnsureCategory = %v, %v; want updated", res, err)
		}
		if got := f.categories["eminenza"]; got.SavePath != "/downloads/eminenza" {
			t.Errorf("save path = %q", got.SavePath)
		}
		if res, err := c.EnsureCategory(ctx); err != nil || res != CategoryUnchanged {
			t.Fatalf("second EnsureCategory = %v, %v; want unchanged", res, err)
		}
	})

	t.Run("keeps existing save path when none configured", func(t *testing.T) {
		f, srv := newFake(t)
		f.categories["eminenza"] = category{Name: "eminenza", SavePath: "/manual"}
		c := newClient(t, srv, "", "", "")
		if res, err := c.EnsureCategory(ctx); err != nil || res != CategoryUnchanged {
			t.Fatalf("EnsureCategory = %v, %v; want unchanged", res, err)
		}
		if got := f.categories["eminenza"]; got.SavePath != "/manual" {
			t.Errorf("save path = %q, want untouched", got.SavePath)
		}
	})

	t.Run("does not touch other categories", func(t *testing.T) {
		f, srv := newFake(t)
		f.categories["movies"] = category{Name: "movies", SavePath: "/movies"}
		c := newClient(t, srv, "", "", "/downloads/eminenza")
		if _, err := c.EnsureCategory(ctx); err != nil {
			t.Fatalf("EnsureCategory: %v", err)
		}
		if got := f.categories["movies"]; got.SavePath != "/movies" {
			t.Errorf("other category changed: %+v", got)
		}
	})
}

func TestAdd(t *testing.T) {
	ctx := context.Background()
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Film.2024.iTA"

	t.Run("sets category, no save path", func(t *testing.T) {
		f, srv := newFake(t)
		c := newClient(t, srv, "", "", "")
		if err := c.Add(ctx, AddOptions{URLs: []string{magnet, "http://indexer/file.torrent"}}); err != nil {
			t.Fatalf("Add: %v", err)
		}
		form := f.addForms[0]
		if form["category"] != "eminenza" {
			t.Errorf("category = %q", form["category"])
		}
		if form["urls"] != magnet+"\nhttp://indexer/file.torrent" {
			t.Errorf("urls = %q", form["urls"])
		}
		if _, ok := form["savepath"]; ok {
			t.Errorf("savepath sent without configuration")
		}
		if _, ok := form["stopped"]; ok {
			t.Errorf("stopped sent without Paused")
		}
	})

	t.Run("sends save path and stopped", func(t *testing.T) {
		f, srv := newFake(t)
		c := newClient(t, srv, "", "", "/downloads/eminenza")
		if err := c.Add(ctx, AddOptions{URLs: []string{magnet}, Paused: true}); err != nil {
			t.Fatalf("Add: %v", err)
		}
		form := f.addForms[0]
		if form["savepath"] != "/downloads/eminenza" {
			t.Errorf("savepath = %q", form["savepath"])
		}
		if form["stopped"] != "true" || form["paused"] != "true" {
			t.Errorf("stopped = %q, paused = %q", form["stopped"], form["paused"])
		}
	})

	t.Run("uploads torrent files", func(t *testing.T) {
		f, srv := newFake(t)
		c := newClient(t, srv, "", "", "")
		err := c.Add(ctx, AddOptions{Files: []TorrentFile{{Name: "Film.torrent", Data: []byte("d4:infod...ee")}, {Data: []byte("d4:info2ee")}}})
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if _, ok := f.addForms[0]["urls"]; ok {
			t.Error("urls sent without urls")
		}
		if f.addForms[0]["category"] != "eminenza" {
			t.Errorf("category = %q", f.addForms[0]["category"])
		}
		want := []string{"Film.torrent:d4:infod...ee", "release.torrent:d4:info2ee"}
		if strings.Join(f.addFiles[0], "|") != strings.Join(want, "|") {
			t.Errorf("files = %q, want %q", f.addFiles[0], want)
		}
	})

	t.Run("rejected by server", func(t *testing.T) {
		for _, resp := range []string{"Fails.", `{"success_count":0,"pending_count":0,"failure_count":1}`} {
			f, srv := newFake(t)
			f.addResponse = resp
			c := newClient(t, srv, "", "", "")
			if err := c.Add(ctx, AddOptions{URLs: []string{magnet}}); err == nil {
				t.Errorf("response %q: Add succeeded, want error", resp)
			}
		}
	})

	t.Run("conflict on 5.x", func(t *testing.T) {
		f, srv := newFake(t)
		f.v5, f.conflict = true, true
		c := newClient(t, srv, "", "", "")
		err := c.Add(ctx, AddOptions{URLs: []string{magnet}})
		if !errors.Is(err, download.ErrRejected) {
			t.Errorf("Add with 409 Conflict: err = %v, want ErrRejected", err)
		}
		if err == nil || !strings.Contains(err.Error(), "torrents/add: unexpected status 409: Conflict") {
			t.Errorf("Add with 409 Conflict: err = %v, want the status in the text for the log", err)
		}
		f.conflict = false
		if err := c.Add(ctx, AddOptions{URLs: []string{magnet}}); err != nil {
			t.Errorf("Add with the JSON of 5.2.3: %v", err)
		}
	})

	t.Run("not valid on 5.x", func(t *testing.T) {
		f, srv := newFake(t)
		f.v5, f.invalid = true, true
		c := newClient(t, srv, "", "", "")
		err := c.Add(ctx, AddOptions{Files: []TorrentFile{{Name: "x.torrent", Data: []byte("not a torrent")}}})
		if !errors.Is(err, download.ErrRejected) {
			t.Errorf("Add with 415: err = %v, want ErrRejected", err)
		}
		if err == nil || !strings.Contains(err.Error(), "torrents/add: unexpected status 415: Torrent file is not valid") {
			t.Errorf("Add with 415: err = %v, want the status in the text for the log", err)
		}
	})

	t.Run("json success", func(t *testing.T) {
		f, srv := newFake(t)
		f.addResponse = `{"success_count":1,"pending_count":0,"failure_count":0}`
		c := newClient(t, srv, "", "", "")
		if err := c.Add(ctx, AddOptions{URLs: []string{magnet}}); err != nil {
			t.Errorf("Add: %v", err)
		}
	})

	t.Run("invalid input", func(t *testing.T) {
		f, srv := newFake(t)
		c := newClient(t, srv, "", "", "")
		for _, urls := range [][]string{nil, {""}, {"magnet:a\nmagnet:b"}} {
			if err := c.Add(ctx, AddOptions{URLs: urls}); err == nil {
				t.Errorf("Add(%q) succeeded, want error", urls)
			}
		}
		if err := c.Add(ctx, AddOptions{Files: []TorrentFile{{Name: "empty.torrent"}}}); err == nil {
			t.Error("Add with an empty file succeeded, want error")
		}
		if len(f.addForms) != 0 {
			t.Errorf("invalid input reached the server")
		}
	})

	t.Run("relogin works with multipart body", func(t *testing.T) {
		f, srv := newFake(t)
		f.user, f.pass = "admin", "secret"
		c := newClient(t, srv, "admin", "secret", "")
		if err := c.Add(ctx, AddOptions{URLs: []string{magnet}}); err != nil {
			t.Fatalf("Add: %v", err)
		}
		if len(f.addForms) != 1 || f.addForms[0]["urls"] != magnet {
			t.Errorf("retried request lost its body: %+v", f.addForms)
		}
	})
}

func TestListOnlyManagedCategory(t *testing.T) {
	for _, ignore := range []bool{false, true} {
		f, srv := newFake(t)
		f.ignoreQuery = ignore
		f.torrents = []Torrent{
			{Hash: "a", Name: "Ours", Category: "eminenza"},
			{Hash: "b", Name: "Movies", Category: "movies"},
			{Hash: "c", Name: "Uncategorized", Category: ""},
			{Hash: "d", Name: "Sub", Category: "eminenza/sub"},
		}
		c := newClient(t, srv, "", "", "")
		got, err := c.List(context.Background())
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(got) != 1 || got[0].Hash != "a" {
			t.Errorf("ignoreQuery=%v: List = %+v, want only hash a", ignore, got)
		}
	}
}

func TestGetAndDelete(t *testing.T) {
	ours := strings.Repeat("a", 40)
	other := strings.Repeat("b", 40)
	missing := strings.Repeat("c", 40)
	for _, ignore := range []bool{false, true} {
		f, srv := newFake(t)
		f.ignoreQuery = ignore // a server returning everything must not fool Get
		f.torrents = []Torrent{
			{Hash: ours, Name: "Ours", Category: "eminenza", ContentPath: "/dl/Ours"},
			{Hash: other, Name: "Movies", Category: "movies"},
		}
		c := newClient(t, srv, "", "", "")
		ctx := context.Background()

		got, err := c.Get(ctx, strings.ToUpper(ours))
		if err != nil || got.Name != "Ours" {
			t.Errorf("Get(ours) = %+v, %v", got, err)
		}
		if _, err := c.Get(ctx, other); !errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Get(other) err = %v, want ErrNotOurs", err)
		}
		if _, err := c.Get(ctx, missing); !errors.Is(err, download.ErrNoTorrent) {
			t.Errorf("Get(missing) err = %v, want ErrNoTorrent", err)
		}

		if files, err := c.Files(ctx, ours); err != nil || len(files) != 1 || files[0].Name != "Ours/ours.mkv" {
			t.Errorf("Files(ours) = %+v, %v", files, err)
		}
		if _, err := c.Files(ctx, other); !errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Files(other) err = %v, want ErrNotOurs", err)
		}
		if err := c.Delete(ctx, other, true); !errors.Is(err, download.ErrNotOurs) {
			t.Errorf("Delete(other) err = %v, want ErrNotOurs", err)
		}
		if err := c.Delete(ctx, missing, true); !errors.Is(err, download.ErrNoTorrent) {
			t.Errorf("Delete(missing) err = %v, want ErrNoTorrent", err)
		}
		for _, bad := range []string{"all", ours + "|" + other, "", "zz"} {
			if err := c.Delete(ctx, bad, false); err == nil {
				t.Errorf("Delete(%q) succeeded, want an error", bad)
			}
		}
		if len(f.deleteForms) != 0 {
			t.Fatalf("ignoreQuery=%v: torrents/delete called for refused torrents: %v", ignore, f.deleteForms)
		}

		if err := c.Delete(ctx, ours, true); err != nil {
			t.Fatalf("Delete(ours): %v", err)
		}
		if err := c.Delete(ctx, ours, false); err != nil {
			t.Fatalf("Delete(ours, keep files): %v", err)
		}
		want := []map[string]string{{"hashes": ours, "deleteFiles": "true"}, {"hashes": ours, "deleteFiles": "false"}}
		if len(f.deleteForms) != 2 || f.deleteForms[0]["hashes"] != want[0]["hashes"] ||
			f.deleteForms[0]["deleteFiles"] != "true" || f.deleteForms[1]["deleteFiles"] != "false" {
			t.Errorf("delete forms = %v, want %v", f.deleteForms, want)
		}
	}
}

func TestUnexpectedStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := newClient(t, srv, "", "", "")
	if _, err := c.Version(context.Background()); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("err = %v, want status 500", err)
	}
}

func TestNewValidation(t *testing.T) {
	if _, err := New(Options{URL: "http://x", Category: ""}); err == nil {
		t.Error("empty category accepted")
	}
	if _, err := New(Options{URL: "not a url", Category: "eminenza"}); err == nil {
		t.Error("invalid url accepted")
	}
}

func TestConcurrentRelogin(t *testing.T) {
	f, srv := newFake(t)
	f.user, f.pass = "admin", "secret"
	c := newClient(t, srv, "admin", "secret", "")

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Version(context.Background()); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent Version: %v", err)
	}
}

const (
	hybV1 = "9d6d2ac0dd454a2adc6be664fb262d96f2105150"
	hybV2 = "39055dfbdc40fbf1eb0e3868321410b97f4c92c7dd80e5443b113eee7aeabf61"
)

// A hybrid torrent (v1 and v2) is listed under its v2 hash cut to 40 digits
// by some versions of qBittorrent, with both hashes in infohash_v1/v2. Every
// one of its identifiers finds it.
func TestHybridTorrentIdentity(t *testing.T) {
	tor := Torrent{Hash: hybV2[:40], InfoHashV1: hybV1, InfoHashV2: hybV2, Name: "Ibrido", Category: "eminenza"}
	if got := tor.IDs(); len(got) != 3 || got[0] != hybV2[:40] || got[1] != hybV1 || got[2] != hybV2 {
		t.Errorf("IDs = %v", got)
	}
	for name, id := range map[string]string{"v1": hybV1, "v2": hybV2, "v2 cut": hybV2[:40], "upper case": strings.ToUpper(hybV1)} {
		if !tor.Has(id) {
			t.Errorf("Has(%s) = false", name)
		}
	}
	if tor.Has(strings.Repeat("a", 40)) || tor.Has("") || tor.Has(strings.Repeat("a", 64)) {
		t.Error("Has matches a hash that is not the torrent's")
	}
	// An older qBittorrent tells only the hash it lists; a v2 id still matches by its first 40.
	old := Torrent{Hash: hybV2[:40]}
	if !old.Has(hybV2) || old.Has(hybV1) {
		t.Errorf("old qBittorrent: Has(v2) = %v, Has(v1) = %v", old.Has(hybV2), old.Has(hybV1))
	}
	// A torrent with a v1 hash only.
	plain := Torrent{Hash: hybV1}
	if !plain.Has(hybV1) || plain.Has(hybV2) || len(plain.IDs()) != 1 {
		t.Errorf("plain torrent: IDs = %v", plain.IDs())
	}

	f, srv := newFake(t)
	other := Torrent{Hash: strings.Repeat("b", 40), Category: "movies", InfoHashV1: strings.Repeat("b", 40)}
	f.torrents = []Torrent{tor, other}
	c := newClient(t, srv, "", "", "")
	ctx := context.Background()
	for name, id := range map[string]string{"v1": hybV1, "v2": hybV2, "v2 cut": hybV2[:40]} {
		got, err := c.Get(ctx, id)
		if err != nil || got.Name != "Ibrido" || got.Hash != hybV2[:40] {
			t.Errorf("Get(%s) = %+v, %v", name, got, err)
		}
	}
	if files, err := c.Files(ctx, hybV1); err != nil || len(files) != 1 {
		t.Errorf("Files(v1) = %+v, %v", files, err)
	}
	if _, err := c.Get(ctx, strings.Repeat("c", 40)); !errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("Get(missing) err = %v", err)
	}
	if _, err := c.Get(ctx, other.InfoHashV1); !errors.Is(err, download.ErrNotOurs) {
		t.Errorf("Get(other category) err = %v", err)
	}
	// Delete by the v1 hash removes the torrent under the hash qBittorrent lists it by.
	if err := c.Delete(ctx, hybV1, true); err != nil {
		t.Fatal(err)
	}
	if len(f.deleteForms) != 1 || f.deleteForms[0]["hashes"] != hybV2[:40] || f.deleteForms[0]["deleteFiles"] != "true" {
		t.Errorf("delete forms = %v", f.deleteForms)
	}
	// And the list of our category carries the identifiers.
	f.torrents = []Torrent{tor}
	list, err := c.List(ctx)
	if err != nil || len(list) != 1 || list[0].InfoHashV1 != hybV1 || list[0].InfoHashV2 != hybV2 {
		t.Errorf("List = %+v, %v", list, err)
	}
}
