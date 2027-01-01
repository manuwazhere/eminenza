package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A download nobody chose, sent in the place of one in the library, vanished from the
// client: the panel says that the old one waits and how to go on, and the way it names
// is there, on the page of the item of the new one, and brings the old one back
// (message 599: the rule on what waits in the random seasons leans on this).
func TestTheWayOutOfAnAutomaticReplacementThatVanished(t *testing.T) {
	const oldName, newName = "Chernobyl.S01E01.720p.WEB-DL.ITA-OLD", "Chernobyl.S01.1080p.WEB-DL.ITA-NEW"
	const note = "sostituzione in attesa: il download nuovo non è più nel client; annulla la scelta del nuovo oppure riprova"
	// What is read does not say that somebody chose the new one (message 608).
	const read = "sostituzione in attesa: il download nuovo non è più nel client; per tenere questo usa «Annulla scelta» sulla riga del nuovo, oppure riprova"
	for _, c := range []struct {
		name            string
		method          string
		oldEp, newEp    int
		newTitle        string
		oldTitle        string
		oldMethod       string
		importedEpisode int
	}{
		{"a pack sent for the season", "torrent", 1, 0, newName, oldName, requests.MethodManual, 1},
		{"the automatic replacement of the season", requests.MethodUpgrade, 1, 0, newName, oldName, "torrent", 1},
		{"the automatic replacement of an episode", requests.MethodUpgrade, 0, 1, "Chernobyl.S01E01.1080p.WEB-DL.ITA-NEW", "Chernobyl.S01.720p.WEB-DL.ITA-OLD", requests.MethodAdopted, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			e, client := newCancelEnv(t)
			r := e.addShow()
			if err := e.st.Tx(ctx, func(tx *store.Store) error {
				return tx.AddItems(ctx, r.ID, []store.Item{{Season: 1, Episode: 1}})
			}); err != nil {
				t.Fatal(err)
			}
			add := func(title, hash, method string, episode int, state store.GrabState, note string) store.Grab {
				g, err := e.st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: episode, ReleaseID: title, InfoHash: hash40(hash), Title: title, Method: method})
				if err != nil {
					t.Fatal(err)
				}
				g.State, g.Note = state, note
				if err := e.st.UpdateGrab(ctx, g); err != nil {
					t.Fatal(err)
				}
				return g
			}
			old := add(c.oldTitle, "b", c.oldMethod, c.oldEp, store.GrabReplaced, note)
			dest := "/series/Chernobyl (2019)/Season 01/Chernobyl (2019) - S01E01.mkv"
			if err := e.st.AddImport(ctx, store.Import{RequestID: r.ID, GrabID: old.ID, Season: 1, Episode: c.importedEpisode, Source: "/downloads/old/e01.mkv", Dest: dest, Method: "hardlink", Size: 1}); err != nil {
				t.Fatal(err)
			}
			if err := e.st.SetRemovePending(ctx, old.ID, true); err != nil {
				t.Fatal(err)
			}
			client.put(hash40("b"), "old", download.StateActive, 1)
			nw := add(c.newTitle, "c", c.method, c.newEp, store.GrabMissing, "non è più fra i download")
			if err := e.st.SaveReplacement(ctx, r.ID, nw.ID, old.ID, []string{dest}); err != nil {
				t.Fatal(err)
			}

			mustContain(t, e.get(titlePath(r)), html.EscapeString(old.Title+": "+read))
			// The page the person is led to, and the one of the item.
			first := fmt.Sprintf("/richieste/%d/release", r.ID)
			path := fmt.Sprintf("%s?stagione=1&episodio=%d", first, c.newEp)
			if tabs := body(e.get(first)); c.newEp != 0 && !strings.Contains(html.UnescapeString(tabs), fmt.Sprintf("episodio=%d", c.newEp)) {
				t.Errorf("no way from the list to the episode %d", c.newEp)
			}
			list := body(e.get(path))
			forms := cancelFormsIn(list, path, list)
			if len(forms) != 1 || forms[0].label != "Annulla scelta" {
				t.Fatalf("forms = %+v", forms)
			}
			plan := e.do(http.MethodPost, forms[0].action, forms[0].values, htmx)
			mustStatus(t, plan, http.StatusOK)
			action, form := formOf(t, body(plan))
			mustStatus(t, e.post(action, form), http.StatusOK)
			if g := e.grab(r, old.ID); g.State != store.GrabImported && g.State != store.GrabPartial || g.RemovePending {
				t.Errorf("old = %+v", g)
			}
			if g := e.grab(r, nw.ID); g.State != store.GrabReplaced {
				t.Errorf("new = %+v", g)
			}
			if d := client.deleted(); slices.ContainsFunc(d, func(s string) bool { return strings.HasPrefix(s, hash40("b")) }) {
				t.Errorf("the torrent of the old one went: %v", d)
			}
		})
	}
}
