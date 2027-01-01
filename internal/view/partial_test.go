package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A partial pack (D42) is a pack that gave the episodes the library lacked
// and went: its files are imported. The summary, the badge and the status of
// the panel count it as imported, never as a download that is pending; a held
// pack stays a download in progress.
func TestPartialPackCountsAsImported(t *testing.T) {
	t.Parallel()
	partial := store.Grab{State: store.GrabPartial, Progress: 1}
	imported := store.Grab{State: store.GrabImported, Progress: 1}
	downloading := store.Grab{State: store.GrabDownloading, Progress: .42}
	show := store.Request{Kind: "tv"}
	items := []store.Item{{Season: 1, State: store.StateSent}}

	t.Run("pending", func(t *testing.T) {
		if Pending(partial) || AnyPending([]store.Grab{partial, imported}) {
			t.Error("a partial pack has nothing left that can change: not pending")
		}
		if !Pending(store.Grab{State: store.GrabHeld}) {
			t.Error("a held pack is pending")
		}
	})
	t.Run("summary", func(t *testing.T) {
		if text, all := DownloadSummary([]store.Grab{partial}); text != "importato" || !all {
			t.Errorf("only a partial pack: %q, %v, want «importato», all imported", text, all)
		}
		if text, all := DownloadSummary([]store.Grab{partial, imported}); text != "importato" || !all {
			t.Errorf("partial and imported: %q, %v", text, all)
		}
		if text, all := DownloadSummary([]store.Grab{partial, downloading}); text != "1 importato, 1 in download 42%" || all {
			t.Errorf("partial and one in download: %q, %v", text, all)
		}
	})
	t.Run("badge", func(t *testing.T) {
		b := StatusOf(show, items, []store.Grab{partial}, true, true, nil, false)
		if b.Key != BadgeAvailable || b.Label != "Disponibile" {
			t.Errorf("a show done with a partial pack: %+v, want «Disponibile»", b)
		}
		b = StatusOf(show, []store.Item{{Season: 1, State: store.StatePartial}}, []store.Grab{partial}, false, true, nil, false)
		if b.Key != BadgePartial {
			t.Errorf("a show with a partial pack and episodes to come: %+v, want «Parzialmente disponibile»", b)
		}
		b = StatusOf(show, items, []store.Grab{partial, downloading}, false, false, nil, false)
		if b.Key != BadgeDownloading || b.Label != "In download 42%" {
			t.Errorf("a partial pack and an episode in download: %+v", b)
		}
	})
	t.Run("panel", func(t *testing.T) {
		for _, c := range []struct {
			name      string
			grabs     []store.Grab
			concluded bool
			want      string
			key       BadgeKey
		}{
			{"done", []store.Grab{partial}, true, "Disponibile", BadgeAvailable},
			{"an episode in download", []store.Grab{partial, downloading}, true, "Parziale, in download 42%", BadgeDownloading},
		} {
			row := Row{Request: show, Items: items, Grabs: c.grabs, Concluded: c.concluded, Imported: requests.AllImported(c.grabs)}
			st := PanelState(PanelIn{Row: row, Live: Live{OK: true}, SchedulerOn: true})
			if st.Text != c.want || st.Key != c.key {
				t.Errorf("%s: %q (%s), want %q (%s)", c.name, st.Text, st.Key, c.want, c.key)
			}
		}
	})
}
