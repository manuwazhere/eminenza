package requests

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/schedule"
	"github.com/manuwazhere/eminenza/internal/store"
)

// RetryWorld is a season of three episodes, over, of a title marked 2160p, with
// its library, for the tests with the real scheduler (retry_test.go).
type RetryWorld struct {
	w *namedWorld
}

func NewRetryWorld(t *testing.T) *RetryWorld {
	t.Helper()
	w := newNamedWorld(t, 3, 3)
	w.svc.Bands = func(string) schedule.Policy { return WaitBands }
	w.svc.NoAutoUpgrade = true
	w.now = w.now.Truncate(time.Second) // as the database keeps it
	w.st.SetClock(func() time.Time { return w.now })
	r := &RetryWorld{w}
	r.Quality(t, 2160)
	return r
}

func (r *RetryWorld) Svc() *Service           { return r.w.svc }
func (r *RetryWorld) Store() *store.Store     { return r.w.st }
func (r *RetryWorld) Now() time.Time          { return r.w.now }
func (r *RetryWorld) Forward(d time.Duration) { r.w.now = r.w.now.Add(d) }
func (r *RetryWorld) Searches() int           { return len(r.w.ix.queries) }
func (r *RetryWorld) Restart()                { r.w.restarted() }

func (r *RetryWorld) Quality(t *testing.T, q int) {
	t.Helper()
	if err := r.w.st.SetQuality(ctx, r.w.req.ID, q); err != nil {
		t.Fatal(err)
	}
}

func (r *RetryWorld) Silent(silent bool) {
	r.w.ix.mu.Lock()
	defer r.w.ix.mu.Unlock()
	r.w.ix.statuses = []indexer.Status{{Indexer: "fake", Planned: 1, Done: 1}, {Indexer: "MagnetoDue", Planned: 1, Done: 1}}
	if silent {
		r.w.ix.statuses[1] = indexer.Status{Indexer: "MagnetoDue", Planned: 1, Timeout: time.Minute}
	}
}

// Finds puts on the site an episode (0: the pack), of gib each; without are the
// episodes a pack does not have. A magnet says it when its metadata come.
func (r *RetryWorld) Finds(t *testing.T, episode int, quality, group string, gib float64, magnet bool, without ...int) indexer.Release {
	t.Helper()
	tag, first, last := "", 1, 3
	if episode > 0 {
		tag, first, last = fmt.Sprintf("E%02d", episode), episode, episode
	}
	var files []namedFile
	for e := first; e <= last; e++ {
		if !slices.Contains(without, e) {
			files = append(files, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d.mkv", e), []int{e}, gib})
		}
	}
	return r.w.put(t, "Serie.Finta.S01"+tag+"."+quality+".WEB-DL.x265.ITA-"+group, files, magnet)
}

// Lands completes what is on its way, and the monitor imports it.
func (r *RetryWorld) Lands(t *testing.T) { t.Helper(); r.w.arrive(t) }

// Sent are the groups of all the downloads made, in order.
func (r *RetryWorld) Sent(t *testing.T) string {
	t.Helper()
	var out []string
	for _, g := range grabsOf(t, &env{st: r.w.st}, r.w.req.ID) {
		out = append(out, g.Title[strings.LastIndex(g.Title, "-")+1:])
	}
	return strings.Join(out, " ")
}

// Library is what is there: each episode with the group of its file.
func (r *RetryWorld) Library(t *testing.T) string {
	t.Helper()
	imports, err := r.w.st.Imports(ctx, r.w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, im := range imports {
		g := r.w.grabNow(t, im.GrabID)
		out = append(out, fmt.Sprint(im.Episode)+g.Title[strings.LastIndex(g.Title, "-")+1:])
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// Rows are the library rows, by episode.
func (r *RetryWorld) Rows(t *testing.T) map[int]store.Schedule {
	t.Helper()
	rows, err := r.w.st.Schedules(ctx, r.w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]store.Schedule{}
	for _, row := range rows {
		if row.Kind == store.ScheduleLibrary {
			out[row.Episode] = row
		}
	}
	return out
}

// Chooses is «Usa questa» of a person.
func (r *RetryWorld) Chooses(t *testing.T, rel indexer.Release, episodes ...int) {
	t.Helper()
	r.w.takeHand(t, rel, episodes...)
}

// Free is the free space of the disk, with a guard of 100 GiB.
func (r *RetryWorld) Free(gib int64) {
	r.w.svc.UpgradeMinFree = 100 << 30
	r.w.svc.FreeSpace = func(string) (int64, error) { return gib << 30, nil }
}

// Holds keeps the download of an episode on its way, or lets it go on.
func (r *RetryWorld) Holds(t *testing.T, episode int, held bool) {
	t.Helper()
	for _, g := range grabsOf(t, &env{st: r.w.st}, r.w.req.ID) {
		if g.Episode == episode {
			r.w.mute[g.InfoHash] = held
		}
	}
}

// Blocks makes the download of an episode a blocked one.
func (r *RetryWorld) Blocks(t *testing.T, episode int) {
	t.Helper()
	for _, g := range grabsOf(t, &env{st: r.w.st}, r.w.req.ID) {
		if g.Episode == episode {
			if err := r.w.st.SetGrabState(ctx, g.ID, store.GrabStalled); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// NotHad makes the file of a release one that its site does not give, or gives.
func (r *RetryWorld) NotHad(rel indexer.Release, not bool) {
	r.w.ix.mu.Lock()
	defer r.w.ix.mu.Unlock()
	r.w.ix.failTitle = map[string]bool{rel.Title: not}
}

// Gone takes the releases of a group off the site.
func (r *RetryWorld) Gone(group string) {
	r.w.site = slices.DeleteFunc(r.w.site, func(rel indexer.Release) bool { return strings.HasSuffix(rel.Title, "-"+group) })
}
