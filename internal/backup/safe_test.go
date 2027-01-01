package backup

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
)

var errKilled = errors.New("killed")

func noStop() { StopAt = func(string) error { return nil } }

// sums are the files under dir by what they have in them.
func sums(t *testing.T, dir string) map[[32]byte]string {
	t.Helper()
	out := map[[32]byte]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			must(t, err)
			out[sha256.Sum256(b)] = p
		}
		return nil
	})
	return out
}

// asideMode is the mode of the folders of what was put aside.
func asideMode(data string, mode os.FileMode) {
	os.Chmod(data+"/messi-da-parte", 0o700)
	l, _ := filepath.Glob(data + "/messi-da-parte/*")
	for _, p := range append(l, data+"/messi-da-parte") {
		os.Chmod(p, mode)
	}
}

// Whatever happens to a restore, the database of before and its link.key are
// whole somewhere: in the data folder or among what was put aside.
func TestTheDataOfBeforeAreNeverLost(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	defer noStop()
	// What goes wrong at a step: nothing, or something that makes it fail there.
	wrong := map[string]func(data string){
		"stopped": func(string) {},
		// As a second confirmation cut after its RemoveAll.
		"what was prepared is lost": func(data string) { os.RemoveAll(data + "/ripristino/dati") },
		"one of them is lost":       func(data string) { os.Remove(data + "/ripristino/dati/eminenza.db") },
		"one of them is bent":       func(data string) { os.WriteFile(data+"/ripristino/dati/link.key", []byte("x"), 0o600) },
		// A full disk: nothing new can be written, a rename still goes.
		"the journal cannot be written": func(data string) { os.Mkdir(data+"/ripristino/diario.json.tmp", 0o700) },
		"nothing can be put aside":      func(data string) { asideMode(data, 0o500) },
		"confirmed again": func(data string) {
			r := &Restore{DataDir: data, Log: quiet}
			if err := r.Confirm(context.Background(), nil, "", ""); err == nil {
				t.Error("confirmed twice")
			}
			if _, err := r.Open(context.Background(), strings.NewReader("x")); err == nil {
				t.Error("another copy taken")
			}
		},
	}
	total := 0
	ready, _ := e.prepared(t, nil)
	write(t, ready+"/link.key", "la chiave di prima") // unlike any other file
	for name, spoil := range wrong {
		for _, kill := range []bool{true, false} { // and stopped there, or not
			for n := 1; ; n++ {
				data := filepath.Join(t.TempDir(), "data")
				must(t, os.CopyFS(data, os.DirFS(ready)))
				before := map[string][32]byte{}
				for _, f := range []string{"eminenza.db", "link.key"} {
					b, err := os.ReadFile(filepath.Join(data, f))
					must(t, err)
					before[f] = sha256.Sum256(b)
				}
				safe := func(when string) {
					t.Helper()
					here := sums(t, data)
					for f, sum := range before {
						p, ok := here[sum]
						rel, _ := filepath.Rel(data, p)
						if !ok || rel != f && !strings.HasPrefix(rel, asideDir+"/") {
							t.Fatalf("%s at step %d (kill %v), %s: %s of before is at %q", name, n, kill, when, f, rel)
						}
					}
				}
				steps := 0
				StopAt = func(string) error {
					if steps++; steps >= n { // up to there it was looked at with a smaller n
						safe("while it goes on")
					}
					if steps == n {
						spoil(data)
						if kill {
							return errKilled
						}
					}
					return nil
				}
				r, err := Apply(data, quiet)
				over := steps < n
				noStop()
				safe("after it")
				for range 3 {
					if err == nil {
						break
					}
					os.Remove(data + "/ripristino/diario.json.tmp") // the disk is good again
					asideMode(data, 0o700)
					r, err = Apply(data, quiet)
					safe("at the next start")
				}
				if err != nil {
					t.Fatalf("%s at step %d: it never ends: %v", name, n, err)
				}
				if !r.Done { // everything is as it was
					b, err := os.ReadFile(data + "/eminenza.db")
					must(t, err)
					if r.Error != "" && sha256.Sum256(b) != before["eminenza.db"] {
						t.Fatalf("%s at step %d: another database in place", name, n)
					}
				}
				ForgetFailure(data, quiet)
				safe("once forgotten")
				if there(data + "/ripristino") {
					t.Errorf("%s at step %d: something is left", name, n)
				}
				if _, err := Apply(data, quiet); err != nil {
					t.Fatal(err)
				}
				safe("at last")
				total++
				asideMode(data, 0o700)
				os.RemoveAll(data)
				if over {
					break
				}
			}
		}
	}
	t.Logf("%d restores", total)
}

