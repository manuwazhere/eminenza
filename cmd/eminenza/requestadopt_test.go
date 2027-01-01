package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/qbt"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

func TestTargetFlags(t *testing.T) {
	for _, c := range []struct {
		name     string
		season   int
		pack     bool
		episodes string
		want     *requests.AdoptTarget
		wantErr  bool
	}{
		{"none", 0, false, "", nil, false},
		{"pack", 2, true, "", &requests.AdoptTarget{Season: 2}, false},
		{"episodes", 1, false, "1,2,5", &requests.AdoptTarget{Season: 1, Episodes: []int{1, 2, 5}}, false},
		{"range", 1, false, "1-3,5", &requests.AdoptTarget{Season: 1, Episodes: []int{1, 2, 3, 5}}, false},
		{"pack without season", 0, true, "", nil, true},
		{"episodes without season", 0, false, "1", nil, true},
		{"season alone", 1, false, "", nil, true},
		{"pack and episodes", 1, true, "1", nil, true},
		{"bad episode", 1, false, "a", nil, true},
		{"bad range", 1, false, "5-2", nil, true},
		{"zero", 1, false, "0", nil, true},
	} {
		got, err := targetFlags(c.season, c.pack, c.episodes)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if c.want != nil && (got == nil || got.Season != c.want.Season || !slices.Equal(got.Episodes, c.want.Episodes)) {
			t.Errorf("%s: target = %+v, want %+v", c.name, got, c.want)
		}
		if c.want == nil && !c.wantErr && got != nil {
			t.Errorf("%s: target = %+v, want nil", c.name, got)
		}
	}
}

// fakeQBT serves what request adopt reads and writes in qBittorrent.
type fakeQBT struct {
	mu       sync.Mutex
	torrents []qbt.Torrent
	added    []string
	deletes  []string // "hash deleteFiles"
	lists    int      // calls of torrents/info
}

func (f *fakeQBT) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/v2/torrents/info":
		f.lists++
		q := r.URL.Query()
		out := []qbt.Torrent{}
		for _, t := range f.torrents {
			if (!q.Has("hashes") || strings.EqualFold(t.Hash, q.Get("hashes"))) && (!q.Has("category") || t.Category == q.Get("category")) {
				out = append(out, t)
			}
		}
		json.NewEncoder(w).Encode(out)
	case "/api/v2/torrents/files":
		json.NewEncoder(w).Encode([]qbt.File{})
	case "/api/v2/torrents/add":
		r.ParseMultipartForm(1 << 20)
		for _, l := range strings.Fields(r.FormValue("urls")) {
			f.added = append(f.added, l)
			f.torrents = append(f.torrents, qbt.Torrent{Hash: strings.Repeat("e", 40), Name: "Film", Category: r.FormValue("category"), State: "metaDL"})
		}
		w.Write([]byte("Ok."))
	case "/api/v2/torrents/delete":
		r.ParseForm()
		f.deletes = append(f.deletes, r.PostForm.Get("hashes")+" "+r.PostForm.Get("deleteFiles"))
	case "/api/v2/torrents/categories":
		w.Write([]byte(`{"eminenza":{"name":"eminenza","savePath":""}}`))
	case "/api/v2/torrents/createCategory", "/api/v2/torrents/editCategory":
	default:
		http.NotFound(w, r)
	}
}

