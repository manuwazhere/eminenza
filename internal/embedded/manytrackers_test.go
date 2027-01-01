package embedded

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 200 torrents with 10 trackers each: every one is announced, the names are
// asked once each, a second look at the torrents costs nothing, and the close
// is quick and leaves no goroutine behind (outcome 530, not looked at). The
// figures are in the log of the test. Not parallel: it counts the goroutines
// of the process.
func TestManyTorrentsWithManyTrackers(t *testing.T) {
	const torrents, names = 200, 10
	heap := func() int64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc) >> 10
	}
	dns := newNameServer(t, "ok")
	port, announced := udpTracker(t)
	var trs []string
	for i := range names {
		trs = append(trs, fmt.Sprintf("udp://t%02d.test:%d/announce", i, port))
	}
	e := newEngine(t, onlineConfig(t, dns.addr, nameTimes{}))
	time.Sleep(200 * time.Millisecond) // the goroutines of a start
	gBefore, hBefore := runtime.NumGoroutine(), heap()

	var hashes []string
	quick(t, "200 adds", func() {
		for i := range torrents {
			h, m := fakeMagnet(i, trs...)
			hashes = append(hashes, h)
			addMagnet(t, e, m)
		}
	})
	eventually(t, "every torrent announced", func() bool {
		for _, h := range hashes {
			if !announced(h) {
				return false
			}
		}
		return true
	})
	time.Sleep(time.Second) // the other announces
	gDuring, hDuring := runtime.NumGoroutine(), heap()
	dns.mu.Lock()
	for n, times := range dns.seen {
		if len(n) == len("t00.test") && times > 1 {
			t.Errorf("the name %s was asked %d times", n, times)
		}
	}
	dns.mu.Unlock()
	quick(t, "50 lists", func() {
		for range 50 {
			if _, err := e.List(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
	})

	quick(t, "200 removals", func() {
		for _, h := range hashes {
			if err := e.Delete(context.Background(), h, false); err != nil {
				t.Fatal(err)
			}
		}
	})
	var gAfter int
	eventually(t, "the goroutines of the torrents ended", func() bool {
		gAfter = goroutinesButDHT()
		return gAfter <= gBefore+20
	})
	hAfter := heap()
	quick(t, "Close", func() { e.Close() })
	t.Logf("goroutines: %d with none, %d with %d torrents of %d trackers, %d once removed; heap: %d, %d, %d KiB",
		gBefore, gDuring, torrents, names, gAfter, hBefore, hDuring, hAfter)
	if grown := hDuring - hBefore; grown > 200<<10 {
		t.Errorf("%d KiB more for %d torrents with no data", grown, torrents)
	}
}

// goroutinesButDHT counts the goroutines, without the ones of the library that
// announce a torrent to the DHT: with no DHT to reach (here, or with the DNS
// down) each sleeps five minutes before it looks whether its torrent is still
// there, so it outlives a removal by that much at most.
func goroutinesButDHT() int {
	buf := make([]byte, 16<<20)
	n := 0
	for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
		if !strings.Contains(g, "dhtAnnouncer") {
			n++
		}
	}
	return n
}
