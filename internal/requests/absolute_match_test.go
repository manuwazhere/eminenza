package requests

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/absolute"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/tmdb"
)

// The matching of a pack in absolute numbering (message 394, G2-5), with
// real data of DuckTales (TMDB 720) kept by internal/absolute: the 100
// names of the pack and the JSON of TMDB.

const duckData = "../absolute/testdata"

// groupsTMDB is the fake TMDB with the episode groups and the seasons in
// English. block, when set, holds EpisodeGroups until it is closed, after
// saying so on entered.
type groupsTMDB struct {
	*fakeTMDB
	en      map[int]tmdb.Season
	groups  []tmdb.EpisodeGroup
	entered chan struct{}
	block   chan struct{}
}

func (f *groupsTMDB) EpisodeGroups(ctx context.Context, id int) ([]tmdb.GroupSummary, error) {
	if f.block != nil {
		f.entered <- struct{}{}
		select {
		case <-f.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var out []tmdb.GroupSummary
	for _, g := range f.groups {
		out = append(out, tmdb.GroupSummary{ID: g.ID, Name: g.Name, EpisodeCount: len(g.Episodes)})
	}
	return out, nil
}

func (f *groupsTMDB) EpisodeGroup(_ context.Context, gid string) (tmdb.EpisodeGroup, error) {
	for _, g := range f.groups {
		if g.ID == gid {
			return g, nil
		}
	}
	return tmdb.EpisodeGroup{}, tmdb.ErrNotFound
}

func (f *groupsTMDB) SeasonIn(_ context.Context, id, n int, lang string) (tmdb.Season, error) {
	if lang != "en" {
		return tmdb.Season{}, fmt.Errorf("language %q", lang)
	}
	s, ok := f.en[n]
	if !ok {
		return tmdb.Season{}, tmdb.ErrNotFound
	}
	return s, nil
}

func readDuck(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(duckData, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func duckSeason(t *testing.T, n int, lang string) tmdb.Season {
	t.Helper()
	var dto struct {
		Episodes []struct {
			Number int    `json:"episode_number"`
			Name   string `json:"name"`
		} `json:"episodes"`
	}
	readDuck(t, fmt.Sprintf("season-%d-%s.json", n, lang), &dto)
	s := tmdb.Season{Number: n}
	for _, e := range dto.Episodes {
		s.Episodes = append(s.Episodes, tmdb.Episode{Number: e.Number, Name: e.Name})
	}
	return s
}

func duckGroup(t *testing.T, id, file string) tmdb.EpisodeGroup {
	t.Helper()
	var dto struct {
		Name   string `json:"name"`
		Groups []struct {
			Episodes []struct {
				Season int    `json:"season_number"`
				Number int    `json:"episode_number"`
				Name   string `json:"name"`
			} `json:"episodes"`
		} `json:"groups"`
	}
	readDuck(t, file, &dto)
	g := tmdb.EpisodeGroup{ID: id, Name: dto.Name}
	for _, gr := range dto.Groups { // already in order in these files
		for _, e := range gr.Episodes {
			g.Episodes = append(g.Episodes, tmdb.GroupEpisode{Season: e.Season, Number: e.Number, Name: e.Name})
		}
	}
	return g
}

// duckTorrent is the files of the pack, as the torrent holds them, each of
// one byte; rename changes the name of a file.
func duckTorrent(t *testing.T, rename map[string]string) map[string]int {
	t.Helper()
	f, err := os.Open(filepath.Join(duckData, "ducktales_files.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := sc.Text()[:strings.LastIndexByte(sc.Text(), ' ')]
		if n, ok := rename[p]; ok {
			p = n
		}
		out["DuckTales/"+p] = 1
	}
	if len(out) != 100 {
		t.Fatalf("%d files", len(out))
	}
	return out
}

// newDuckMatchEnv is the pack env with the DuckTales grab of season 1, its
// files, no matching, and a TMDB with the real seasons and groups.
func newDuckMatchEnv(t *testing.T, rename map[string]string) (*monitorEnv, *groupsTMDB, string) {
	t.Helper()
	return newDuckMatchEnvNamed(t, duckName, rename)
}

// newDuckMatchEnvNamed is newDuckMatchEnv with name as the title of the
// grab.
func newDuckMatchEnvNamed(t *testing.T, name string, rename map[string]string) (*monitorEnv, *groupsTMDB, string) {
	t.Helper()
	ctx := context.Background()
	e := newPackEnvNamed(t, name)
	ft := &groupsTMDB{fakeTMDB: &fakeTMDB{show: tmdb.Show{Details: tmdb.Details{ID: 300, Title: "Serie Finta", OriginalTitle: "DuckTales", OriginalLanguage: "en", Year: 1987},
		Seasons: []tmdb.SeasonSummary{{Number: 0}, {Number: 1}, {Number: 2}, {Number: 3}, {Number: 4}}}, seasons: map[int]tmdb.Season{}},
		en: map[int]tmdb.Season{}}
	for n := 1; n <= 4; n++ {
		ft.seasons[n] = duckSeason(t, n, "it")
		ft.en[n] = duckSeason(t, n, "en")
	}
	ft.groups = []tmdb.EpisodeGroup{duckGroup(t, "joined", "group-joined.json"), duckGroup(t, "production", "group-production.json")}
	e.svc.TMDB = ft
	var eps []store.Episode
	for _, ep := range ft.seasons[1].Episodes {
		eps = append(eps, store.Episode{Season: 1, Episode: ep.Number, AirDate: e.now.AddDate(-39, 0, ep.Number)})
	}
	if err := e.st.ReplaceSeason(ctx, e.req.ID, 1, eps[0].AirDate, eps, e.now); err != nil {
		t.Fatal(err)
	}
	im, _ := withLibrary(t, e, duckTorrent(t, rename))
	return e, ft, im.TVDir
}

func (e *monitorEnv) duckMap(t *testing.T) ([]store.MapRow, string) {
	t.Helper()
	rows, how, err := e.st.AbsoluteMap(context.Background(), e.req.ID, e.grab.InfoHash)
	if err != nil {
		t.Fatal(err)
	}
	return rows, how
}

// The import of a pack in absolute numbering waits for its matching; the
// round makes it, it is automatic (every title matches), and the import of
// season 1 takes the 65 files of season 1 with 051 as S01E51-E52.
func TestAbsolutePackMatchedOnItsOwn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, tv := newDuckMatchEnv(t, nil)
	askEverySeason(t, e)
	g := e.check(t).Checks[0].Grab
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, absoluteToMatch) || !strings.Contains(g.Note, "i file sono numerati 001-100 senza stagione: apri «Risolvi…» per riconoscere le puntate con TMDB") {
		t.Fatalf("grab = %+v", g)
	}
	e.svc.MatchPending(ctx)
	rows, how := e.duckMap(t)
	if how != store.MapAuto || len(rows) != 100 {
		t.Fatalf("map: how %q, %d rows", how, len(rows))
	}
	evs, err := e.st.Events(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(evs, func(ev store.Event) bool {
		return ev.Kind == EventAbsoluteMatched && strings.HasPrefix(ev.Message, "abbinamento con TMDB salvato (automatico, Stagioni): 100 file")
	}) {
		t.Errorf("events = %+v", evs)
	}
	if g := e.grabs(t)[0]; g.State != store.GrabCompleted {
		t.Fatalf("grab after the matching = %+v", g)
	}
	g = e.check(t).Checks[0].Grab
	if g.State != store.GrabImported || !strings.Contains(g.Note, "65 file importati") {
		t.Fatalf("grab = %+v", g)
	}
	joined := filepath.Join(tv, "Serie Finta (2026) [tmdbid-300]", "Season 01", "Serie Finta (2026) - S01E51-E52.mp4")
	if _, err := os.Stat(joined); err != nil {
		t.Error(err)
	}
	// A round after it does nothing more.
	e.svc.MatchPending(ctx)
	if g := e.grabs(t)[0]; g.State != store.GrabImported {
		t.Errorf("grab = %+v", g)
	}
}

// A file whose title is another one: no matching on its own, the note says
// to confirm it, and «Abbina con TMDB» shows the plan with the row to check;
// its confirmation saves the matching and puts the import back in the queue.
func TestAbsolutePackToConfirm(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, _, _ := newDuckMatchEnv(t, map[string]string{"DVD1/DuckTales 013 - Il mistero del fantasma.mp4": "DVD1/DuckTales 013 - Tutt'altra storia.mp4"})
	e.check(t)
	e.svc.MatchPending(ctx)
	g := e.grabs(t)[0]
	if g.State != store.GrabImportFailed || !strings.Contains(g.Note, absoluteToConfirm) || !strings.Contains(g.Note, "alcune righe non hanno un titolo che corrisponde") {
		t.Fatalf("grab = %+v", g)
	}
	if _, how := e.duckMap(t); how != "" {
		t.Fatalf("map saved on its own: %q", how)
	}
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedMatch)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Problem != "" || plan.Match == nil || plan.Match.Plan.Auto || !plan.Match.Confirmable() {
		t.Fatalf("plan: problem %q, match %+v", plan.Problem, plan.Match)
	}
	var odd []absolute.Row
	for _, r := range plan.Match.Plan.Best.Rows {
		if r.Status != absolute.OK {
			odd = append(odd, r)
		}
	}
	if len(odd) != 1 || odd[0].File.Number != 13 || odd[0].Status != absolute.Mismatch || odd[0].Season != 1 || odd[0].First != 13 {
		t.Errorf("rows to check = %+v", odd)
	}
	res, err := e.svc.DoFailed(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Grab.State != store.GrabCompleted || !strings.Contains(strings.Join(res.Lines, "\n"), "confermato") {
		t.Errorf("result = %+v", res)
	}
	if rows, how := e.duckMap(t); how != store.MapConfirmed || len(rows) != 100 {
		t.Errorf("map: how %q, %d rows", how, len(rows))
	}
	if g := e.check(t).Checks[0].Grab; g.State != store.GrabImported {
		t.Errorf("grab = %+v", g)
	}
}

// The plan made again at the confirmation differs from the one shown (TMDB
// changed a title meanwhile): nothing is saved.
func TestAbsoluteMatchChangedMeanwhile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, ft, _ := newDuckMatchEnv(t, map[string]string{"DVD1/DuckTales 013 - Il mistero del fantasma.mp4": "DVD1/DuckTales 013 - Tutt'altra storia.mp4"})
	g := e.check(t).Checks[0].Grab
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedMatch)
	if err != nil {
		t.Fatal(err)
	}
	s1 := ft.seasons[1]
	s1.Episodes[12].Name = "Tutt'altra storia"
	if _, err := e.svc.DoFailed(ctx, plan); !errors.Is(err, ErrFailedChanged) {
		t.Fatalf("err = %v, want ErrFailedChanged", err)
	}
	if _, how := e.duckMap(t); how != "" {
		t.Errorf("map saved: %q", how)
	}
	if g := e.grabs(t)[0]; g.State != store.GrabImportFailed {
		t.Errorf("grab = %+v", g)
	}
}

// TMDB is never read under the lock of the request: not by the plan, not by
// its confirmation, not by the round (which reads it twice: the plan, then
// the same plan made again to apply it).
func TestAbsoluteMatchReadsTMDBWithoutTheLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, ft, _ := newDuckMatchEnv(t, map[string]string{"DVD1/DuckTales 013 - Il mistero del fantasma.mp4": "DVD1/DuckTales 013 - Tutt'altra storia.mp4"})
	g := e.check(t).Checks[0].Grab
	plan, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedMatch)
	if err != nil {
		t.Fatal(err)
	}
	ft.entered, ft.block = make(chan struct{}), make(chan struct{})
	blocked := func(name string, want int, run func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- run() }()
		for n := 0; ; n++ {
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if n != want {
					t.Errorf("%s: TMDB read %d times, want %d", name, n, want)
				}
				return
			case <-ft.entered:
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: stuck", name)
			}
			unlock, ok := e.st.RequestLocks().TryLock(e.req.ID)
			if !ok {
				t.Errorf("%s: the lock of the request is held while TMDB is read", name)
			} else {
				unlock()
			}
			ft.block <- struct{}{}
		}
	}
	// The round: not automatic (a title differs), the note says so.
	blocked("round", 1, func() error { e.svc.MatchPending(ctx); return nil })
	if g := e.grabs(t)[0]; !strings.Contains(g.Note, absoluteToConfirm) {
		t.Fatalf("grab = %+v", g)
	}
	blocked("plan", 1, func() error { _, err := e.svc.PlanFailed(ctx, e.req.ID, g.ID, FailedMatch); return err })
	blocked("confirm", 1, func() error { _, err := e.svc.DoFailed(ctx, plan); return err })
	if _, how := e.duckMap(t); how != store.MapConfirmed {
		t.Errorf("map after the confirmation: %q", how)
	}

	// The automatic round on another pack: the plan, then the same plan
	// made again to apply it.
	e2, ft2, _ := newDuckMatchEnv(t, nil)
	askEverySeason(t, e2)
	e2.check(t)
	ft2.entered, ft2.block = make(chan struct{}), make(chan struct{})
	e, ft = e2, ft2
	blocked("automatic round", 2, func() error { e2.svc.MatchPending(ctx); return nil })
	if _, how := e2.duckMap(t); how != store.MapAuto {
		t.Errorf("map after the automatic round: %q", how)
	}
}

