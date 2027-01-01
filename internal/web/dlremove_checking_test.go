package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

var removeForm = regexp.MustCompile(`(?s)<form class="confirm planform" method="post" action="([^"]+)">(.*?)</form>`)

// confirmShown sends the form of the plan shown as the browser does: its
// hidden fields, with «torrent and files» when the page offers it.
func confirmShown(t *testing.T, e *env, page string) *httptest.ResponseRecorder {
	t.Helper()
	m := removeForm.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no form of the plan:\n%s", page)
	}
	form := fields(m[2])
	form["h"] = nil
	for _, h := range regexp.MustCompile(`name="h" value="([0-9a-f]+)"`).FindAllStringSubmatch(m[2], -1) {
		form.Add("h", h[1])
	}
	if strings.Contains(m[2], `name="file" value="si"`) {
		form.Set("file", "si")
	}
	return e.post("/"+m[1], form)
}

// A torrent added by hand being checked (paused, after a stop that was not
// clean): the plan says so, with no «non completo» and no choice below the
// minimum, and the confirmation as the page sends it removes nothing, 409;
// at the end of the check the plan is the usual one.
func TestRemoveATorrentBeingChecked(t *testing.T) {
	it := manual('a', "Film", "/dl/Film", 0.3)
	it.T.Checking, it.T.State, it.T.Progress = true, download.StatePaused, .37
	f := &fakeDownloads{items: []view.DownloadItem{it}}
	e := dlEnv(t, f)
	page, plan := planOf(t, e, hashOf('a'))
	if plan == "" || !strings.Contains(page, "in controllo (37,0%): non si sa ancora se è completo") ||
		strings.Contains(page, "non completo") || strings.Contains(page, `name="sotto"`) {
		t.Fatalf("plan:\n%s", page)
	}
	w := confirmShown(t, e, page)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "è in controllo: non si sa ancora se è completo, quindi niente è stato tolto")
	if got := f.ran(); len(got) != 0 {
		t.Fatalf("removed while checked: %v", got)
	}
	f.items[0].T.Checking, f.items[0].T.State, f.items[0].T.Progress = false, download.StateActive, 1
	page, _ = planOf(t, e, hashOf('a'))
	if !strings.Contains(page, "sotto il minimo: rapporto attuale 0,3, minimo 1") {
		t.Errorf("plan after the check:\n%s", page)
	}
}

// A check that starts between the plan and the removal: the engine refuses
// (ErrChecking), and the page says it was not removed and why, 409.
func TestRemoveRefusedWhileChecked(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{manual('a', "Film", "/dl/Film", 1.2)}, removeErr: map[string]error{
		hashOf('a'): fmt.Errorf("delete torrent: %w", download.ErrChecking),
	}}
	e := dlEnv(t, f)
	page, _ := planOf(t, e, hashOf('a'))
	w := confirmShown(t, e, page)
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "«Film»: non tolto, è in controllo: non si sa ancora se è completo; riprova a controllo finito.")
}
