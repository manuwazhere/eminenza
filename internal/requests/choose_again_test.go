package requests

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// What the note of a replacement not valid any more says can be done: «Usa
// questa» on a release whose import failed plans again what it takes the place of,
// on what is there now, and the import starts again (message 589, 2; findings 1.3
// and 3.14).

// A replacement in reverse that failed: «Riprova» does not import it beside what is
// there, and «Usa questa» brings it back, one file at the end.
func TestAReverseSwapThatFailedIsChosenAgain(t *testing.T) {
	t.Parallel()
	for _, ext := range bothExt {
		t.Run(ext, func(t *testing.T) {
			be := newBackEnv(t)
			be.revive(t)
			be.complete(t, be.a.InfoHash, map[string]string{"Rosa.1986.A/a" + ext: "A-VIDEO"})
			src := filepath.Join(be.downloads(), "Rosa.1986.A", "a"+ext)
			if err := os.Rename(src, src+".away"); err != nil { // the disk does not give it, once
				t.Fatal(err)
			}
			be.check(t)
			if err := os.Rename(src+".away", src); err != nil {
				t.Fatal(err)
			}
			before := be.snap(t).Files
			for range 2 { // as many times as one likes
				if _, err := be.svc.RetryImports(ctx, be.req.ID); !errors.Is(err, ErrReplacementChanged) {
					t.Fatalf("retry: %v", err)
				}
				be.check(t)
			}
			if a := be.grabNow(t, be.a.ID); a.State != store.GrabImportFailed || a.Note != replacementChangedNote || fmt.Sprint(be.snap(t).Files) != fmt.Sprint(before) {
				t.Fatalf("after the retry A is %s %q, library %v", a.State, a.Note, be.snap(t).Files)
			}
			be.revive(t)
			for range 3 {
				be.check(t)
			}
			a, b := be.grabNow(t, be.a.ID), be.grabNow(t, be.b.ID)
			if a.State != store.GrabImported || b.State != store.GrabReplaced || b.RemovePending {
				t.Errorf("A %s %q, B %s %q, to go %v", a.State, a.Note, b.State, b.Note, b.RemovePending)
			}
			var videos []string
			for name, data := range be.snap(t).Files {
				if !strings.HasSuffix(name, ".srt") {
					videos = append(videos, data)
				}
			}
			if fmt.Sprint(videos) != "[A-VIDEO]" {
				t.Errorf("videos of the film in the library: %v", be.snap(t))
			}
		})
	}
}

// The way the note says, walked to the end, by each of the releases it may be on:
// chosen by hand or sent by the automatic replacement, its torrent still there or
// not, with what it was to replace still in the library or changed.
func TestAFailedImportIsChosenAgain(t *testing.T) {
	t.Parallel()
	for _, auto := range []bool{false, true} {
		for _, torrent := range []bool{true, false} {
			t.Run(fmt.Sprintf("automatic %v, torrent there %v", auto, torrent), func(t *testing.T) {
				w := newNamedWorld(t, 3, 3)
				old := w.thereAs(t, 1, 3, "720p", "A", "torrent")
				r := w.season(t, "", "1080p", "H", 1, 3)
				cr := ChooseRequest{RequestID: w.req.ID, Season: 1, ReleaseID: r.ID(), Replace: true}
				found := []store.FoundRelease{{ReleaseID: r.ID(), InfoHash: r.InfoHash, Status: store.FoundAccepted, Title: r.Title, Size: r.Size, FoundAt: w.now}}
				choose := func() error {
					if err := w.st.ReplaceFound(ctx, w.req.ID, 1, 0, found); err != nil {
						t.Fatal(err)
					}
					plan, err := w.svc.PlanChoose(ctx, cr)
					if err != nil {
						return err
					}
					if len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != old.ID || !plan.Replaces[0].Imported {
						t.Errorf("the plan replaces %+v, want the old one alone", plan.Replaces)
					}
					_, err = w.svc.Adopt(ctx, plan)
					return err
				}
				if auto {
					k, _, _ := LibraryEpisode(ctx, w.st, old)
					w.upgraded(t, k)
				} else if err := choose(); err != nil {
					t.Fatal(err)
				}
				w.known(t, true)
				w.im.Link = func(string, string) error { return errors.New("no space left on device") }
				w.ends(t, "H")
				w.im.Link = nil
				h := w.grabOf(t, "H")
				if h.State != store.GrabImportFailed {
					if auto {
						t.Skipf("an automatic replacement that fails is %s", h.State)
					}
					t.Fatalf("setup: H is %s %q", h.State, h.Note)
				}
				// The library changes meanwhile (a subtitle recorded by another import).
				if err := w.st.AddImport(ctx, store.Import{RequestID: w.req.ID, GrabID: old.ID, Season: 1, Episode: 1, Source: "/x.srt", Dest: w.im.TVDir + "/x.srt", Method: "hardlink"}); err != nil {
					t.Fatal(err)
				}
				if _, err := w.svc.RetryImports(ctx, w.req.ID); !errors.Is(err, ErrReplacementChanged) {
					t.Fatalf("retry: %v", err)
				}
				if !torrent {
					w.drop(h.InfoHash)
				}
				if err := choose(); err != nil {
					t.Fatalf("the note says %q, and «Usa questa» answers %q", w.grabNow(t, h.ID).Note, err)
				}
				w.known(t, true)
				w.ends(t, "H")
				h = w.grabNow(t, h.ID)
				if o := w.grabNow(t, old.ID); h.State != store.GrabImported || o.State != store.GrabReplaced || o.RemovePending {
					t.Errorf("H is %s %q, the old one %s, to go %v", h.State, h.Note, o.State, o.RemovePending)
				}
				w.library(t, h, h, h)
			})
		}
	}
}

// Its own swap stopped halfway: a person looks at the library first.
func TestAReleaseWithItsSwapHalfwayIsNotChosenAgain(t *testing.T) {
	t.Parallel()
	be := newBackEnv(t)
	be.revive(t)
	if err := be.st.SetGrabState(ctx, be.a.ID, store.GrabImportFailed); err != nil {
		t.Fatal(err)
	}
	if _, err := be.st.BeginSwap(ctx, be.req.ID, be.a.ID, []store.SwapFile{{Temp: "/t", Dest: "/d", Source: "/s", Method: "hardlink"}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := be.svc.PlanAdopt(ctx, AdoptRequest{RequestID: be.req.ID, Revive: be.a.ID, Replace: true}); !errors.Is(err, ErrReviveHalfway) || !IsUserError(err) {
		t.Errorf("%v, want the refusal", err)
	}
}
