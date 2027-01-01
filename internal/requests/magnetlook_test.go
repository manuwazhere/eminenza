package requests

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
)

// asMagnet makes a release of the site a magnet.
func (w *namedWorld) asMagnet(r indexer.Release) {
	w.ix.payloads[r.Title] = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}
}

// unread is a pack of the episodes 1 to n whose files say only their titles.
func (w *namedWorld) unread(t *testing.T, group string, n int, magnet bool) {
	t.Helper()
	var files []namedFile
	for e := 1; e <= n; e++ {
		files = append(files, namedFile{episodeTitles[e+10] + ".mkv", []int{e}, 1})
	}
	w.put(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-"+group, files, magnet)
}

// A magnet is judged at the first round that knows its files, as a .torrent is
// before it is sent (message 552, 3).
func TestAMagnetIsJudgedWhenItSaysItsFiles(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		offer  func(t *testing.T, w *namedWorld)
		before string // the groups sent before anything is complete
		after  string
		has    string
	}{
		{"two parts, both magnets", func(t *testing.T, w *namedWorld) {
			w.asMagnet(w.season(t, ".Parte.1", "1080p", "A", 1, 3))
			w.asMagnet(w.season(t, ".Parte.2", "1080p", "B", 4, 6))
		}, "A B", "A B", "1-6"},
		{"one in common: it goes, and is taken when the first is complete", func(t *testing.T, w *namedWorld) {
			w.asMagnet(w.season(t, ".Parte.1", "1080p", "A", 1, 3))
			w.asMagnet(w.season(t, ".Parte.2", "1080p", "B", 3, 6))
		}, "A B", "A B B", "1-6"},
		{"names that say nothing: the episodes alone", func(t *testing.T, w *namedWorld) {
			w.unread(t, "U", 6, true)
			for e := 1; e <= 6; e++ {
				w.season(t, fmt.Sprintf("E%02d", e), "720p", "S", e, e)
			}
		}, "U S S S S S S", "U S S S S S S", "1-6"},
		{"names that say nothing: another pack", func(t *testing.T, w *namedWorld) {
			w.unread(t, "U", 6, true)
			w.season(t, "", "720p", "P", 1, 6)
		}, "U P", "U P", "1-6"},
		// Taken up again before its torrent is gone: added once.
		{"names that say nothing, and nothing else: it stays", func(t *testing.T, w *namedWorld) { w.unread(t, "U", 6, true) }, "U", "U", ""},
		{"a .torrent is not sent before the others", func(t *testing.T, w *namedWorld) {
			w.unread(t, "U", 6, false)
			w.season(t, ".Parte.1", "720p", "P", 1, 6)
		}, "P", "P", "1-6"},
		{"a .torrent, and nothing else", func(t *testing.T, w *namedWorld) { w.unread(t, "U", 6, false) }, "U", "U", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			c.offer(t, w)
			for range 4 {
				w.round(t, true)
			}
			if got := w.groups(t); got != c.before {
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				last := grabs[len(grabs)-1]
				t.Errorf("sent %q, want %q; the last is %s, %s, %q; %v", got, c.before, last.State, last.Method, last.Note, w.states(t))
			}
			if c.has == "" && w.grabOf(t, "U").State != store.GrabDownloading {
				t.Errorf("the last choice = %+v", w.grabOf(t, "U"))
			}
			for range 3 {
				w.arrive(t)
				w.round(t, true)
			}
			w.arrive(t)
			if got := w.groups(t); got != c.after {
				t.Errorf("in the end sent %q, want %q", got, c.after)
			}
			w.all(t, c.has)
			if d, _ := w.st.Discarded(ctx, w.req.ID); c.name[0] == 'o' && len(d) > 0 {
				t.Errorf("discarded %v", d)
			}
		})
	}
}

// What a person chose stops and says so: it is never left for another.
func TestAMagnetByHandIsNotLeft(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	if _, ok := w.linked(t, "Serie.Finta.S01.1080p.WEB-DL.x264.ITA-H", []namedFile{{"Uno.mkv", []int{1}, 1}, {"Due.mkv", []int{2}, 1}}); !ok {
		t.Fatal("not linked")
	}
	w.season(t, "", "2160p", "P", 1, 6)
	for range 3 {
		w.round(t, true)
	}
	if g := w.grabOf(t, "H"); g.State != store.GrabDownloading || w.groups(t) != "" {
		t.Errorf("%s (%s), sent %q", g.State, g.Note, w.groups(t))
	}
}

