package requests

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// A choice by hand that takes the place of another one still on its way, which
// was to replace what is in the library: when its import stops, the ways out
// still know what it was to replace (message 562, 3).
func TestAChoiceOverAnotherOnItsWayKnowsWhatItReplaces(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"titles", "numbers", "retry", "match"} {
		t.Run(way, func(t *testing.T) {
			w := newNamedWorld(t, 3, 3)
			w.tmdbTitled(t, true)
			old := w.thereAs(t, 1, 3, "720p", "A", "torrent")
			first, err := w.adoptPlan(t, "Serie.Finta.S01.1080p.ITA-X", nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.svc.Adopt(ctx, first); err != nil {
				t.Fatal(err)
			}
			plan, err := w.adoptPlan(t, "Serie.Finta.S01.2160p.ITA-H", nil)
			if err != nil {
				t.Fatal(err)
			}
			for e := 1; e <= 3; e++ {
				f := numbered(e, e)
				switch way {
				case "titles", "numbers":
					f = numbered(e, e%3+1)
				case "match":
					f.name = fmt.Sprintf("%02d - %s.mkv", e, []string{"Il pilota", "Le nozze", "Tutta un'altra cosa"}[e-1])
				}
				w.files[plan.InfoHash] = append(w.files[plan.InfoHash], f)
			}
			if _, err := w.svc.Adopt(ctx, plan); err != nil {
				t.Fatal(err)
			}
			if g := w.grabOf(t, "X"); g.State != store.GrabReplaced {
				t.Fatalf("the first choice is %s", g.State)
			}
			w.known(t, true)
			folder, files := w.folderOf(w.grabOf(t, "H")), map[string]string{}
			for _, f := range w.files[plan.InfoHash] {
				files[folder+"/"+f.name] = f.truth()
			}
			w.complete(t, plan.InfoHash, files)
			gone := filepath.Join(w.downloads(), folder, w.files[plan.InfoHash][0].name)
			content, _ := os.ReadFile(gone)
			if way == "retry" {
				if err := os.Remove(gone); err != nil {
					t.Fatal(err)
				}
			}
			before := w.snap(t)
			w.check(t)
			w.check(t)
			if g := w.grabOf(t, "H"); g.State != store.GrabImportFailed {
				t.Fatalf("the download is %s, %q; want it to stop", g.State, g.Note)
			}
			if now := w.snap(t); !now.sameLibrary(before) || w.grabNow(t, old.ID).State != store.GrabImported {
				t.Fatalf("the library changed, the old one is %s:\n%s", w.grabNow(t, old.ID).State, now)
			}
			w.restarted()
			switch way {
			case "titles":
				w.resolve(t, "H", FailedTitles)
			case "numbers":
				w.resolve(t, "H", FailedNumbers)
			case "match":
				w.resolve(t, "H", FailedMatch)
			case "retry":
				write(t, gone, string(content))
				if n, err := w.svc.RetryImports(ctx, w.req.ID); err != nil || n != 1 {
					t.Fatalf("RetryImports: %d, %v", n, err)
				}
			}
			for range 3 {
				w.check(t)
			}
			if g := w.grabOf(t, "H"); g.State != store.GrabImported {
				t.Errorf("the download is %s, %q; want imported", g.State, g.Note)
			}
			if g := w.grabNow(t, old.ID); g.State != store.GrabReplaced || w.has(old.InfoHash) {
				t.Errorf("the old one is %s, %q", g.State, g.Note)
			}
			w.all(t, "1-3")
			if way != "numbers" {
				w.right(t)
			}
			imports, _ := w.st.Imports(ctx, w.req.ID)
			for _, im := range imports {
				if im.GrabID == old.ID {
					t.Errorf("a file of the old one stays: %s", im.Dest)
				}
			}
			if saved, _ := w.st.Replacements(ctx, w.grabOf(t, "H").ID); len(saved) > 0 {
				t.Errorf("the replacement is still saved: %v", saved)
			}
			w.noJournal(t, "after")
		})
	}
}