func adoptSetup(t *testing.T, torrents ...qbt.Torrent) (*fakeQBT, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	f := &fakeQBT{torrents: torrents}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv("DATA_DIR", dir)
	t.Setenv("QBT_URL", srv.URL)
	t.Setenv("QBT_CATEGORY", "eminenza")
	t.Setenv("MOVIES_DIR", "")
	t.Setenv("TV_DIR", "")
	st, err := store.Open(filepath.Join(dir, "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddRequest(context.Background(), store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	return f, st
}

func grabsOf(t *testing.T, id int64) []store.Grab {
	t.Helper()
	st, err := store.Open(filepath.Join(os.Getenv("DATA_DIR"), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	gs, err := st.Grabs(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return gs
}

func TestRequestAdoptConfirm(t *testing.T) {
	hash := strings.Repeat("a", 40)
	_, _ = adoptSetup(t, qbt.Torrent{Hash: hash, Name: "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", Category: "eminenza", Progress: 0.2, Size: 4 << 30})
	old := stdin
	t.Cleanup(func() { stdin = old })

	for _, answer := range []string{"\n", "n\n", ""} {
		stdin = strings.NewReader(answer)
		var out bytes.Buffer
		if err := runRequest([]string{"adopt", "1", hash}, &out, &out); err != nil {
			t.Fatalf("answer %q: %v", answer, err)
		}
		for _, want := range []string{"Il nome della rosa (1986)", "Assegnato a: film", "non ancora scaricato (4,0 GiB)", "Procedo? [s/N]", "Annullato"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("answer %q: output lacks %q:\n%s", answer, want, out.String())
			}
		}
		if gs := grabsOf(t, 1); len(gs) != 0 {
			t.Fatalf("answer %q: grabs = %+v", answer, gs)
		}
	}

	stdin = strings.NewReader("s\n")
	var out bytes.Buffer
	if err := runRequest([]string{"adopt", "1", hash}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Torrent adottato:") {
		t.Errorf("output:\n%s", out.String())
	}
	if gs := grabsOf(t, 1); len(gs) != 1 || gs[0].Method != requests.MethodAdopted || gs[0].InfoHash != hash {
		t.Errorf("grabs = %+v", gs)
	}

	// The same torrent again is refused with a message.
	err := runRequest([]string{"adopt", "-yes", "1", hash}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "già collegato a questa richiesta") {
		t.Errorf("second adoption: err = %v", err)
	}
}

func TestRequestAdoptOtherCategoryAndMissing(t *testing.T) {
	other := strings.Repeat("c", 40)
	f, _ := adoptSetup(t, qbt.Torrent{Hash: other, Name: "x", Category: "radarr"})
	var out bytes.Buffer
	if err := runRequest([]string{"adopt", "-yes", "1", other}, &out, &out); err == nil || !strings.Contains(err.Error(), "altra categoria") {
		t.Errorf("other category: err = %v", err)
	}
	if err := runRequest([]string{"adopt", "-yes", "9", other}, &out, &out); err == nil || !strings.Contains(err.Error(), "nessuna richiesta con ID 9") {
		t.Errorf("unknown request: err = %v", err)
	}
	if err := runRequest([]string{"adopt", "-yes", "1"}, &out, &out); err == nil {
		t.Error("missing hash: want an error")
	}
	if len(f.added) != 0 || len(grabsOf(t, 1)) != 0 {
		t.Errorf("added %v, grabs %+v", f.added, grabsOf(t, 1))
	}
}

func TestRequestAddTorrentMagnet(t *testing.T) {
	f, _ := adoptSetup(t)
	magnet := "magnet:?xt=urn:btih:" + strings.Repeat("e", 40) + "&dn=Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP"
	var out bytes.Buffer
	if err := runRequest([]string{"add-torrent", "-yes", "1", magnet}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(f.added) != 1 || f.added[0] != magnet {
		t.Errorf("added = %v", f.added)
	}
	for _, want := range []string{"non è fra i download: verrà aggiunto (magnet)", "elenco dei file non è ancora noto", "Torrent adottato:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if gs := grabsOf(t, 1); len(gs) != 1 || gs[0].InfoHash != strings.Repeat("e", 40) {
		t.Errorf("grabs = %+v", gs)
	}
	// A source that is neither magnet, URL nor file is refused before anything happens.
	if err := runRequest([]string{"add-torrent", "-yes", "1", "/non/esiste.torrent"}, &out, &out); err == nil {
		t.Error("missing file: want an error")
	}
}

func TestPrintOrphans(t *testing.T) {
	rosa := &requests.Candidate{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}
	serie := &requests.Candidate{Kind: "tv", TMDBID: 7, Title: "Serie Finta", Year: 2025}
	h := func(c string) string { return strings.Repeat(c, 40) }
	orphans := []requests.Orphan{
		{Torrent: download.Torrent{Hash: h("a"), Name: "Rosa.1986", Size: 4 << 30, Progress: 1},
			Suggestion: requests.Suggestion{Match: rosa, Request: &store.Request{ID: 3}}},
		{Torrent: download.Torrent{Hash: h("b"), Name: "Serie.Finta.S01.ITA", Progress: 0.5},
			Suggestion: requests.Suggestion{Match: serie, Target: &requests.AdoptTarget{Season: 1}}},
		{Torrent: download.Torrent{Hash: h("c"), Name: "Serie.Finta.S02E03E04", Progress: 0.5},
			Suggestion: requests.Suggestion{Match: serie, Request: &store.Request{ID: 5}, Target: &requests.AdoptTarget{Season: 2, Episodes: []int{3, 4}}}},
		{Torrent: download.Torrent{Hash: h("d"), Name: "Heat"},
			Suggestion: requests.Suggestion{Candidates: []requests.Candidate{*rosa}, Note: "più titoli corrispondono al nome: scegli tu"}},
	}
	var out bytes.Buffer
	printOrphans(&out, orphans)
	got := out.String()
	for _, want := range []string{
		"4 torrent nella categoria senza richiesta (da assegnare, non toccati)",
		"suggerimento: Il nome della rosa (1986), film, TMDB 192, richiesta 3",
		"eminenza request adopt 3 " + h("a"),
		"suggerimento: Serie Finta (2025), serie, TMDB 7, ma non c'è una richiesta",
		"1. eminenza request add -kind tv -seasons 1 7",
		"2. eminenza request adopt -season 1 -pack ID_RICHIESTA " + h("b"),
		"eminenza request adopt -season 2 -episodes 3,4 5 " + h("c"),
		"candidato: Il nome della rosa (1986), film, TMDB 192",
		"scegli tu",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

// With no TMDB token the orphans are still listed, with a note; only the
// torrents of our category appear, and nothing is changed.
func TestOrphansCommand(t *testing.T) {
	hash := strings.Repeat("a", 40)
	f, _ := adoptSetup(t,
		qbt.Torrent{Hash: hash, Name: "Altro.Film.2000.1080p.ITA", Category: "eminenza", Progress: 1, Size: 1 << 30},
		qbt.Torrent{Hash: strings.Repeat("c", 40), Name: "Di.Radarr.2010", Category: "radarr"})
	t.Setenv("TMDB_READ_TOKEN", "")
	var out bytes.Buffer
	if err := runOrphans(nil, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "1 torrent nella categoria senza richiesta") || !strings.Contains(got, "Altro.Film.2000.1080p.ITA") ||
		!strings.Contains(got, "TMDB_READ_TOKEN non impostato") || strings.Contains(got, "Radarr") {
		t.Errorf("output:\n%s", got)
	}
	if len(f.added) != 0 || len(grabsOf(t, 1)) != 0 {
		t.Error("listing orphans changed something")
	}
	if err := runOrphans([]string{"x"}, &out, &out); err == nil {
		t.Error("orphans accepted an argument")
	}
}

// An adopted torrent is marked as such in request show and in the delete
// plan, and a delete removes it like any torrent of our category.
func TestRequestShowAndDeleteWithAdoptedTorrent(t *testing.T) {
	hash := strings.Repeat("a", 40)
	f, _ := adoptSetup(t, qbt.Torrent{Hash: hash, Name: "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", Category: "eminenza", Progress: 0.2, Size: 4 << 30,
		SavePath: "/downloads", ContentPath: "/downloads/Il.Nome.Della.Rosa.1986"})
	t.Setenv("QBT_SAVE_PATH", "/downloads")
	var out bytes.Buffer
	if err := runRequest([]string{"adopt", "-yes", "1", hash}, &out, &out); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := runRequest([]string{"show", "1"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"adottato a mano il ", "Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP", "Bluray-1080p", "download: in download, 20%",
		"torrent adottato a mano: Il.Nome.Della.Rosa.1986.1080p.BluRay.x264.ITA-GRP (film)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "punti") || strings.Contains(out.String(), "inviata il") {
		t.Errorf("show treats the adopted torrent as a search result:\n%s", out.String())
	}

	old := stdin
	t.Cleanup(func() { stdin = old })
	stdin = strings.NewReader("n\n")
	out.Reset()
	if err := runRequest([]string{"delete", "1"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), ", adottato a mano, con i file in /downloads/Il.Nome.Della.Rosa.1986") || len(f.deletes) != 0 {
		t.Errorf("delete plan:\n%s\ndeletes %v", out.String(), f.deletes)
	}
	out.Reset()
	if err := runRequest([]string{"delete", "-yes", "1"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := hash + " true"; len(f.deletes) != 1 || f.deletes[0] != want {
		t.Errorf("deletes = %v, want %s", f.deletes, want)
	}
}