// restarted is another process on the same database and the same downloader: the
// configuration stays, and what the service remembers goes.
func (w *namedWorld) restarted() {
	was, now := reflect.ValueOf(w.svc).Elem(), &Service{}
	for i := range was.NumField() {
		if was.Type().Field(i).IsExported() {
			reflect.ValueOf(now).Elem().Field(i).Set(was.Field(i))
		}
	}
	w.svc = now
}

// The last choice stays after a restart, with what it has downloaded: that it
// was sent as such is in the database (message 554, 1).
func TestTheLastChoiceStaysAfterARestart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		before func(t *testing.T, w *namedWorld)
	}{
		{"its files looked at", func(t *testing.T, w *namedWorld) { w.round(t, true) }},
		{"its files not known yet", func(t *testing.T, w *namedWorld) {}},
		{"an episode arrived beside it", func(t *testing.T, w *namedWorld) {
			w.round(t, true)
			w.there(t, 2, 2, "720p", MethodManual)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newNamedWorld(t, 6, 6)
			w.unread(t, "U", 6, true)
			w.round(t, true) // left
			w.check(t)       // its torrent goes
			w.search(t)      // and it is sent again
			if u := w.grabOf(t, "U"); u.State != store.GrabDownloading || w.magnetLeft(t, u.InfoHash) != 1 {
				t.Fatalf("not the last choice: %+v", u)
			}
			c.before(t, w)
			u := w.grabOf(t, "U")
			for i := range w.qbt.Entries {
				if w.qbt.Entries[i].Hash == u.InfoHash {
					w.qbt.Entries[i].Progress = 0.6
				}
			}
			left, deleted := w.magnetLeft(t, u.InfoHash), len(w.qbt.deletes)
			for range 2 {
				w.restarted()
				w.round(t, true)
			}
			if g := w.grabOf(t, "U"); g.State != store.GrabDownloading || g.RemovePending || w.magnetLeft(t, u.InfoHash) != left || len(w.qbt.deletes) != deleted {
				t.Errorf("after a restart %s (%s), left %d times, was %d; removed %v", g.State, g.Note, w.magnetLeft(t, u.InfoHash), left, w.qbt.deletes[deleted:])
			}
		})
	}
}

// Forgotten before it is taken up again, it is one as any other: another
// release found meanwhile has its place.
func TestAMagnetLeftIsNotTheLastChoiceByItself(t *testing.T) {
	t.Parallel()
	w := newNamedWorld(t, 6, 6)
	w.unread(t, "U", 6, true)
	w.round(t, true)
	if n := w.magnetLeft(t, w.site[0].InfoHash); n != 1 {
		t.Fatalf("left %d times", n)
	}
	w.check(t) // its torrent goes
	w.season(t, "", "720p", "P", 1, 6)
	w.restarted()
	for range 3 {
		w.round(t, true)
	}
	if g := w.grabOf(t, "P"); g.State != store.GrabDownloading {
		t.Errorf("sent %q, %v", w.groups(t), w.states(t))
	}
}

// The notes say why in words of their own, not the ones of an episode that is
// not found.
func TestTheNoteOfAMagnetLeft(t *testing.T) {
	t.Parallel()
	for why, want := range map[error]string{
		errNotInside:      "non ha le puntate che mancano",
		errNamesUnread:    "i nomi dei file non dicono le puntate",
		errFilesUnknown:   "i nomi dei file non dicono le puntate",
		errOtherEpisode:   "ha puntate di un altro pacchetto in corso",
		errOneFileRelease: "la puntata che manca è in un file solo con una da tenere",
		errSeasonNotOver:  "ha puntate non ancora uscite",
		errManyForOne:     "un suo file prenderebbe il posto di più file della libreria",
		errTooLarge:       "non serve per le puntate che mancano",
	} {
		if got := magnetNote(fmt.Errorf("%w: detail", why)); got != magnetLeftNote+want {
			t.Errorf("%v: %q", why, got)
		}
	}
}
