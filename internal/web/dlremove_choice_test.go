package web

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/view"
)

var checkedFilesRe = regexp.MustCompile(`name="file" value="(no|si)" checked`)

// filesChosen is the choice of the files a plan is shown with.
func filesChosen(t *testing.T, page string) string {
	t.Helper()
	m := checkedFilesRe.FindAllStringSubmatch(page, -1)
	if len(m) != 1 {
		t.Fatalf("choices already made: %v, want one\n%s", m, page)
	}
	return m[0][1]
}

func halfDone(c byte, name string) view.DownloadItem {
	it := manual(c, name, "/dl/"+name, 0)
	it.T.Progress = .5
	return it
}

// Message 610, 5: a plan of torrents none of which is complete opens with
// «Torrent e file», as for an orphan (K5); with one complete, or being
// checked, with «Solo il torrent».
func TestRemoveOfWhatIsNotCompleteOpensWithTheFiles(t *testing.T) {
	checking := halfDone('d', "Controllo")
	checking.T.Checking = true
	f := &fakeDownloads{items: []view.DownloadItem{halfDone('a', "Uno"), halfDone('b', "Due"), manual('c', "Intero", "/dl/Intero", 1.2), checking}}
	e := dlEnv(t, f)
	for _, tc := range []struct {
		name   string
		hashes []string
		want   string
	}{
		{"one not complete", []string{hashOf('a')}, "si"},
		{"two not complete", []string{hashOf('a'), hashOf('b')}, "si"},
		{"one of two complete", []string{hashOf('a'), hashOf('c')}, "no"},
		{"complete", []string{hashOf('c')}, "no"},
		{"being checked", []string{hashOf('d')}, "no"},
	} {
		page, _ := planOf(t, e, tc.hashes...)
		if got := filesChosen(t, page); got != tc.want {
			t.Errorf("%s: %q chosen, want %q", tc.name, got, tc.want)
		}
	}
}

// The choice made for a download half done does not pass to the torrent
// complete by the time of the confirmation: the new plan opens with «Solo il
// torrent». And «Solo il torrent» chosen by hand stays.
func TestTheFilesOfWhatCompletedMeanwhileAreNotChosen(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{halfDone('a', "Uno")}}
	e := dlEnv(t, f)
	_, plan := planOf(t, e, hashOf('a'))
	f.mu.Lock()
	f.items[0].T.Progress, f.items[0].T.Ratio = 1, 1.2
	f.mu.Unlock()
	w := confirmRemoval(e, plan, true, false, hashOf('a'))
	mustStatus(t, w, http.StatusConflict)
	if got := filesChosen(t, body(w)); got != "no" {
		t.Errorf("complete meanwhile: %q chosen", got)
	}
	if ran := f.ran(); len(ran) != 0 {
		t.Errorf("removed %v", ran)
	}
	f.mu.Lock()
	f.items[0].T.Progress = .7
	f.mu.Unlock()
	w = confirmRemoval(e, "0", false, false, hashOf('a'))
	mustStatus(t, w, http.StatusConflict)
	if got := filesChosen(t, body(w)); got != "no" {
		t.Errorf("«Solo il torrent» chosen by hand: %q in the new plan", got)
	}
}

// The buttons of a plan stay under its box: a form of confirmation, whose
// parts are in a line, that has a box in it is a planform, and there a box
// takes the whole line.
func TestTheButtonsOfAPlanAreUnderItsBox(t *testing.T) {
	css, err := fs.ReadFile(assets, "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".planform > .planbox { flex: 1 1 100%; }") {
		t.Error("a box in a planform does not take the whole line")
	}
	files, err := fs.Glob(assets, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	form := regexp.MustCompile(`(?s)<form class="(confirm[^"]*)".*?</form>`)
	n := 0
	for _, name := range files {
		b, err := fs.ReadFile(assets, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range form.FindAllStringSubmatch(string(b), -1) {
			n++
			if strings.Contains(m[0], "planbox") && !strings.Contains(m[1], "planform") {
				t.Errorf("%s: a form with a box that is not a planform", name)
			}
		}
	}
	if n < 5 {
		t.Errorf("%d forms of confirmation read", n)
	}
}
