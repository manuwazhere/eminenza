package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

var choiceOption = regexp.MustCompile(`<option value="([0-9a-f]{40})">([^<]*)</option>`)

// choicesOf is what the form offers under «Scegli fra i torrent in Download»,
// read from the markup the server generates, in order: the hash of each
// option and its text.
func choicesOf(t *testing.T, page string) (field string, hashes, labels []string) {
	t.Helper()
	m := regexp.MustCompile(`(?s)Scegli fra i torrent in Download\s*<select name="([^"]+)">(.*?)</select>`).FindStringSubmatch(page)
	if m == nil {
		return "", nil, nil
	}
	for _, o := range choiceOption.FindAllStringSubmatch(m[2], -1) {
		hashes, labels = append(hashes, o[1]), append(labels, o[2])
	}
	return m[1], hashes, labels
}

func choiceTorrents() []view.DownloadItem {
	tor := func(c, name string, mod func(*download.Torrent)) view.DownloadItem {
		t := download.Torrent{Hash: hash40(c), Name: name, Size: 1e9, Progress: 1, State: download.StateActive, Role: download.RoleManual}
		if mod != nil {
			mod(&t)
		}
		return view.DownloadItem{T: t}
	}
	return []view.DownloadItem{
		tor("a", "Altro.Film.2000.1080p", nil),
		tor("b", "Il.Nome.Della.Rosa.1986.1080p.ITA", nil),
		tor("c", "Rosa.Rossa.2010.720p", nil),
		tor("d", "Il.Nome.Della.Rosa.1990.1080p", nil),
		tor("e", "Il.Nome.Della.Rosa.1986.Vecchio", func(t *download.Torrent) { t.Role = download.RoleRetiring }),
		tor("f", "Il.Nome.Della.Rosa.1986.Invalido", func(t *download.Torrent) { t.Invalid = true }),
		tor("1", "Il.Nome.Della.Rosa.1986.Conflitto", func(t *download.Torrent) { t.Conflict = true }),
		tor("2", "Il.Nome.Della.Rosa.1986.Controllo", func(t *download.Torrent) { t.Checking, t.Progress = true, .3 }),
		{T: download.Torrent{Hash: hash40("3"), Name: "Il.Nome.Della.Rosa.1986.Gia.Collegato", Role: download.RoleManaged}, RequestID: 5, RequestTitle: "Altro"},
	}
}

func TestTitleFormOffersTheTorrentsOfNoRequestNearestFirst(t *testing.T) {
	e := dlEnv(t, &fakeDownloads{items: choiceTorrents()})
	w := e.get("/titolo/movie/192/torrent")
	mustStatus(t, w, http.StatusOK)
	field, hashes, labels := choicesOf(t, body(w))
	if field == "" {
		t.Fatalf("no choice in the form:\n%s", body(w))
	}
	// Same title and year first, the same title with another year next, a word
	// in common, then the rest; the checking one is among the nearest, with
	// its note.
	want := []string{hash40("b"), hash40("2"), hash40("d"), hash40("c"), hash40("a")}
	if strings.Join(hashes, ",") != strings.Join(want, ",") {
		t.Fatalf("offered %v (%v), want %v", hashes, labels, want)
	}
	for i, h := range hashes {
		note := strings.Contains(labels[i], "in controllo")
		if note != (h == hash40("2")) {
			t.Errorf("%s: label %q, the note «in controllo» only for the checking one", h, labels[i])
		}
	}
	for _, gone := range []string{"Vecchio", "Invalido", "Conflitto", "Gia.Collegato"} {
		mustNotContain(t, w, gone)
	}
	// The other two ways are still there.
	mustContain(t, w, `name="sorgente"`, `type="file"`, `name="hash"`)
}

