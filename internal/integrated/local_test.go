package integrated

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/catalog"
)

// «Definizioni tue»: a good file is saved, one that does not read or is
// too large is not; the same id again is an update with its differences,
// confirmed only as shown; an indexer of it searches with it, stops when
// the file changes on the disk and starts again when the change is
// confirmed; a file in use cannot be deleted.
// The file is changed by hand to another domain, and the indexer stops; then a
// third version of it is uploaded. The differences are from the definition that
// was confirmed, not from the file on the disk: the new domain is told, and the
// credentials do not go there without a word (review of message 548, 6).
func TestAnUploadOverAFileChangedByHandTellsTheNewDomain(t *testing.T) {
	s := newSite(t)
	st := openStore(t)
	dataDir := t.TempDir()
	a := &Admin{Set: New(Options{Store: st, LocalDir: filepath.Join(dataDir, LocalDir)}), DataDir: dataDir}
	ctx := context.Background()
	good := strings.Replace(string(definition(t)), "https://finto.example/", s.srv.URL+"/", 1)
	if _, err := a.Upload(ctx, []byte(good)); err != nil {
		t.Fatal(err)
	}
	ix, _, err := a.Add(ctx, "finto", AddOptions{Origin: "local"})
	if err != nil {
		t.Fatal(err)
	}
	byHand := strings.Replace(good, s.srv.URL+"/", "https://altro.example/", 1)
	p := filepath.Join(dataDir, LocalDir, "finto.yml")
	if err := os.WriteFile(p, []byte(byHand), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := a.Upload(ctx, []byte(strings.Replace(byHand, "name: Tracker finto", "name: Tracker finto tre", 1)))
	if err != nil || res.Pending == nil {
		t.Fatalf("upload: %+v, %v", res, err)
	}
	u := *res.Pending
	if !u.DomainChanged() || u.NewBase != "https://altro.example/" || !slices.Contains(u.NewHosts, "altro.example") || u.Indexer.DefSHA != ix.DefSHA {
		t.Errorf("the plan says %s -> %s, new hosts %v; want the new domain told", u.OldBase, u.NewBase, u.NewHosts)
	}
	// The file changes again before the confirmation: another plan.
	if err := os.WriteFile(p, []byte(byHand+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfirmUpload(ctx, "finto", u.From, u.NewSHA); !errors.Is(err, ErrUpdateChanged) {
		t.Errorf("confirmed over another file: %v", err)
	}
	if u, err = a.PendingUpload(ctx, "finto"); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfirmUpload(ctx, "finto", u.From, u.NewSHA); err != nil {
		t.Fatal(err)
	}
	if row, _ := st.FindIndexer(ctx, "finto"); row.DefSHA != u.NewSHA || row.Name != "Tracker finto tre" {
		t.Errorf("row = %+v", row)
	}
}

func TestOwnDefinitions(t *testing.T) {
	s := newSite(t)
	st := openStore(t)
	dataDir := t.TempDir()
	a := &Admin{Set: New(Options{Store: st, LocalDir: filepath.Join(dataDir, LocalDir)}), DataDir: dataDir}
	ctx := context.Background()
	good := strings.Replace(string(definition(t)), "https://finto.example/", s.srv.URL+"/", 1)

	if _, err := a.Upload(ctx, []byte("id: [rotto")); err == nil {
		t.Error("a file that does not read was saved")
	}
	if _, err := a.Upload(ctx, make([]byte, MaxLocalSize+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
	if fs, _ := a.LocalFiles(ctx); len(fs) != 0 {
		t.Fatalf("files after the refused uploads: %+v", fs)
	}
	res, err := a.Upload(ctx, []byte(good))
	if err != nil || !res.Saved || res.ID != "finto" {
		t.Fatalf("good upload: %+v %v", res, err)
	}
	fs, _ := a.LocalFiles(ctx)
	if len(fs) != 1 || fs[0].ID != "finto" || fs[0].Err != "" || !fs[0].Verdict.Supported() {
		t.Fatalf("files %+v", fs)
	}
	ix, pr, err := a.Add(ctx, "finto", AddOptions{Origin: "local"})
	if err != nil || pr.Count == 0 || ix.Origin != "local" {
		t.Fatalf("add from the own definition: %+v %+v %v", ix, pr, err)
	}
	if err := a.DeleteLocal(ctx, "finto"); !errors.Is(err, ErrLocalInUse) {
		t.Errorf("delete in use: %v", err)
	}

	// The same id again: an update, confirmed only as shown.
	newer := strings.Replace(good, "name: Tracker finto", "name: Tracker finto mio", 1)
	res, err = a.Upload(ctx, []byte(newer))
	if err != nil || res.Saved || res.Pending == nil || res.Pending.Indexer.ID != ix.ID {
		t.Fatalf("upload again: %+v %v", res, err)
	}
	u := *res.Pending
	if err := a.ConfirmUpload(ctx, "finto", u.Indexer.DefSHA, "altro"); !errors.Is(err, ErrUpdateChanged) {
		t.Errorf("confirm of another plan: %v", err)
	}
	if err := a.ConfirmUpload(ctx, "finto", u.Indexer.DefSHA, u.NewSHA); err != nil {
		t.Fatal(err)
	}
	row, _ := st.FindIndexer(ctx, "finto")
	if row.Name != "Tracker finto mio" || row.DefSHA != catalog.BlobSHA([]byte(newer)) {
		t.Errorf("row after the confirmation: %+v", row)
	}
	if b, _ := a.LocalDefinition("finto"); string(b) != newer {
		t.Error("file not replaced")
	}
	if _, _, err := a.Set.Search(ctx, film); err != nil {
		t.Fatalf("search: %v", err)
	}

	// Changed on the disk from outside: the indexer stops.
	p := filepath.Join(dataDir, LocalDir, "finto.yml")
	byHand := strings.Replace(newer, "name: Tracker finto mio", "name: Tracker finto a mano", 1)
	if err := os.WriteFile(p, []byte(byHand), 0o600); err != nil {
		t.Fatal(err)
	}
	_, sts, _ := a.Set.Search(ctx, film)
	if len(sts) != 1 || len(sts[0].Errors) == 0 || !strings.Contains(errors.Join(sts[0].Errors...).Error(), "cambiato sul disco") {
		t.Fatalf("search with the file changed: %+v", sts)
	}
	u, err = a.Update(ctx, ix.ID)
	if err != nil || u.Kind != UpdateDisk || !u.Waiting() || u.Auto() {
		t.Fatalf("update of the disk: %+v %v", u, err)
	}
	if err := a.Apply(ctx, ix.ID, row.DefSHA, u.NewSHA); err != nil {
		t.Fatal(err)
	}
	if _, sts, _ := a.Set.Search(ctx, film); len(sts) != 1 || len(sts[0].Errors) != 0 {
		t.Fatalf("search after the confirmation: %+v", sts)
	}
	if err := a.Delete(ctx, ix.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteLocal(ctx, "finto"); err != nil {
		t.Fatal(err)
	}
	if fs, _ := a.LocalFiles(ctx); len(fs) != 0 {
		t.Errorf("files after the delete: %+v", fs)
	}
}
