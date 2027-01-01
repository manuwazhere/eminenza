package requests

import (
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/release"
	"github.com/manuwazhere/eminenza/internal/store"
)

// The plan of «Usa questa» for a torrent whose files a person matched before: it
// says what the import will do (finding R5). Its last download went with the season,
// and the matching with it: the person is asked again.
func TestThePlanOfAReleaseMatchedBefore(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 4, 4)
	w.tmdbTitled(t, true)
	if err := w.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, w.req.ID, []store.Item{{Season: 2}}) }); err != nil {
		t.Fatal(err) // a request of two seasons: one alone cannot be deleted by itself
	}
	r := w.otherOrder(t, "O", "1080p", false, 2, 3, 1, 4)
	w.round(t, true)
	w.arrive(t)
	w.resolve(t, "O", FailedNumbers) // the wrong one
	w.check(t)
	if wrong := w.wrongFiles(t); len(wrong) != 3 {
		t.Fatalf("setup: %v", wrong)
	}
	// The person sees it, deletes the season and asks for it again.
	d := w.deleter()
	d.Torrents, d.SavePath, d.TVDir, d.MoviesDir = w.svc.Torrents, w.downloads(), w.im.TVDir, w.im.MoviesDir
	dp, err := d.PlanSeason(ctx, w.req.ID, 1, DeleteAll)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Execute(ctx, dp); err != nil {
		t.Fatal(err)
	}
	if err := w.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, w.req.ID, []store.Item{{Season: 1}}) }); err != nil {
		t.Fatal(err)
	}
	sd := w.svc.TMDB.(*groupsTMDB).seasons[1]
	var eps []store.Episode
	titles := map[int][2]string{}
	for i, e := range sd.Episodes {
		eps = append(eps, store.Episode{Season: 1, Episode: e.Number, AirDate: e.AirDate, Runtime: 50, Title: e.Name})
		titles[i+1] = [2]string{e.Name, ""}
	}
	if err := w.st.ReplaceSeason(ctx, w.req.ID, 1, w.now, eps, w.now); err != nil {
		t.Fatal(err)
	}
	if err := w.st.SetTitles(ctx, w.req.ID, 1, titles); err != nil {
		t.Fatal(err)
	}
	w.all(t, "")
	if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 0, []store.FoundRelease{{ReleaseID: r.ID(), InfoHash: r.InfoHash, Status: store.FoundAccepted, Title: r.Title, Size: r.Size, FoundAt: w.now}}); err != nil {
		t.Fatal(err)
	}
	plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, ReleaseID: r.ID(), Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join(plan.Warnings, "; ")
	t.Logf("the plan says: %s", said)
	if _, err := w.svc.Adopt(ctx, plan); err != nil {
		t.Fatal(err)
	}
	w.arrive(t)
	g := w.grabOf(t, "O")
	if !strings.Contains(said, "a download finito ti si chiede quale vale") || !TitlesApart(g.Note) {
		t.Errorf("the plan says %q, and the download is %s, %q", said, g.State, g.Note)
	}
	w.resolve(t, "O", FailedTitles) // the wrong choice is mended
	w.check(t)
	w.all(t, "1-4")
	w.right(t)
}

// While another season uses the torrent the matching stays, and the plan says it,
// with the episodes.
func TestThePlanOfAReleaseMatchedAndStillThere(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 3, 3)
	w.tmdbTitled(t, true)
	plan, err := w.adoptPlan(t, "Serie.Finta.S01-S02.1080p.WEB-DL.x264.ITA-H", &AdoptTarget{Season: 1})
	if err != nil {
		t.Fatal(err)
	}
	hash := plan.InfoHash
	w.files[hash] = []namedFile{numbered(1, 2), numbered(2, 1), numbered(3, 3)}
	if err := w.st.Tx(ctx, func(tx *store.Store) error { return tx.AddItems(ctx, w.req.ID, []store.Item{{Season: 2}}) }); err != nil {
		t.Fatal(err)
	}
	if _, err := w.st.AddGrab(ctx, store.Grab{RequestID: w.req.ID, Season: 2, ReleaseID: "two", InfoHash: hash, Title: plan.Name, State: store.GrabImported}); err != nil {
		t.Fatal(err)
	}
	folder := plan.Name + "/"
	var rows []store.MapRow
	for i, f := range w.files[hash] {
		rows = append(rows, store.MapRow{Path: folder + f.name, Season: 1, First: i + 1, Last: i + 1})
	}
	if err := w.st.SetAbsoluteMap(ctx, w.req.ID, hash, store.MapConfirmed, rows); err != nil {
		t.Fatal(err)
	}
	var files []download.File
	for _, f := range w.files[hash] {
		files = append(files, download.File{Name: folder + f.name, Size: 1 << 30, Wanted: true})
	}
	again := AdoptPlan{Request: w.req, Target: &AdoptTarget{Season: 1}, Title: plan.Name, Name: plan.Name, Pack: true}
	again.InfoHash = hash
	w.svc.adoptWarnings(ctx, &again, release.Parse(plan.Name), files, w.downloads())
	said := strings.Join(again.Warnings, "; ")
	if !strings.Contains(said, "sono già abbinati") || !strings.Contains(said, "S01E01.Le.nozze.mkv → S01E01") || strings.Contains(said, "ti si chiede") || len(again.Imports) != 3 {
		t.Errorf("the plan says %q, imports %d", said, len(again.Imports))
	}
}
