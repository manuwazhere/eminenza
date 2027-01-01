package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func swapFixture(t *testing.T) (*Store, int64) {
	t.Helper()
	s := open(t)
	r, _, err := s.AddRequest(context.Background(), Request{Kind: "movie", TMDBID: 192, Title: "Rosa"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s, r.ID
}

func swapFiles() []SwapFile {
	return []SwapFile{
		{Temp: "/lib/.Rosa.eminenza-1-0.mkv", Dest: "/lib/Rosa.mkv", Source: "/dl/r.mkv", Method: "hardlink", Size: 10},
		{Temp: "/lib/.Rosa.eminenza-1-1.srt", Dest: "/lib/Rosa.it.srt", Source: "/dl/r.srt", Method: "copy", Size: 2, Subtitle: true},
	}
}

func idents() map[string]FileIdent {
	return map[string]FileIdent{"/lib/Rosa.mkv": {Dev: 7, Ino: 1 << 63}, "/lib/Rosa.it.srt": {Dev: 7, Ino: 22}}
}

func TestBeginSwapStoresJournalAsGiven(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	old := []string{"/lib/Rosa.en.srt", "/lib/Rosa.avi"}
	id, err := s.BeginSwap(ctx, req, 5, swapFiles(), old)
	if err != nil {
		t.Fatal(err)
	}
	sws, err := s.ListSwaps(ctx)
	if err != nil || len(sws) != 1 {
		t.Fatalf("ListSwaps = %+v, %v", sws, err)
	}
	sw := sws[0]
	if sw.ID != id || sw.RequestID != req || sw.NewGrabID != 5 || sw.State != SwapPlacing {
		t.Errorf("header = %+v", sw)
	}
	if !reflect.DeepEqual(sw.Files, swapFiles()) || !reflect.DeepEqual(sw.Old, old) {
		t.Errorf("files %+v old %v", sw.Files, sw.Old)
	}
	if all, _ := s.ListSwaps(ctx); len(all) != 1 {
		t.Errorf("ListSwaps = %d", len(all))
	}
	if ok, _ := s.HasSwap(ctx, req); !ok {
		t.Error("HasSwap = false")
	}
	if ok, _ := s.HasSwapForGrab(ctx, 5); !ok {
		t.Error("HasSwapForGrab(5) = false")
	}
	if ok, _ := s.HasSwapForGrab(ctx, 6); ok {
		t.Error("HasSwapForGrab(6) = true")
	}
	if ok, _ := s.HasSwap(ctx, req+99); ok {
		t.Error("HasSwap of another request = true")
	}
	if _, err := s.BeginSwap(ctx, req, 5, swapFiles(), nil); !errors.Is(err, ErrSwapExists) {
		t.Errorf("second BeginSwap = %v, want ErrSwapExists", err)
	}
	if sws, _ := s.ListSwaps(ctx); len(sws) != 1 || len(sws[0].Files) != 2 {
		t.Errorf("a refused BeginSwap left rows: %+v", sws)
	}
}

func TestBeginSwapIsOneTransaction(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	dup := append(swapFiles(), swapFiles()[0]) // same dest twice: the third insert fails
	if _, err := s.BeginSwap(ctx, req, 5, dup, nil); err == nil {
		t.Fatal("BeginSwap with a repeated dest worked")
	}
	if all, _ := s.ListSwaps(ctx); len(all) != 0 {
		t.Errorf("a failed BeginSwap left %d swaps", len(all))
	}
}

func TestCommitSwapReplacesImports(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	for _, d := range []string{"/lib/Rosa.mkv", "/lib/Rosa.en.srt"} {
		if err := s.AddImport(ctx, Import{RequestID: req, GrabID: 1, Source: "/dl/old", Dest: d, Method: "hardlink"}); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.BeginSwap(ctx, req, 5, swapFiles(), []string{"/lib/Rosa.en.srt"})
	if err != nil {
		t.Fatal(err)
	}
	var ran bool
	err = s.CommitSwap(ctx, id, idents(), []int64{1}, func(tx *Store) error { ran = true; return nil })
	if err != nil || !ran {
		t.Fatalf("CommitSwap = %v (extra ran %v)", err, ran)
	}
	ims, _ := s.Imports(ctx, req)
	if len(ims) != 2 || ims[0].GrabID != 5 || ims[1].GrabID != 5 {
		t.Fatalf("imports = %+v", ims)
	}
	got := map[string]Import{}
	for _, im := range ims {
		got[im.Dest] = im
	}
	if im := got["/lib/Rosa.it.srt"]; im.Method != "copy" || im.Source != "/dl/r.srt" || im.Size != 2 {
		t.Errorf("subtitle import = %+v", im)
	}
	sw, err := s.Swap(ctx, id)
	if err != nil || sw.State != SwapCommitted {
		t.Fatalf("swap = %+v, %v", sw, err)
	}
	if sw.Files[0].Dev != 7 || sw.Files[0].Ino != 1<<63 || sw.Files[1].Ino != 22 {
		t.Errorf("idents = %+v", sw.Files)
	}
	if err := s.CommitSwap(ctx, id, idents(), nil, nil); !errors.Is(err, ErrSwapState) {
		t.Errorf("second CommitSwap = %v, want ErrSwapState", err)
	}
	if err := s.FinishSwap(ctx, id); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.ListSwaps(ctx); len(all) != 0 {
		t.Error("journal not deleted")
	}
	var n int
	for _, tb := range []string{"library_swap_files", "library_swap_old"} {
		s.db.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&n)
		if n != 0 {
			t.Errorf("%s keeps %d rows", tb, n)
		}
	}
	if err := s.FinishSwap(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("second FinishSwap = %v, want ErrNotFound", err)
	}
}

// A dest already taken by a row that is not replaced fails the transaction:
// nothing changes, the swap stays placing.
func TestCommitSwapConflictRollsBack(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	for g, d := range map[int64]string{1: "/lib/Rosa.en.srt", 2: "/lib/Rosa.it.srt"} {
		if err := s.AddImport(ctx, Import{RequestID: req, GrabID: g, Source: "/dl/old", Dest: d, Method: "hardlink"}); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.BeginSwap(ctx, req, 5, swapFiles(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var ran bool
	// grab 1 is replaced, grab 2 owns a new dest and is not.
	err = s.CommitSwap(ctx, id, idents(), []int64{1}, func(tx *Store) error { ran = true; return nil })
	if err == nil {
		t.Fatal("CommitSwap with a dest conflict worked")
	}
	if ran {
		t.Error("extra ran after the conflict")
	}
	ims, _ := s.Imports(ctx, req)
	if len(ims) != 2 {
		t.Errorf("imports = %+v, want the two old ones", ims)
	}
	sw, _ := s.Swap(ctx, id)
	if sw.State != SwapPlacing || sw.Files[0].Dev != 0 || sw.Files[0].Ino != 0 {
		t.Errorf("swap after a failed commit = %+v", sw)
	}
}

func TestCommitSwapExtraErrorRollsBack(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	id, _ := s.BeginSwap(ctx, req, 5, swapFiles(), nil)
	boom := errors.New("boom")
	if err := s.CommitSwap(ctx, id, idents(), nil, func(tx *Store) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("CommitSwap = %v", err)
	}
	if ims, _ := s.Imports(ctx, req); len(ims) != 0 {
		t.Errorf("imports = %+v", ims)
	}
	if sw, _ := s.Swap(ctx, id); sw.State != SwapPlacing {
		t.Errorf("state = %s", sw.State)
	}
}

func TestCommitSwapNeedsAnIdentForEveryFile(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	id, _ := s.BeginSwap(ctx, req, 5, swapFiles(), nil)
	err := s.CommitSwap(ctx, id, map[string]FileIdent{"/lib/Rosa.mkv": {1, 2}}, nil, nil)
	if err == nil {
		t.Fatal("CommitSwap with a missing ident worked")
	}
	if err := s.CommitSwap(ctx, 999, idents(), nil, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown swap = %v", err)
	}
}

// Part of a larger transaction: the caller's Tx joins.
func TestCommitSwapJoinsTheCallersTransaction(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	id, _ := s.BeginSwap(ctx, req, 5, swapFiles(), nil)
	boom := errors.New("boom")
	err := s.Tx(ctx, func(tx *Store) error {
		if err := tx.CommitSwap(ctx, id, idents(), nil, nil); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if sw, _ := s.Swap(ctx, id); sw.State != SwapPlacing {
		t.Errorf("state = %s after a rolled back Tx", sw.State)
	}
}

func TestSwapJournalCascadesWithTheRequest(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	if _, err := s.BeginSwap(ctx, req, 5, swapFiles(), []string{"/lib/x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, tb := range []string{"library_swaps", "library_swap_files", "library_swap_old"} {
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&n)
		if n != 0 {
			t.Errorf("%s keeps %d rows", tb, n)
		}
	}
}

// The method is a guess until the file is placed, and the ident follows the
// temporary file when recovery makes it again.
func TestSetSwapFileMethodAndIdent(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	id, err := s.BeginSwap(ctx, req, 5, swapFiles(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSwapFileMethod(ctx, id, "/lib/Rosa.mkv", "copy"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSwapFileMethod(ctx, id, "/lib/nope.mkv", "copy"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown file: %v", err)
	}
	if err := s.CommitSwap(ctx, id, idents(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSwapFileMethod(ctx, id, "/lib/Rosa.mkv", "hardlink"); !errors.Is(err, ErrNotFound) {
		t.Errorf("method changed after the commit: %v", err)
	}
	if err := s.SetSwapFileIdent(ctx, id, "/lib/Rosa.mkv", FileIdent{Dev: 9, Ino: 99}); err != nil {
		t.Fatal(err)
	}
	sw, _ := s.Swap(ctx, id)
	if sw.Files[0].Method != "copy" || sw.Files[0].Dev != 9 || sw.Files[0].Ino != 99 || sw.Files[1].Ino != 22 {
		t.Errorf("files = %+v", sw.Files)
	}
}

func TestReplacementsSavedReadAndDeleted(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	if got, err := s.Replacements(ctx, 9); err != nil || len(got) != 0 {
		t.Fatalf("Replacements of nothing = %v, %v", got, err)
	}
	if err := s.SaveReplacement(ctx, req, 9, 3, []string{"/lib/b.srt", "/lib/a.mkv"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReplacement(ctx, req, 9, 4, []string{"/lib/c.mkv"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReplacement(ctx, req, 10, 3, []string{"/lib/other.mkv"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Replacements(ctx, 9)
	want := map[int64][]string{3: {"/lib/a.mkv", "/lib/b.srt"}, 4: {"/lib/c.mkv"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Replacements = %v, %v; want %v (sorted, only grab 9)", got, err, want)
	}
	if err := s.DeleteReplacements(ctx, 9); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Replacements(ctx, 9); len(got) != 0 {
		t.Errorf("after delete: %v", got)
	}
	if got, _ := s.Replacements(ctx, 10); len(got) != 1 {
		t.Errorf("another new grab lost its rows: %v", got)
	}
	if err := s.DeleteReplacements(ctx, 9); err != nil {
		t.Errorf("deleting nothing: %v", err)
	}
}

func TestReplacementsGoWithTheRequest(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	if err := s.SaveReplacement(ctx, req, 9, 3, []string{"/lib/a.mkv"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRequest(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Replacements(ctx, 9); len(got) != 0 {
		t.Errorf("rows left after the request is deleted: %v", got)
	}
}

// The confirmed replacement survives everything but the commit of the swap.
func TestCommitSwapDeletesTheReplacement(t *testing.T) {
	s, req := swapFixture(t)
	ctx := context.Background()
	if err := s.SaveReplacement(ctx, req, 5, 3, []string{"/lib/old.mkv"}); err != nil {
		t.Fatal(err)
	}
	id, err := s.BeginSwap(ctx, req, 5, swapFiles(), []string{"/lib/old.mkv"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Replacements(ctx, 5); len(got) != 1 {
		t.Fatalf("rows gone at BeginSwap: %v", got)
	}
	if err := s.CommitSwap(ctx, id, idents(), nil, func(tx *Store) error { return errors.New("boom") }); err == nil {
		t.Fatal("commit should fail")
	}
	if got, _ := s.Replacements(ctx, 5); len(got) != 1 {
		t.Fatalf("rows gone after a rolled back commit: %v", got)
	}
	if err := s.CommitSwap(ctx, id, idents(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Replacements(ctx, 5); len(got) != 0 {
		t.Errorf("rows left after the commit: %v", got)
	}
}
