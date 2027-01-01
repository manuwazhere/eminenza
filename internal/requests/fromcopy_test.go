package requests

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// fromCopy says that the data were restored at at.
func fromCopy(t *testing.T, st *store.Store, at time.Time) {
	t.Helper()
	if err := st.SetSetting(ctx, config.FromCopyMark, strconv.FormatInt(at.Unix(), 10)); err != nil {
		t.Fatal(err)
	}
}

// A title of a copy whose file is not in the library is not fetched again by the
// automatic replacement. Never restored, or imported after, all is as before.
func TestAFileGoneSinceTheCopyIsNotReplaced(t *testing.T) {
	later := time.Now().AddDate(1, 0, 0)
	for _, c := range []struct {
		name  string
		at    time.Time
		there bool
		want  UpgradeStatus
	}{
		{"gone", later, false, UpgradeSkipped},
		{"there", later, true, UpgradeSent},
		{"never restored", time.Time{}, false, UpgradeSent},
		{"imported after", time.Unix(1, 0), false, UpgradeSent},
	} {
		t.Run(c.name, func(t *testing.T) {
			uw := newUpgradeWorld(t)
			uw.offer(rel(upNew1080, 4*gib, 10))
			if !c.at.IsZero() {
				fromCopy(t, uw.st, c.at)
			}
			if !c.there {
				if err := os.Remove(filepath.Join(movieDir(uw.swapEnv), "Il nome della rosa (1986).mkv")); err != nil {
					t.Fatal(err)
				}
			}
			res := uw.upgrade(t)
			if res.Status != c.want {
				t.Fatalf("%+v", res)
			}
			if c.want == UpgradeSkipped && (uw.searches() != 0 || res.Note != upgradeFileGone || len(uw.grabsOf(t)) != 1) {
				t.Errorf("%d searches, note %q", uw.searches(), res.Note)
			}
		})
	}
}

// A replacement of the copy finds in the library a file that is not the one it
// knows: the file stays. The new one itself, imported between the copy and the
// restore, is no other file.
func TestASwapOfACopyLeavesAnotherFile(t *testing.T) {
	for _, c := range []struct {
		name, now string
		restored  bool
		want      string
	}{
		{"another", "un altro film, messo dopo", true, "un altro film, messo dopo"},
		{"the one it knows", "OLD-VIDEO", true, "NEW-VIDEO!"},
		{"the new one", "NEW-VIDEO!", true, "NEW-VIDEO!"},
		{"never restored", "un altro film, messo dopo", false, "NEW-VIDEO!"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newSwapEnv(t, false)
			if err := w.st.DeleteGrab(ctx, w.monitorEnv.grab.ID); err != nil {
				t.Fatal(err)
			}
			w.downloads()
			old := w.grab(t, 0, 0, upOld720, store.GrabImported)
			dest := filepath.Join(movieDir(w), "Il nome della rosa (1986).mkv")
			w.oldFile(t, old, dest, "OLD-VIDEO", 0, 0)
			w.replaced(t, old)
			g := w.grab(t, 0, 0, upNew1080, store.GrabDownloading)
			w.torrent(t, g, map[string]string{upNew1080 + "/new.mkv": "NEW-VIDEO!"})
			write(t, dest, c.now)
			if c.restored {
				fromCopy(t, w.st, time.Now().AddDate(1, 0, 0))
			}
			w.check(t)
			got, err := readFile(dest)
			if err != nil || got != c.want {
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				t.Fatalf("in the library %q, %v; grabs %+v", got, err, grabs)
			}
		})
	}
}

// A swap cut after its commit, in a copy: the old files are not of anybody known
// any more, and neither one goes nor is written over.
func TestASwapCutHalfwayInACopyRemovesNothing(t *testing.T) {
	w := newSwapEnv(t, false)
	dir := movieDir(w)
	old, dest := filepath.Join(dir, "vecchio.mkv"), filepath.Join(dir, "nuovo.mkv")
	source := filepath.Join(t.TempDir(), "s.mkv")
	write(t, old, "di altri")
	write(t, dest, "di altri anche questo")
	write(t, source, "nuovo")
	g := w.grab(t, 0, 0, upNew1080, store.GrabImported)
	id, err := w.st.BeginSwap(ctx, w.req.ID, g.ID, []store.SwapFile{{Temp: filepath.Join(dir, ".t.tmp"), Dest: dest, Source: source, Method: "hardlink"}}, []string{old, dest})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.st.CommitSwap(ctx, id, map[string]store.FileIdent{dest: {Dev: 1, Ino: 1}}, nil, func(*store.Store) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := w.st.Adapt(ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.recoverSwaps(ctx); err != nil && !errors.Is(err, errSwapStuck) {
		t.Fatal(err)
	}
	a, _ := readFile(old)
	b, _ := readFile(dest)
	if a != "di altri" || b != "di altri anche questo" {
		t.Errorf("%q, %q", a, b)
	}
	if grabs, _ := w.st.Grabs(ctx, w.req.ID); !strings.HasPrefix(grabs[len(grabs)-1].Note, swapStuckNote) {
		t.Errorf("not said: %+v", grabs)
	}
}