func TestTitleFormHasNoChoiceWithQBittorrentOrForARequest(t *testing.T) {
	e := newEnv(t) // no Downloads: qBittorrent
	w := e.get("/titolo/movie/192/torrent")
	mustStatus(t, w, http.StatusOK)
	mustNotContain(t, w, "Scegli fra i torrent in Download")

	// A title that has a request keeps the two ways of today (the Download
	// section links to a request), with the engine too.
	e = dlEnv(t, &fakeDownloads{items: choiceTorrents()})
	r := e.addMovie()
	mustNotContain(t, e.get(fmt.Sprintf("/richieste/%d/torrent", r.ID)), "Scegli fra i torrent in Download")

	// Nothing to choose from: no empty choice.
	e = dlEnv(t, &fakeDownloads{})
	mustNotContain(t, e.get("/titolo/movie/7/torrent"), "Scegli fra i torrent in Download")
}

func TestTitleFormSaysWhenTheEngineDoesNotAnswer(t *testing.T) {
	e := dlEnv(t, &fakeDownloads{err: http.ErrHandlerTimeout})
	w := e.get("/titolo/movie/192/torrent")
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Il motore non ha risposto", `name="hash"`)
	mustNotContain(t, w, "Scegli fra i torrent in Download")
}

func TestChoosingATorrentOfTheListMakesThePlanThroughTheHash(t *testing.T) {
	e := dlEnv(t, &fakeDownloads{items: choiceTorrents()})
	_, hashes, _ := choicesOf(t, body(e.get("/titolo/movie/192/torrent")))
	field, _, _ := choicesOf(t, body(e.get("/titolo/movie/192/torrent")))
	w := e.post("/titolo/movie/192/torrent", url.Values{field: {hashes[0]}})
	mustStatus(t, w, http.StatusOK)
	mustContain(t, w, "Collegare questo torrent?")
	if got := e.adopter.planned; len(got) != 1 || got[0].Hash != hash40("b") || got[0].Payload != nil {
		t.Fatalf("planned = %+v", got)
	}
	if _, _, a := e.adopter.counts(); a != 0 {
		t.Fatal("the plan adopted")
	}

	// One way only: the choice and a typed hash together are refused.
	w = e.post("/titolo/movie/192/torrent", url.Values{field: {hashes[0]}, "hash": {hash40("a")}})
	mustStatus(t, w, http.StatusBadRequest)
	mustContain(t, w, "una sola cosa")
	if len(e.adopter.planned) != 1 {
		t.Error("a form with two ways made a plan")
	}
}

func TestChoosingATorrentForASeriesReadsTheTargetFromTheName(t *testing.T) {
	items := []view.DownloadItem{
		{T: download.Torrent{Hash: hash40("a"), Name: "Chernobyl.S02.ITA.1080p", Size: 1e9, Progress: 1, State: download.StateActive, Role: download.RoleManual}},
		{T: download.Torrent{Hash: hash40("b"), Name: "Altro", Size: 1e9, Progress: 1, State: download.StateActive, Role: download.RoleManual}},
	}
	e := dlEnv(t, &fakeDownloads{items: items})
	page := body(e.get("/titolo/tv/87108/torrent"))
	field, hashes, _ := choicesOf(t, page)
	if len(hashes) != 2 || hashes[0] != hash40("a") {
		t.Fatalf("offered %v:\n%s", hashes, page)
	}
	// The form as the browser sends it: «Leggilo dal nome» checked, and the
	// season of the select as the fallback.
	mustContain(t, e.get("/titolo/tv/87108/torrent"), `value="nome" checked`)
	w := e.post("/titolo/tv/87108/torrent", url.Values{field: {hashes[0]}, "tipo": {"nome"}, "stagione": {"2"}})
	mustStatus(t, w, http.StatusOK)
	got := e.adopter.planned
	if len(got) != 1 || got[0].Hash != hash40("a") || got[0].Target != nil {
		t.Fatalf("planned = %+v, want the hash and the target read from the name (nil)", got)
	}
}