// A pack of several seasons has a grab for each season on the same torrent
// (deviation 13): its download is told once, the matching made for one
// grab puts the import of the others back in the queue too, and each
// season imports its own files from the same matching.
func TestAbsolutePackOfSeveralSeasonsMatchedOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e, ft, tv := newDuckMatchEnv(t, nil)
	askEverySeason(t, e)
	g2 := e.grab
	g2.ID, g2.Season = 0, 2
	if _, err := e.st.AddGrab(ctx, g2); err != nil {
		t.Fatal(err)
	}
	var eps []store.Episode
	for _, ep := range ft.seasons[2].Episodes {
		eps = append(eps, store.Episode{Season: 2, Episode: ep.Number, AirDate: e.now.AddDate(-38, 0, ep.Number)})
	}
	if err := e.st.ReplaceSeason(ctx, e.req.ID, 2, eps[0].AirDate, eps, e.now); err != nil {
		t.Fatal(err)
	}
	e.check(t)
	for _, g := range e.grabs(t) {
		if g.State != store.GrabImportFailed || !strings.Contains(g.Note, absoluteToMatch) {
			t.Fatalf("grab = %+v", g)
		}
	}
	evs, err := e.st.Events(ctx, e.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	completed := 0
	for _, ev := range evs {
		if ev.Kind == EventCompleted {
			completed++
		}
	}
	if completed != 1 {
		t.Errorf("%d events «download completato», want one for the torrent: %+v", completed, evs)
	}
	// One round: one matching, both grabs back in the queue.
	e.svc.MatchPending(ctx)
	if rows, how := e.duckMap(t); how != store.MapAuto || len(rows) != 100 {
		t.Fatalf("map: how %q, %d rows", how, len(rows))
	}
	if evs, err = e.st.Events(ctx, e.req.ID); err != nil {
		t.Fatal(err)
	}
	matched := 0
	for _, ev := range evs {
		if ev.Kind == EventAbsoluteMatched {
			matched++
		}
	}
	if matched != 1 {
		t.Errorf("%d matchings saved, want one for the torrent", matched)
	}
	for _, g := range e.grabs(t) {
		if g.State != store.GrabCompleted {
			t.Fatalf("grab after the matching = %+v", g)
		}
	}
	e.check(t)
	for _, g := range e.grabs(t) {
		want := map[int]string{1: "65 file importati", 2: "10 file importati"}[g.Season]
		if g.State != store.GrabImported || !strings.Contains(g.Note, want) {
			t.Errorf("grab of season %d = %+v", g.Season, g)
		}
	}
	for _, p := range []string{"Season 01/Serie Finta (2026) - S01E51-E52.mp4", "Season 02/Serie Finta (2026) - S02E01.mp4", "Season 02/Serie Finta (2026) - S02E10.mp4"} {
		if _, err := os.Stat(filepath.Join(tv, "Serie Finta (2026) [tmdbid-300]", p)); err != nil {
			t.Error(err)
		}
	}
}
