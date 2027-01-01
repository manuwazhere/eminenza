package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/store/storetest"
)

// The origin of a torrent added by hand, read from the row of the engine:
// its .torrent (announce with a passkey), or its magnet and its trackers,
// against the domains of the integrated indexers (message 485, A).
func TestGrabOriginsFromTheEngine(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	def := []byte("id: isola\nname: Isola\nlinks:\n  - https://isola.example/\n")
	if _, err := st.AddIndexer(ctx, store.Indexer{DefID: "isola", Origin: "catalog", Schema: 11, DefSHA: "x", DefYAML: def, Name: "Isola", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	h1, h2, h3 := "1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222", "3333333333333333333333333333333333333333"
	torrent := []byte("d8:announce38:https://isola.example/announce/SEGRETA4:infod6:lengthi1e4:name1:a12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaaee")
	now := time.Now()
	for _, row := range []store.EngineTorrent{
		{Hash: h1, V1: h1, Role: "manual", Metainfo: torrent, AddedAt: now},
		{Hash: h2, V1: h2, Role: "manual", Magnet: "magnet:?xt=urn:btih:" + h2 + "&tr=udp%3A%2F%2Fisola.example%3A80", AddedAt: now},
		{Hash: h3, V1: h3, Role: "manual", Magnet: "magnet:?xt=urn:btih:" + h3, Trackers: [][]string{{"https://altro.example/a"}}, AddedAt: now},
	} {
		if err := st.AddEngineTorrent(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	o := &Origins{Store: st}
	for _, c := range []struct {
		hash string
		want []string
	}{{h1, []string{"Isola"}}, {h2, []string{"Isola"}}, {h3, nil}, {"4444444444444444444444444444444444444444", nil}} {
		got, err := o.GrabOrigins(ctx, store.Grab{InfoHash: c.hash})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("origins of %s = %q, want %q", c.hash[:4], got, c.want)
		}
	}
}
