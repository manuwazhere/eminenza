package view

import (
	"context"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// A followed show with all that is out in the library is among the
// «Disponibili», also with a season half way (message 660, 4).
func TestAFollowedShowWithAllThatIsOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	for _, c := range []struct {
		name     string
		followed bool
		sent     int             // episodes sent, of two out and one to come
		state    store.GrabState // of their downloads
		next     time.Duration   // when a second season asked for begins; 0: there is none
		want     Group
	}{
		{"all", true, 2, store.GrabImported, 0, GroupDone},
		{"one is missing", true, 1, store.GrabImported, 0, GroupRunning},
		{"on its way", true, 2, store.GrabDownloading, 0, GroupRunning},
		{"not followed", false, 2, store.GrabImported, 0, GroupRunning},
		{"nothing there", true, 0, store.GrabImported, 0, GroupRunning},
		{"the next season is to come", true, 2, store.GrabImported, 48 * time.Hour, GroupDone},
		{"the next season is out", true, 2, store.GrabImported, -48 * time.Hour, GroupRunning},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			st := storetest.Open(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			r, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1, Title: "Serie"}, []store.Item{{Season: 1, State: store.StateRequested}})
			must(err)
			must(st.SetFollowing(ctx, r.ID, c.followed, 1))
			must(st.ReplaceSeason(ctx, r.ID, 1, now.Add(-9*24*time.Hour), []store.Episode{
				{RequestID: r.ID, Season: 1, Episode: 1, AirDate: now.Add(-8 * 24 * time.Hour)}, {RequestID: r.ID, Season: 1, Episode: 2, AirDate: now.Add(-24 * time.Hour)}, {RequestID: r.ID, Season: 1, Episode: 3, AirDate: now.Add(24 * time.Hour)}}, now))
			for e := 1; e <= c.sent; e++ {
				must(st.SetItem(ctx, r.ID, 1, e, store.StateSent, ""))
				_, err := st.AddGrab(ctx, store.Grab{RequestID: r.ID, Season: 1, Episode: e, ReleaseID: string(rune('a' + e)), InfoHash: string(rune('a' + e)), Title: "Serie", State: c.state})
				must(err)
			}
			must(st.SetItem(ctx, r.ID, 1, 0, store.StatePartial, ""))
			if c.next != 0 {
				_, _, err := st.AddRequest(ctx, store.Request{Kind: "tv", TMDBID: 1, Title: "Serie"}, []store.Item{{Season: 2, State: store.StateRequested}})
				must(err)
				must(st.ReplaceSeason(ctx, r.ID, 2, now.Add(c.next), nil, now))
			}
			l, err := LoadList(ctx, st, func(context.Context, []store.Grab) Live { return Live{} }, nil, true)
			must(err)
			if got := l.Rows[0].Group(); got != c.want {
				t.Errorf("%s, want %s (%+v)", got, c.want, l.Rows[0])
			}
			// Its badge says «Disponibile», and the status of its panel (message 662).
			row := l.Rows[0]
			state := PanelState(PanelIn{Row: row, SchedulerOn: true})
			if out := c.want == GroupDone; (row.Badge.Key == BadgeAvailable && row.Badge.Label == "Disponibile") != out || (state.Text == "Disponibile, in attesa di nuovi episodi") != out {
				t.Errorf("badge %+v, status %q, all out %v", row.Badge, state.Text, out)
			}
		})
	}
}
