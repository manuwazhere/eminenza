package view

import (
	"strings"
	"testing"
	"time"
)

func TestStatusBarTotalsAndLamps(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)
	if p := Downloads(DownloadsInput{Now: now}); p.Totals.Net || p.Totals.AllTime != "" {
		t.Fatalf("no stats (qBittorrent): want no totals and no lamps, got %+v", p.Totals)
	}
	st := &EngineStats{AllTimeDown: 4_510_000_000_000, AllTimeUp: 2_100_000_000_000, DHT: true, DHTNodes: 312, LastIncoming: now.Add(-3 * time.Minute)}
	p := Downloads(DownloadsInput{Now: now, Stats: st})
	if !p.Totals.Net || !p.Totals.DHTOn || !p.Totals.PortOn {
		t.Fatalf("good DHT and a recent incoming connection: want both lamps on, got %+v", p.Totals)
	}
	if !strings.Contains(p.Totals.DHTText, "312 nodi buoni") || !strings.Contains(p.Totals.PortText, "3 min fa") {
		t.Errorf("texts without the numbers: %q, %q", p.Totals.DHTText, p.Totals.PortText)
	}
	if p.Totals.AllTime != "↓ 4,10 TiB · ↑ 1,90 TiB" {
		t.Errorf("all time: %q", p.Totals.AllTime)
	}
	st.LastIncoming = now.Add(-IncomingRecent + time.Second)
	if p = Downloads(DownloadsInput{Now: now, Stats: st}); !p.Totals.PortOn || !strings.Contains(p.Totals.PortText, "9 min fa") {
		t.Errorf("just inside the limit: want on and 9 min, got %+v", p.Totals)
	}
	st.DHTNodes, st.LastIncoming = 0, now.Add(-IncomingRecent-time.Minute)
	p = Downloads(DownloadsInput{Now: now, Stats: st})
	if p.Totals.DHTOn || p.Totals.PortOn {
		t.Errorf("no good node and an old incoming connection: want both lamps grey, got %+v", p.Totals)
	}
	st.LastIncoming = time.Time{}
	if p = Downloads(DownloadsInput{Now: now, Stats: st}); p.Totals.PortOn || !strings.Contains(p.Totals.PortText, "da quando il motore è partito") {
		t.Errorf("never an incoming connection: %+v", p.Totals)
	}
}

// The bar says the port of the peers with its transports and the free
// space of the disk of the downloads, nothing when it is not known.
func TestStatusBarPortAndFreeSpace(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 27, 18, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		port      int
		utp       bool
		free      int64
		freeKnown bool
		wantPort  string
		wantFree  string
	}{
		{36001, true, 36_200_000_000, true, "porta 36001 (TCP+uTP)", "33,71 GiB liberi"},
		{36001, false, 950_000_000, true, "porta 36001 (TCP)", "905 MiB liberi"},
		{0, true, 0, false, "porta", ""},
	} {
		p := Downloads(DownloadsInput{Now: now, Stats: &EngineStats{Port: c.port, UTP: c.utp, Free: c.free, FreeKnown: c.freeKnown}})
		if p.Totals.Port != c.wantPort || p.Totals.Free != c.wantFree {
			t.Errorf("%+v: port %q, free %q; want %q, %q", c, p.Totals.Port, p.Totals.Free, c.wantPort, c.wantFree)
		}
	}
	if p := Downloads(DownloadsInput{Now: now}); p.Totals.Port != "" || p.Totals.Free != "" {
		t.Errorf("no stats (qBittorrent): %+v", p.Totals)
	}
}
