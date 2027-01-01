package requests

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/release"
)

// The files of a larger release often do not name the show (message 544). What
// their names say is imported, each episode from its file; what they do not say
// takes nothing away from the library.
var namesWithoutTheShow = []struct {
	file string // of the episode %d
	read bool
}{
	{"1x%02d Titolo.avi", true},
	{"S01E%02d - Titolo.mkv", true},
	{"%02d - Titolo.avi", false},
}

// tvFiles is the content of the videos under dir, by the end of their names
// ("S01E01"), and fails for one that stands for several episodes.
func tvFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := strings.TrimSuffix(d.Name(), filepath.Ext(p))
		if eps := release.Parse(name).Episodes; len(eps) != 1 {
			t.Errorf("%s stands for the episodes %v", d.Name(), eps)
		}
		b, _ := os.ReadFile(p)
		out[name[strings.LastIndex(name, " ")+1:]] = string(b)
		return nil
	})
	return out
}

// The release found for the missing episode has five others that are there.
func TestLargerReleaseWhoseFilesDoNotNameTheShow(t *testing.T) {
	t.Parallel()
	for _, c := range namesWithoutTheShow {
		t.Run(c.file, func(t *testing.T) {
			w := newWorld(t, 8, 6)
			for _, e := range []int{1, 2, 3, 4, 6} {
				w.thereAs(t, e, e, "720p", "A", "torrent")
			}
			var names []string
			for e := range 6 {
				names = append(names, "="+fmt.Sprintf(c.file, e+1))
			}
			w.offer(t, 1, 6, "1080p", "B", names...)
			for range 3 {
				w.search(t)
				w.finish(t)
			}
			want := "1A 2A 3A 4A 6A"
			if c.read {
				want = "1B 2B 3B 4B 5B 6B"
			}
			if got := w.holds(t); got != want {
				t.Errorf("library %q, want %q", got, want)
			}
			if got := tvFiles(t, w.im.TVDir); len(got) != len(strings.Fields(want)) {
				t.Errorf("%d files for %q: %v", len(got), want, got)
			}
		})
	}
}

// The same for the automatic replacement of a download of six episodes.
func TestUpgradeOfSixEpisodesWhoseFilesDoNotNameTheShow(t *testing.T) {
	t.Parallel()
	for _, c := range namesWithoutTheShow {
		t.Run(c.file, func(t *testing.T) {
			dests, files := map[string]int{}, map[string]string{}
			r := up1080("E01-E06")
			for e := 1; e <= 6; e++ {
				dests[fmt.Sprintf("Serie Finta (2025) - S01E%02d.mkv", e)] = e
				files[r.Title+"/"+fmt.Sprintf(c.file, e)] = fmt.Sprintf("NEW%d", e)
			}
			sw := newShowWorld(t, "Serie.Finta.S01E01-E06.720p.WEB-DL.x264.ITA-OLD", dests)
			sw.results = []indexer.Release{r}
			if res := sw.upgrade(t); res.Status != UpgradeSent {
				t.Fatalf("result = %+v, want sent", res)
			}
			sw.completeSent(t, r.InfoHash, files)
			for range 3 {
				sw.check(t)
			}
			got := tvFiles(t, sw.im.TVDir)
			for e := 1; e <= 6; e++ {
				if content := got[fmt.Sprintf("S01E%02d", e)]; content == "" || strings.HasPrefix(content, "NEW") != c.read || c.read && content != fmt.Sprintf("NEW%d", e) {
					t.Errorf("episode %d: %q", e, content)
				}
			}
			if len(got) != 6 {
				t.Errorf("%d files: %v", len(got), got)
			}
		})
	}
}