// Files that are not those of the journal go aside, not away.
func TestWhatIsNotOfTheCopyIsNotRemoved(t *testing.T) {
	data := t.TempDir()
	write(t, data+"/ripristino/non-riuscito.txt", "no")
	write(t, data+"/ripristino/dati/eminenza.db", "di chi?")
	ForgetFailure(data, quiet)
	l, _ := filepath.Glob(data + "/messi-da-parte/*/eminenza.db")
	if len(l) != 1 || there(data+"/ripristino") {
		t.Fatalf("%q", l)
	}
	if b, _ := os.ReadFile(l[0]); string(b) != "di chi?" {
		t.Errorf("%q", b)
	}
}

// A restored installation is another one: the old one, still at work on the same
// folder, and the new make each their own, and neither removes those of the other.
func TestARestoredInstallationIsAnotherOne(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	data, _ := e.prepared(t, nil)
	_, err := Apply(data, quiet)
	must(t, err)
	st, err := store.Open(store.DBPath(data))
	must(t, err)
	defer st.Close()
	b := &Service{DataDir: data, Store: st, Log: quiet, Now: e.Now, Folder: e.Folder, InUse: e.InUse, Version: "nuova"}
	for range 9 {
		e.at = e.at.AddDate(0, 0, 1)
		must(t, b.Daily(t.Context()))
		must(t, e.Daily(t.Context()))
	}
	made := map[string]int{}
	l, err := list(e.copies, "")
	must(t, err)
	for _, c := range l {
		s, err := readSheet(filepath.Join(e.copies, c.Name))
		must(t, err)
		made[s.Version]++
	}
	if made["prova"] != 7 || made["nuova"] != 7 {
		t.Errorf("%v", made)
	}
	// Without any sign the folder is not the right one for the new either.
	must(t, os.Remove(e.copies+"/.eminenza-copie"))
	if err := b.Make(t.Context()); !errors.Is(err, ErrNoSign) {
		t.Errorf("no sign: %v", err)
	}
}

func TestTheSignIsWrittenWhole(t *testing.T) {
	e := install(t)
	id, err := e.id(t.Context())
	must(t, err)
	p := e.copies + "/.eminenza-copie"
	must(t, os.WriteFile(p, []byte("un'altra\n"), 0o644))
	other := t.TempDir() + "/prima"
	must(t, os.Link(p, other)) // written over, it would change here too
	write(t, e.copies+"/.syncthing..eminenza-copie.tmp", "a metà")
	must(t, e.Adopt(t.Context()))
	b, err := os.ReadFile(p)
	must(t, err)
	if string(b) != "un'altra\n"+id+"\n" {
		t.Errorf("%q", b)
	}
	if b, _ := os.ReadFile(other); string(b) != "un'altra\n" {
		t.Errorf("written in place: %q", b)
	}
	if n := e.names(t); len(n) != 1 {
		t.Errorf("files %q", n)
	}
}

// The clock went ahead and came back: one copy a day all the same.
func TestACopyOfADayToCome(t *testing.T) {
	e := install(t)
	ctx := t.Context()
	must(t, e.Daily(ctx))
	today := e.at
	e.at = today.AddDate(1, 0, 0)
	must(t, e.Daily(ctx))
	ahead := e.Status().Name
	e.at = today
	for d := range 9 {
		e.at = today.AddDate(0, 0, d)
		for range 3 {
			e.at = e.at.Add(10 * time.Minute)
			must(t, e.Daily(ctx))
		}
		if st := e.Status(); st.Last.After(e.at) || st.Last.Format("20060102") != e.at.Format("20060102") {
			t.Fatalf("day %d: the last is %v", d, st.Last)
		}
	}
	if n := e.names(t); len(n) != 7+1+1 || !slices.Contains(n, ahead) { // the one ahead and the sign besides
		t.Errorf("%d files %q", len(n), n)
	}
}

func TestACopyThatWorksByItselfIsRefused(t *testing.T) {
	for _, q := range []string{
		`CREATE TRIGGER x AFTER INSERT ON settings WHEN NEW.key = 'RESTORED' BEGIN DELETE FROM settings WHERE key = 'RESTORED'; UPDATE engine_torrents SET paused = 0; END`,
		`CREATE VIEW x AS SELECT 1`,
		`CREATE VIRTUAL TABLE x USING fts5(a)`,
	} {
		e := install(t)
		must(t, store.CheckTables(t.Context(), store.DBPath(e.DataDir)))
		query(t, e.DataDir, q)
		must(t, e.Make(t.Context()))
		r := &Restore{DataDir: t.TempDir(), Log: quiet}
		if _, err := r.Take(t.Context(), filepath.Join(e.copies, e.Status().Name)); !errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v", q, err)
		}
	}
}

