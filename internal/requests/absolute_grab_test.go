package requests

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// duckName is the name of a pack as an indexer wrote it:
// four seasons numbered across them, taken for season 1 before the parser
// read it as several seasons.
const duckName = "DuckTales   Avventure di paperi S01 04e001 100 [H264   Ita Aac] completa"

// A grab sent before the parser read its name as several seasons stays as it
// is once the name reads so (message 389, G1-1): its import fails as before,
// it is not checked again on its own, and a round of the request neither
// sends nor drops anything.
func TestGrabOfAPackOfSeveralSeasonsStaysAsItWas(t *testing.T) {
	t.Parallel()
	e := newPackEnvNamed(t, duckName)
	withLibrary(t, e, map[string]int{
		"DuckTales/DVD1/DuckTales 001 - Il tesoro del sole d'oro - Non abbandonate la nave.mp4": 100,
		"DuckTales/DVD1/DuckTales 002 - Il tesoro del sole d'oro - Viaggio nel Ronguay.mp4":     100,
	})
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, "i file sono numerati 01-02 senza stagione: apri «Risolvi…» per riconoscere le puntate con TMDB") {
		t.Fatalf("grab = %+v", g)
	}
	if rep := e.check(t); len(rep.Checks) != 0 {
		t.Errorf("failed import checked again: %+v", rep.Checks)
	}
	if _, err := e.svc.Process(context.Background(), e.req.ID, false); err != nil {
		t.Fatal(err)
	}
	grabs := e.grabs(t)
	if len(grabs) != 1 || grabs[0].State != store.GrabImportFailed {
		t.Errorf("grabs = %+v, want the one, import failed", grabs)
	}
	if st := e.seasonItem(t); st != store.StateSent {
		t.Errorf("season item = %s, want sent", st)
	}
	e.untouched(t)
}

// duckPack is part of the DuckTales pack as the torrent holds it, with the
// matching of season 1 and of season 2 (absolute_map) for its files.
var duckPack = map[string]int{
	"DuckTales/DVD1/DuckTales 050 - Il ritorno di Paperinik.mp4":                          100,
	"DuckTales/DVD1/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4":    200,
	"DuckTales/DVD1/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.it.srt": 10,
	"DuckTales/DVD5/DuckTales 066 - Il tempo dei Bassotti.mp4":                            100,
}

var duckMap = []store.MapRow{
	{Path: "DuckTales/DVD1/DuckTales 050 - Il ritorno di Paperinik.mp4", Season: 1, First: 50, Last: 50},
	{Path: "DuckTales/DVD1/DuckTales 051 - Lo specchio magico & I Bassotti in fuorigioco.mp4", Season: 1, First: 51, Last: 52},
	{Path: "DuckTales/DVD5/DuckTales 066 - Il tempo dei Bassotti.mp4", Season: 2, First: 1, Last: 1},
}

// newDuckEnv is the pack env with the DuckTales grab of season 1, the 66
// episodes TMDB has for it and the matching of the pack saved.
func newDuckEnv(t *testing.T) *monitorEnv {
	t.Helper()
	ctx := context.Background()
	e := newPackEnvNamed(t, duckName)
	var eps []store.Episode
	for i := 1; i <= 66; i++ {
		eps = append(eps, store.Episode{Season: 1, Episode: i, AirDate: e.now.AddDate(-39, 0, i)})
	}
	if err := e.st.ReplaceSeason(ctx, e.req.ID, 1, eps[0].AirDate, eps, e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetAbsoluteMap(ctx, e.req.ID, e.grab.InfoHash, store.MapAuto, duckMap); err != nil {
		t.Fatal(err)
	}
	return e
}

// A grab of a pack in absolute numbering with its matching saved is
// imported from the matching (G2-4): 051 is S01E51-E52, its subtitle
// follows, the file of season 2 stays out of the import of season 1.
func TestImportFromTheAbsoluteMap(t *testing.T) {
	t.Parallel()
	e := newDuckEnv(t)
	im, _ := withLibrary(t, e, duckPack)
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImported {
		t.Fatalf("grab = %+v", g)
	}
	season := filepath.Join(im.TVDir, "Serie Finta (2026) [tmdbid-300]", "Season 01")
	want := []string{"Serie Finta (2026) - S01E50.mp4", "Serie Finta (2026) - S01E51-E52.mp4", "Serie Finta (2026) - S01E51-E52.it.srt"}
	imports, err := e.st.Imports(context.Background(), e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, in := range imports {
		got = append(got, in.Dest)
		if in.Season != 1 || in.GrabID != g.ID {
			t.Errorf("import = %+v", in)
		}
	}
	slices.Sort(got)
	for i := range want {
		want[i] = filepath.Join(season, want[i])
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("imports = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(im.TVDir, "Serie Finta (2026) [tmdbid-300]", "Season 02")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("season 2 in the library: %v", err)
	}
	if !strings.Contains(g.Note, "3 file importati") {
		t.Errorf("note = %q", g.Note)
	}
}

// A different file where the matching puts one is never overwritten: the
// import fails with the destination in the note, and nothing is recorded.
func TestImportFromTheAbsoluteMapDestinationTaken(t *testing.T) {
	t.Parallel()
	e := newDuckEnv(t)
	im, _ := withLibrary(t, e, duckPack)
	taken := filepath.Join(im.TVDir, "Serie Finta (2026) [tmdbid-300]", "Season 01", "Serie Finta (2026) - S01E51-E52.mp4")
	if err := os.MkdirAll(filepath.Dir(taken), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(taken, []byte("altro"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, "nella destinazione c'è già un altro file") || !strings.Contains(g.Note, "S01E51-E52.mp4") {
		t.Fatalf("grab = %+v", g)
	}
	if b, _ := os.ReadFile(taken); string(b) != "altro" {
		t.Errorf("file at the destination changed: %q", b)
	}
	imports, err := e.st.Imports(context.Background(), e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range imports {
		if strings.Contains(in.Dest, "E51-E52") {
			t.Errorf("import recorded: %+v", in)
		}
	}
}

// A matching that names a file the torrent does not hold makes the import
// fail: nothing is guessed from the names.
func TestImportFromTheAbsoluteMapFileMissing(t *testing.T) {
	t.Parallel()
	e := newDuckEnv(t)
	files := maps.Clone(duckPack)
	delete(files, "DuckTales/DVD1/DuckTales 050 - Il ritorno di Paperinik.mp4")
	withLibrary(t, e, files)
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, "DuckTales 050 - Il ritorno di Paperinik.mp4 non è nel torrent o non è scaricato") {
		t.Fatalf("grab = %+v", g)
	}
}
