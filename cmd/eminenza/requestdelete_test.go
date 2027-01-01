package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/config"

	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Torrents already gone are listed apart, never under "Resta:", which is for
// what really stays.
func TestPrintDeletePlanAlreadyRemoved(t *testing.T) {
	plan := requests.DeletePlan{
		Request: store.Request{ID: 3, Kind: "movie", TMDBID: 5, Title: "Witchhammer"},
		Torrents: []requests.TorrentPlan{
			{Title: "Witchhammer.1080p", Remove: true, Name: "Witchhammer.1080p", DeleteFiles: true, ContentPath: "/downloads/W"},
			{Title: "Witchhammer.720p", Gone: true, Note: "sostituito a mano e già tolto da qBittorrent"},
			{Title: "Condiviso", Note: "tenuto: serve anche alla richiesta 4"},
		},
	}
	var out bytes.Buffer
	printDeletePlan(&out, plan)
	got := out.String()
	resta := strings.Index(got, "Resta:")
	gone := strings.Index(got, "Già rimosso in precedenza:")
	if resta < 0 || gone < resta {
		t.Fatalf("sections out of place:\n%s", got)
	}
	if !strings.Contains(got[resta:gone], "Condiviso: tenuto") || strings.Contains(got[resta:gone], "Witchhammer.720p") {
		t.Errorf("Resta: section:\n%s", got[resta:gone])
	}
	if !strings.Contains(got[gone:], "Witchhammer.720p: sostituito a mano e già tolto da qBittorrent") {
		t.Errorf("Già rimosso section:\n%s", got[gone:])
	}

	// Only gone torrents: no "Resta:" at all.
	plan.Torrents = plan.Torrents[1:2]
	out.Reset()
	printDeletePlan(&out, plan)
	if strings.Contains(out.String(), "Resta:") || !strings.Contains(out.String(), "Già rimosso in precedenza:") {
		t.Errorf("only gone:\n%s", out.String())
	}
}

// A folder kept because of files that are not ours is named, with the files;
// a torrent with no path never prints an empty one.
func TestPrintDeletePlanLeftoversAndNoPath(t *testing.T) {
	plan := requests.DeletePlan{
		Request: store.Request{ID: 3, Kind: "tv", TMDBID: 67070, Title: "Fleabag"},
		Torrents: []requests.TorrentPlan{
			{Title: "Magnet", Remove: true, Name: "Magnet", Note: "il torrent non ha ancora ricevuto i metadati: non c'è nessun file da togliere"},
		},
		Junk:      []string{"/series/Altra/.DS_Store"},
		Leftovers: []library.Leftover{{Dir: "/series/Fleabag (2016) [tmdbid-67070]", Names: []string{".DS_Store", "poster.jpg"}}},
	}
	var out bytes.Buffer
	printDeletePlan(&out, plan)
	got := out.String()
	for _, want := range []string{
		"la cartella /series/Fleabag (2016) [tmdbid-67070] non verrà toccata, restano in cartella: .DS_Store, poster.jpg",
		"verranno rimossi anche: /series/Altra/.DS_Store",
		"il torrent non ha ancora ricevuto i metadati: non c'è nessun file da togliere",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, `""`) {
		t.Errorf("empty path printed:\n%s", got)
	}
}

func TestPrintAdoptPlanReplacesInItalian(t *testing.T) {
	plan := requests.AdoptPlan{
		Request: store.Request{ID: 3, Kind: "tv", Title: "Fleabag"},
		Title:   "Fleabag.S01", Target: &requests.AdoptTarget{}, InQBT: true,
		Replaces: []requests.ReplacePlan{{Grab: store.Grab{Title: "Vecchio", State: store.GrabDownloading}, Note: "verrà rimosso"}},
	}
	var out bytes.Buffer
	printAdoptPlan(&out, plan)
	if !strings.Contains(out.String(), "- Vecchio (in download): verrà rimosso") || strings.Contains(out.String(), "[downloading]") {
		t.Errorf("output:\n%s", out.String())
	}
}

// changingReader answers the confirmation, and before that runs change: what
// happens while the person reads the plan.
type changingReader struct {
	change func()
	answer *strings.Reader
}

func (c *changingReader) Read(p []byte) (int, error) {
	if c.change != nil {
		c.change()
		c.change = nil
	}
	return c.answer.Read(p)
}

// The request gets a download while the plan is on the screen (the
// scheduler sent one): the confirmation deletes nothing, says why in Italian
// and the command exits with 1.
func TestRequestDeleteThatChangedMeanwhile(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "eminenza.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	req, _, err := st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986}, []store.Item{{}})
	if err != nil {
		t.Fatal(err)
	}
	in := &changingReader{answer: strings.NewReader("s\n"), change: func() {
		if _, err := st.AddGrab(ctx, store.Grab{RequestID: req.ID, ReleaseID: "guid:x", InfoHash: strings.Repeat("a", 40), Title: "Arrivato.Dopo", Method: "torrent"}); err != nil {
			t.Error(err)
		}
	}}
	var stdout, stderr bytes.Buffer
	code := runSub(func(args []string, stdout, stderr io.Writer) error {
		return requestDelete(ctx, config.Config{}, st, args, in, stdout, stderr)
	}, []string{"-db-only", fmt.Sprint(req.ID)}, &stdout, &stderr)
	if code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if got := stderr.String(); !strings.Contains(got, "errore: la richiesta è cambiata dopo il piano") || !strings.Contains(got, "conferma di nuovo") {
		t.Errorf("stderr = %q", got)
	}
	if strings.Contains(stdout.String(), "eliminata") {
		t.Errorf("stdout says it was deleted:\n%s", stdout.String())
	}
	if _, err := st.Request(ctx, req.ID); err != nil {
		t.Errorf("the request is gone: %v", err)
	}
}

// R21d: the plan of a show on the command line is by season too, nothing
// hidden: the summary, the folder once, the names of its files and the
// torrents one level more inside.
func TestPrintDeletePlanOfAShowBySeason(t *testing.T) {
	dir := "/tv/Serie (1998)/Season 01"
	plan := requests.DeletePlan{
		Request: store.Request{ID: 72, Kind: "tv", TMDBID: 105, Title: "Serie", Year: 1998},
		Mode:    requests.DeleteAll,
		Library: []requests.LibraryPlan{
			{Season: 1, Path: dir + "/Serie (1998) - S01E01.mkv", Remove: true},
			{Season: 1, Path: dir + "/Serie (1998) - S01E02.mkv", Remove: true},
		},
		Torrents: []requests.TorrentPlan{{Season: 1, Name: "Serie.S01", ContentPath: "/downloads/Serie.S01", Remove: true, DeleteFiles: true}},
	}
	var out bytes.Buffer
	printDeletePlan(&out, plan)
	want := `Verrà rimosso:
  - la richiesta dal database (stati, release trovate e scartate, invii, eventi)
  Stagione 1: 2 file dalla libreria, 1 torrent con i file
    dalla libreria, in /tv/Serie (1998)/Season 01:
      - Serie (1998) - S01E01.mkv
      - Serie (1998) - S01E02.mkv
    - il torrent "Serie.S01", con i file in /downloads/Serie.S01
`
	if got := out.String(); !strings.Contains(got, want) {
		t.Errorf("plan:\n%s\nwant in it:\n%s", got, want)
	}
}
