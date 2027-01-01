package requests

import (
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// «Usa questa» says which episodes a release has, those missing among them, and
// that its numbers and its titles do not agree (message 558, 2).
func TestAChoiceSaysItsEpisodes(t *testing.T) {
	t.Parallel()
	const title = "Serie.Finta.S01.720p.WEB-DL.x264.ITA-U"
	names := func(real ...int) (out []namedFile) {
		for i, e := range real {
			out = append(out, numbered(i+1, e))
		}
		return out
	}
	extra := namedFile{"Serie Finta - Il finale.mkv", nil, 1}
	for _, c := range []struct {
		name   string
		files  []namedFile
		magnet bool // seen: it was judged before
		seen   bool
		want   PlanInside
		warns  string
	}{
		{"some are there", names(1, 2, 3, 4), false, false, PlanInside{Known: true, Episodes: []int{1, 2, 3, 4}, Asked: true, Gives: []int{3, 4}, Lacks: []int{5}}, ""},
		{"a file that does not say it", append(names(1, 2, 3), extra), false, false, PlanInside{Known: true, Episodes: []int{1, 2, 3}, Unread: 1, Asked: true, Gives: []int{3}, Lacks: []int{4, 5}}, ""},
		{"another order", names(2, 3, 1, 4), false, false, PlanInside{Known: true, Episodes: []int{1, 2, 3, 4}, Asked: true, Gives: []int{3, 4}, Lacks: []int{5}},
			"nei file il numero e il titolo sono di puntate diverse (la S01E01 ha il titolo della S01E02, e altri 2 file fanno lo stesso)"},
		{"a magnet", names(1, 2, 3, 4), true, false, PlanInside{}, "l'elenco dei file non è ancora noto"},
		{"a magnet seen before", names(1, 2, 3, 4), true, true, PlanInside{Known: true, Episodes: []int{1, 2, 3, 4}, Asked: true, Gives: []int{3, 4}, Lacks: []int{5}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 5)
			w.tmdbTitled(t, true)
			w.thereAs(t, 1, 1, "1080p", "A", "torrent")
			w.thereAs(t, 2, 2, "1080p", "B", "torrent")
			r := w.put(t, title, c.files, c.magnet)
			if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 0, []store.FoundRelease{{ReleaseID: r.ID(), InfoHash: r.InfoHash, Status: store.FoundAccepted, Title: title, Size: r.Size, FoundAt: w.now}}); err != nil {
				t.Fatal(err)
			}
			if c.seen {
				w.svc.keepLayout(r.ID(), r.InfoHash, mustLayout(t, title, c.files))
			}
			plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, ReleaseID: r.ID(), Replace: true})
			if err != nil {
				t.Fatal(err)
			}
			got := *plan.Inside
			if got.Known != c.want.Known || got.Unread != c.want.Unread || got.Asked != c.want.Asked || !slices.Equal(got.Episodes, c.want.Episodes) ||
				!slices.Equal(got.Gives, c.want.Gives) || !slices.Equal(got.Lacks, c.want.Lacks) {
				t.Errorf("inside %+v, want %+v", got, c.want)
			}
			if all := strings.Join(plan.Warnings, "; "); (c.warns == "") != (all == "") && !strings.Contains(all, "un solo file") || !strings.Contains(all, c.warns) {
				t.Errorf("warnings %q, want %q", all, c.warns)
			}
		})
	}
}

func mustLayout(t *testing.T, title string, files []namedFile) []download.File {
	t.Helper()
	out, ok := layoutOf(indexer.Payload{Torrent: torrentOfFiles(title, files)})
	if !ok {
		t.Fatal("not a .torrent")
	}
	return out
}