// A copy that arrives slowly holds nobody else, and a second one is told so.
func TestACopyThatArrivesSlowly(t *testing.T) {
	e := install(t)
	must(t, e.Make(t.Context()))
	whole, err := os.ReadFile(filepath.Join(e.copies, e.Status().Name))
	must(t, err)
	r := &Restore{DataDir: t.TempDir(), Log: quiet}
	_, err = r.Open(t.Context(), strings.NewReader(string(whole)))
	must(t, err)
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { _, err := r.Open(t.Context(), pr); done <- err }()
	pw.Write(whole[:10])
	free := make(chan bool, 1)
	go func() { _, ok := r.Opened(); free <- ok }()
	select {
	case ok := <-free:
		if !ok {
			t.Error("the one opened before is gone before the new one is there")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("everything waits for the copy that arrives")
	}
	if _, err := r.Open(t.Context(), strings.NewReader("x")); !errors.Is(err, ErrArriving) || strings.Contains(Text(err), "log") {
		t.Errorf("a second one: %v", err)
	}
	pw.Write(whole[10:])
	pw.Close()
	must(t, <-done)

	// Confirmed while another arrives: the confirmed one stays.
	pr, pw = io.Pipe()
	go func() { _, err := r.Open(t.Context(), pr); done <- err }()
	pw.Write(whole[:10])
	p, err := r.Plan(t.Context(), nil)
	must(t, err)
	must(t, r.Confirm(t.Context(), nil, "", p.Token))
	pw.Write(whole[10:])
	pw.Close()
	if err := <-done; !errors.Is(err, ErrPending) || there(r.DataDir+"/ripristino/in-arrivo") {
		t.Errorf("over a confirmed one: %v", err)
	}
	if err := r.Confirm(t.Context(), nil, "", p.Token); !errors.Is(err, ErrPending) {
		t.Errorf("confirmed twice: %v", err)
	}
	if done, err := Apply(r.DataDir, quiet); err != nil || !done.Done {
		t.Errorf("%+v, %v", done, err)
	}
}

// A disk that does not answer holds one call, not one more at every try.
func TestCallsOnADiskThatHangsDoNotPileUp(t *testing.T) {
	hang := make(chan bool)
	var calls atomic.Int32
	f := func(context.Context) (int, error) { calls.Add(1); <-hang; return 1, nil }
	for range 5 {
		if _, err := within(t.Context(), "/fermo", 20*time.Millisecond, f); !errors.Is(err, ErrStuck) {
			t.Fatal(err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d calls", n)
	}
	if n, err := within(t.Context(), "/altro", time.Second, func(context.Context) (int, error) { return 2, nil }); n != 2 || err != nil {
		t.Errorf("another place: %d, %v", n, err)
	}
	close(hang)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if n, err := within(t.Context(), "/fermo", time.Second, f); err == nil && n == 1 {
			break
		} else if time.Now().After(end) {
			t.Fatalf("it answers again: %d, %v", n, err)
		}
	}
}

func TestTheWaitGrowsAfterOneFailureUponAnother(t *testing.T) {
	var p pace
	now := time.Now()
	var waits []time.Duration
	for range 7 {
		from := now
		for !p.due("/a", now) {
			now = now.Add(time.Minute)
		}
		waits = append(waits, now.Sub(from))
		p.did(ErrNoSpace)
	}
	if fmt.Sprint(waits) != "[0s 10m0s 20m0s 40m0s 1h20m0s 2h0m0s 2h0m0s]" {
		t.Errorf("%v", waits)
	}
	if !p.due("/b", now) {
		t.Error("another folder waits")
	}
	p.did(nil)
	if p.wait() != retry {
		t.Errorf("after a good one: %v", p.wait())
	}
}

// Without room in the folder nothing is asked of the database.
func TestTheRoomIsLookedAtBeforeTheWork(t *testing.T) {
	e := install(t)
	must(t, e.Daily(t.Context()))
	// The last copy as big as the disk will never be (a file with a hole).
	name := filepath.Join(e.copies, e.Status().Name)
	must(t, os.Truncate(name, 1<<50))
	fi, err := os.Stat(name)
	must(t, err)
	if fi.Size() != 1<<50 {
		t.Skip("no such file here")
	}
	write(t, e.DataDir+"/copia-in-corso/segno", "") // one takes it away first
	e.at = e.at.AddDate(0, 0, 1)
	if err := e.Daily(t.Context()); !errors.Is(err, ErrNoSpace) {
		t.Fatal(err)
	}
	if !there(e.DataDir + "/copia-in-corso/segno") {
		t.Error("the copy was begun")
	}
}
