package web

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/view"
)

// Between the plan confirmed and the removal a torrent added by hand is
// linked to a request: the engine refuses (ErrRoleChanged), the page says
// it was not removed and why, with 409; another torrent added meanwhile
// with the same files keeps them (ErrFilesKept): removed, files kept.
func TestRemoveWhatChangedAfterThePlan(t *testing.T) {
	f := &fakeDownloads{items: []view.DownloadItem{
		manual('a', "Film", "/dl/Film", 1.2),
		manual('b', "Serie", "/dl/Serie", 1.2),
	}, removeErr: map[string]error{
		hashOf('a'): fmt.Errorf("delete torrent: %w", download.ErrRoleChanged),
		hashOf('b'): fmt.Errorf("delete torrent: %w", download.ErrFilesKept),
	}}
	e := dlEnv(t, f)
	_, plan := planOf(t, e, hashOf('a'), hashOf('b'))
	w := confirmRemoval(e, plan, true, false, hashOf('a'), hashOf('b'))
	mustStatus(t, w, http.StatusConflict)
	mustContain(t, w, "«Film»: non tolto, nel frattempo è stato collegato a una richiesta: si toglie da lì",
		"«Serie»: tolto, i file restano: li usa un torrent aggiunto nel frattempo")
}
