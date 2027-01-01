//go:build spikeprobe

package embedded

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync"
	"testing"
	"time"
	"weak"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/heapdump"
)

// Who keeps a torrent after it is removed? On loopback, a seeder and a
// leecher that lives on: the leecher downloads a torrent, drops it, and a
// weak pointer says whether the *torrent.Torrent is collected after
// runtime.GC. First the library alone, then with our parts one at a time,
// then the whole engine (Delete). A torrent still reachable is searched for
// from the leecher's *torrent.Client with reflect (read only), and the
// path printed.

const (
	retainRounds = 4
	retainPiece  = 16 << 10 // many pieces, as a DVD has
	retainSize   = 24 << 20
)

func TestDroppedTorrentCollected(t *testing.T) {
	type parts struct{ callbacks, countConns, completion, sampler bool }
	for _, v := range []struct {
		name string
		parts
	}{
		{"library alone", parts{}},
		{"+ test callbacks (testLibConfig)", parts{callbacks: true}},
		{"+ connection counter (CountConns)", parts{countConns: true}},
		{"+ our completion", parts{completion: true}},
		{"+ sampler reads (verifiedRanges, availability, PeerConns)", parts{sampler: true}},
	} {
		t.Run(v.name, func(t *testing.T) {
			s, sdir := retainClient(t, parts{}.completion, false, false)
			l, _ := retainClient(t, v.completion, v.callbacks, v.countConns)
			var weaks []weak.Pointer[torrent.Torrent]
			for round := 1; round <= retainRounds; round++ {
				data := makeTorrent(t, sdir, fmt.Sprintf("Film%d", round), retainPiece, map[string]int{"": retainSize})
				mi, err := metainfo.Load(strings.NewReader(string(data)))
				if err != nil {
					t.Fatal(err)
				}
				st, err := s.AddTorrent(mi)
				if err != nil {
					t.Fatal(err)
				}
				waitDone(t, st, "seeder check")
				lt, err := l.AddMagnet("magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString() + "&x.pe=" + tcpAddr(s))
				if err != nil {
					t.Fatal(err)
				}
				ctx, stop := context.WithCancel(context.Background())
				sampled := make(chan struct{})
				if !v.sampler {
					close(sampled)
				} else {
					go func() {
						defer close(sampled)
						tick := time.NewTicker(50 * time.Millisecond)
						defer tick.Stop()
						for {
							select {
							case <-ctx.Done():
								return
							case <-tick.C:
							}
							if info := infoOf(lt); info != nil {
								ranges := verifiedRanges(lt, info)
								_ = verifiedBytes(ranges, 0, lt.Length())
								_ = availability(lt, info, ranges)
								for _, pc := range lt.PeerConns() {
									_ = pc.PeerPieces()
								}
							}
						}
					}()
				}
				<-lt.GotInfo()
				lt.DownloadAll()
				waitDone(t, lt, "leecher download")
				stop()
				<-sampled // the sampler is done with lt
				weaks = append(weaks, weak.Make(lt))
				lt.Drop()
				st.Drop() // the seeder lets go too: only the leecher's side is looked at
				lt, st = nil, nil
				report(t, l, round, weaks)
			}
		})
	}
}

// TestDeletedTorrentCollected: the whole engine, the same torrent added and
// deleted (with its files) retainRounds times; with and without the
// callbacks of the tests (testLibConfig, set by diag_test.go for every
// engine of the tests, never in the app).
func TestDeletedTorrentCollected(t *testing.T) {
	for _, hook := range []bool{false, true} {
		for _, online := range []bool{false, true} {
			t.Run(fmt.Sprintf("test callbacks %t, DHT and PEX %t", hook, online), func(t *testing.T) {
				prev := testLibConfig
				if !hook {
					testLibConfig = nil
				}
				t.Cleanup(func() { testLibConfig = prev })
				deletedTorrentCollected(t, online)
			})
		}
	}
}

// online: not Offline, so DHT, PEX and web seeds are on; on the bind
// 127.0.0.1 with a DNS that does not answer, the DHT finds no node outside.
func deletedTorrentCollected(t *testing.T, online bool) {
	scfg := testConfig(t)
	scfg.Offline = !online
	data := makeTorrent(t, scfg.DownloadDir, "Film", retainPiece, map[string]int{"": retainSize})
	s := newEngine(t, scfg)
	if err := s.Add(context.Background(), download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
		t.Fatal(err)
	}
	mi, _ := metainfo.Load(strings.NewReader(string(data)))
	hash := mi.HashInfoBytes().HexString()
	waitFor(t, s, hash, time.Minute, func(tor download.Torrent) bool { return tor.Progress == 1 && tor.State == download.StateActive })
	cfg := testConfig(t)
	cfg.CountConns, cfg.Offline = true, !online
	l := newEngine(t, cfg)
	var weaks []weak.Pointer[torrent.Torrent]
	for round := 1; round <= retainRounds; round++ {
		if err := l.Add(context.Background(), download.AddOptions{URLs: []string{magnetTo(hash, "Film", peerAddr(t, s))}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, l, hash, time.Minute, func(tor download.Torrent) bool { return tor.Progress == 1 })
		en, err := l.find("probe", hash)
		if err != nil {
			t.Fatal(err)
		}
		weaks = append(weaks, weak.Make(en.t))
		en = nil
		if err := l.Delete(context.Background(), hash, true); err != nil {
			t.Fatal(err)
		}
		report(t, l, round, weaks)
	}
}

// TestDeferredSlotsKeepOldTorrents: with many peers at once a round leaves
// many deferred actions in one unlock, the client's slice grows, and the
// slots past the length keep the functions run; later rounds with fewer
// peers do not overwrite the high ones. Round 1 with eight seeders, then
// rounds with one: is the torrent of round 1 still alive at the end, and
// collected once those slots are emptied?
func TestDeferredSlotsKeepOldTorrents(t *testing.T) {
	const manySeeders = 8
	l, _ := retainClient(t, false, false, false)
	var weaks []weak.Pointer[torrent.Torrent]
	for round := 1; round <= retainRounds; round++ {
		n := 1
		if round == 1 {
			n = manySeeders
		}
		name := fmt.Sprintf("Film%d", round)
		s0, sdir0 := retainClient(t, false, false, false)
		data := makeTorrent(t, sdir0, name, retainPiece, map[string]int{"": retainSize})
		mi, err := metainfo.Load(strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(filepath.Join(sdir0, name))
		if err != nil {
			t.Fatal(err)
		}
		seeders := []*torrent.Client{s0}
		for range n - 1 {
			s, sdir := retainClient(t, false, false, false)
			if err := os.WriteFile(filepath.Join(sdir, name), content, 0o644); err != nil {
				t.Fatal(err)
			}
			seeders = append(seeders, s)
		}
		magnet := "magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString()
		var sts []*torrent.Torrent
		for _, s := range seeders {
			st, err := s.AddTorrent(mi)
			if err != nil {
				t.Fatal(err)
			}
			waitDone(t, st, "seeder check")
			sts = append(sts, st)
			magnet += "&x.pe=" + tcpAddr(s)
		}
		lt, err := l.AddMagnet(magnet)
		if err != nil {
			t.Fatal(err)
		}
		<-lt.GotInfo()
		lt.DownloadAll()
		waitDone(t, lt, "leecher download")
		t.Logf("round %d: %d seeders, %d connections of the leecher at the end", round, n, len(lt.PeerConns()))
		weaks = append(weaks, weak.Make(lt))
		lt.Drop()
		for _, st := range sts {
			st.Drop()
		}
		lt, sts = nil, nil
		report(t, l, round, weaks)
	}
	n := clearStaleDeferreds(t, l)
	runtime.GC()
	runtime.GC()
	var left []int
	for i, w := range weaks {
		if w.Value() != nil {
			left = append(left, i+1)
		}
	}
	t.Logf("after emptying %d slots past the length: still alive the torrents of rounds %v", n, left)
}

// silentDialer is a dialer whose dials never complete, as an address that
// does not answer, without leaving loopback: it gives up when the dial's
// context does (the library's dial timeout).
type silentDialer struct{}

func (silentDialer) Dial(ctx context.Context, addr string) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (silentDialer) DialerNetwork() string { return "tcp" }

// TestHalfOpenAttemptsHoldDroppedTorrent: outgoing connection attempts
// already in flight when a torrent is dropped hold it (opts.t) until their
// dial or handshake times out; then it is collected. A dial that never
// completes (fake peers on closed ports, the TCP dial refused and the silent
// dialer waiting) and a handshake that never comes (a listener that accepts
// and says nothing). The slots of the client's deferred actions are emptied
// before each count, so that only the attempts are measured, with or
// without the library's patch.
func TestHalfOpenAttemptsHoldDroppedTorrent(t *testing.T) {
	for _, c := range []struct {
		name       string
		silentDial bool
	}{
		{"dial that never completes", true},
		{"handshake that never comes", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, sdir := retainClient(t, false, false, false)
			l, _ := retainClient(t, false, false, false)
			var fake []torrent.PeerInfo
			if c.silentDial {
				l.AddDialer(silentDialer{})
				for port := 1; port <= 4; port++ {
					fake = append(fake, torrent.PeerInfo{Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}, Source: torrent.PeerSourceDirect})
				}
			} else {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				var mu sync.Mutex
				var held []net.Conn
				go func() {
					for {
						conn, err := ln.Accept()
						if err != nil {
							return
						}
						mu.Lock()
						held = append(held, conn)
						mu.Unlock()
					}
				}()
				t.Cleanup(func() {
					ln.Close()
					mu.Lock()
					defer mu.Unlock()
					for _, conn := range held {
						conn.Close()
					}
				})
				fake = append(fake, torrent.PeerInfo{Addr: ln.Addr(), Source: torrent.PeerSourceDirect})
			}
			data := makeTorrent(t, sdir, "Film", retainPiece, map[string]int{"": retainSize})
			mi, err := metainfo.Load(strings.NewReader(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			st, err := s.AddTorrent(mi)
			if err != nil {
				t.Fatal(err)
			}
			waitDone(t, st, "seeder check")
			lt, err := l.AddMagnet("magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString() + "&x.pe=" + tcpAddr(s))
			if err != nil {
				t.Fatal(err)
			}
			<-lt.GotInfo()
			lt.DownloadAll()
			waitDone(t, lt, "leecher download")
			lt.AddPeers(fake)
			for deadline := time.Now().Add(10 * time.Second); lt.Stats().HalfOpenPeers == 0; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no outgoing attempt in flight after 10 s")
				}
			}
			t.Logf("attempts in flight at the drop: %d", lt.Stats().HalfOpenPeers)
			w := weak.Make(lt)
			dropped := time.Now()
			lt.Drop()
			st.Drop()
			lt, st = nil, nil
			aliveAtFirst := false
			gone := time.Duration(-1)
			for time.Since(dropped) < 90*time.Second {
				clearStaleDeferreds(t, l)
				runtime.GC()
				runtime.GC()
				if w.Value() == nil {
					gone = time.Since(dropped)
					break
				}
				if !aliveAtFirst {
					aliveAtFirst = true
					t.Logf("right after the drop (%.1f s): still alive", time.Since(dropped).Seconds())
				}
				time.Sleep(500 * time.Millisecond)
			}
			if gone < 0 {
				t.Fatal("still alive 90 s after the drop")
			}
			t.Logf("collected %.1f s after the drop", gone.Seconds())
			if !aliveAtFirst {
				t.Error("collected at the first count: no attempt held it")
			}
		})
	}
}

// TestWebseedIteratorHoldsDroppedTorrent: the client reuses one roaring
// iterator (Client.roaringIntIterator) to find the first clean chunk of a
// piece for the web seeds (Piece.firstCleanChunk, piece.go); Initialize
// leaves it pointing at the dirty chunks of the torrent, a field of the
// Torrent, so the last torrent that asked stays alive until another one
// asks. A torrent downloaded from a web seed only (an httptest server on
// loopback), then dropped: is it collected, with nothing emptied by hand?
// SPIKE_WANT_ALIVE=1 with a library without the reset of the iterator: it
// must stay alive, held by the iterator.
func TestWebseedIteratorHoldsDroppedTorrent(t *testing.T) {
	l, _ := retainClient(t, false, false, false, func(cfg *torrent.ClientConfig) { cfg.DisableWebseeds = false })
	dir := t.TempDir()
	data := makeTorrent(t, dir, "Film", retainPiece, map[string]int{"": retainSize})
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	mi.UrlList = []string{srv.URL + "/"}
	lt, err := l.AddTorrent(mi)
	if err != nil {
		t.Fatal(err)
	}
	<-lt.GotInfo()
	lt.DownloadAll()
	waitDone(t, lt, "web seed download")
	t.Logf("client's iterator at the end of the download: %s", iteratorTarget(t, l))
	w := weak.Make(lt)
	dropped := time.Now()
	lt.Drop()
	lt = nil
	// The web seed's requests end and the client's update of the web seed
	// requests (every 5 s) runs at least twice.
	const wait = 12 * time.Second
	gone := time.Duration(-1)
	for time.Since(dropped) < wait {
		runtime.GC()
		runtime.GC()
		if w.Value() == nil {
			gone = time.Since(dropped)
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	d, _ := libraryDeferreds(l)
	held := iteratorTarget(t, l)
	t.Logf("deferred actions: slots past the length holding a function %d; client's iterator: %s", d.Stale, held)
	switch want := os.Getenv("SPIKE_WANT_ALIVE") == "1"; {
	case gone >= 0 && want:
		t.Errorf("collected %.1f s after the drop: the iterator did not hold it", gone.Seconds())
	case gone >= 0:
		t.Logf("collected %.1f s after the drop", gone.Seconds())
	case want:
		t.Logf("still alive %v after the drop, as expected", wait)
	default:
		t.Errorf("still alive %v after the drop", wait)
	}
}

// iteratorTarget says whether the client's reused roaring iterator points at
// a bitmap, read under the client's lock. The fields are the library's
// private ones of v1.61.0 and of roaring v1.2.3.
func iteratorTarget(t *testing.T, cl *torrent.Client) string {
	t.Helper()
	_, rw, err := deferredSlice(cl)
	if err != nil {
		t.Fatal(err)
	}
	hc := reflect.ValueOf(cl).Elem().FieldByName("roaringIntIterator").FieldByName("highlowcontainer")
	if !hc.IsValid() || hc.Kind() != reflect.Pointer {
		t.Fatal("the client's iterator is not the one of v1.61.0")
	}
	rw.RLock()
	defer rw.RUnlock()
	if hc.IsNil() {
		return "empty"
	}
	return "points at a bitmap"
}

func retainClient(t *testing.T, ours, callbacks, countConns bool, tweaks ...func(*torrent.ClientConfig)) (*torrent.Client, string) {
	t.Helper()
	dir := t.TempDir()
	var pc storage.PieceCompletion
	var err error
	if ours {
		pc, err = newCompletion(filepath.Join(dir, "state"))
	} else {
		pc, err = storage.NewBoltPieceCompletion(filepath.Join(dir, "state"))
	}
	if err != nil {
		t.Fatal(err)
	}
	st := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: pc, UsePartFiles: g.Some(false), DisableMmap: !probeMmap()})
	cfg := torrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.DefaultStorage = dir, st
	cfg.ListenHost, cfg.ListenPort, cfg.Seed = torrent.LoopbackListenHost, 0, true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisablePEX, cfg.DisableWebseeds = true, true, true, true
	cfg.NoDefaultPortForwarding, cfg.DisableWebtorrent, cfg.DisableIPv6, cfg.DisableUTP = true, true, true, true
	cfg.KeepAliveTimeout = 10 * time.Second // the lost wake-up of the writer (NOTES) must not stall a round for a minute
	if callbacks && testLibConfig != nil {
		testLibConfig(cfg)
	}
	if countConns {
		newConnCounter().install(&cfg.Callbacks)
	}
	for _, f := range tweaks {
		f(cfg)
	}
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close(); st.Close() })
	return cl, dir
}

func tcpAddr(cl *torrent.Client) string {
	for _, a := range cl.ListenAddrs() {
		if a.Network() == "tcp" {
			return a.String()
		}
	}
	return ""
}

func waitDone(t *testing.T, tor *torrent.Torrent, what string) {
	t.Helper()
	<-tor.GotInfo()
	for deadline := time.Now().Add(time.Minute); tor.BytesMissing() > 0; {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d bytes missing after a minute", what, tor.BytesMissing())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// report collects, says how many of the dropped torrents are still alive
// and the heap in use, and for the first one alive the path from the client
// that reaches it.
func report(t *testing.T, root any, round int, weaks []weak.Pointer[torrent.Torrent]) {
	t.Helper()
	time.Sleep(200 * time.Millisecond) // the closing goroutines of the connections end
	if d, err := time.ParseDuration(os.Getenv("SPIKE_RETAIN_WAIT")); err == nil {
		time.Sleep(d) // longer: is the last torrent dropped held by a timer only?
	}
	runtime.GC()
	runtime.GC()
	alive := 0
	var which []int
	var first *torrent.Torrent
	for i, w := range weaks {
		if p := w.Value(); p != nil {
			alive++
			which = append(which, i+1)
			if first == nil {
				first = p
			}
		}
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("round %d: %d of %d dropped torrents still alive (rounds %v); heap in use after GC %d MiB", round, alive, len(weaks), which, ms.HeapInuse>>20)
	cl := rootClient(root)
	if d, err := libraryDeferreds(cl); err == nil {
		t.Logf("  deferred actions of the client: length %d, capacity %d, slots past the length holding a function %d", d.Len, d.Cap, d.Stale)
	}
	// SPIKE_RETAIN_CLEAR=1: the proof, not a fix. Those slots emptied (under
	// the client's lock), are the torrents collected?
	if alive > 0 && os.Getenv("SPIKE_RETAIN_CLEAR") == "1" {
		n := clearStaleDeferreds(t, cl)
		first = nil
		runtime.GC()
		runtime.GC()
		left := 0
		for _, w := range weaks {
			if w.Value() != nil {
				left++
			}
		}
		t.Logf("  after emptying %d slots past the length: %d of %d still alive", n, left, len(weaks))
	}
	if first != nil && round == retainRounds {
		// The walk reads the library's fields without its lock: only with
		// SPIKE_RETAIN_WALK=1, and not under -race (it races, by design).
		if os.Getenv("SPIKE_RETAIN_WALK") == "1" {
			paths := findPaths(reflect.ValueOf(root), reflect.ValueOf(first).Pointer(), 3)
			if len(paths) == 0 {
				t.Logf("  not reachable from %T through fields, maps and slices: held by a closure, a channel, a goroutine or a global", root)
			}
			for _, p := range paths {
				t.Logf("  reached from %T: %s", root, p)
			}
		}
		addr := fmt.Sprintf("0x%x", reflect.ValueOf(first).Pointer())
		var b bytes.Buffer
		pprof.Lookup("goroutine").WriteTo(&b, 2)
		n := 0
		for _, gr := range strings.Split(b.String(), "\n\n") {
			if strings.Contains(gr, addr) {
				n++
				t.Logf("  goroutine with the torrent %s in its stack:\n%s", addr, gr)
			}
		}
		if n == 0 {
			t.Logf("  no goroutine has the torrent %s in its stack arguments", addr)
		}
		first = nil
		// SPIKE_RETAIN_DUMP=dir: a heap dump and the paths from the roots to
		// the torrents still alive (names of globals only in a binary with
		// symbols: go test -c).
		if dir := os.Getenv("SPIKE_RETAIN_DUMP"); dir != "" {
			dumpAlive(t, filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "_")+".heapdump"), weaks)
		}
	}
}

// rootClient is the library's client of the probe's root: the client
// itself, or the engine's.
func rootClient(root any) *torrent.Client {
	switch r := root.(type) {
	case *torrent.Client:
		return r
	case *Engine:
		return r.cl
	}
	return nil
}

// clearStaleDeferreds empties the slots past the length of the client's
// deferred actions, under the client's mutex, and says how many held a
// function. A test of the cause only.
func clearStaleDeferreds(t *testing.T, cl *torrent.Client) int {
	t.Helper()
	s, rw, err := deferredSlice(cl)
	if err != nil {
		t.Fatal(err)
	}
	rw.Lock()
	defer rw.Unlock()
	n := 0
	for i, f := range (*s)[len(*s):cap(*s)] {
		if f != nil {
			n++
			(*s)[len(*s):cap(*s)][i] = nil
		}
	}
	return n
}

// dumpAlive writes the heap dump with the torrents still alive as targets
// and logs the analysis. It takes only their addresses: no pointer to them
// in its frame.
func dumpAlive(t *testing.T, path string, weaks []weak.Pointer[torrent.Torrent]) {
	t.Helper()
	targets := aliveTargets(weaks)
	runtime.GC()
	if err := heapdump.Write(path, targets); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := heapdump.Analyze(path, &out, 6); err != nil {
		t.Fatal(err)
	}
	t.Logf("heap dump %s:\n%s", path, out.String())
}

//go:noinline
func aliveTargets(weaks []weak.Pointer[torrent.Torrent]) []heapdump.Target {
	var ts []heapdump.Target
	for i, w := range weaks {
		if p := w.Value(); p != nil {
			ts = append(ts, heapdump.Target{Addr: uint64(reflect.ValueOf(p).Pointer()), Label: fmt.Sprintf("round %d", i+1)})
		}
	}
	return ts
}

// findPaths walks what v reaches through pointers, interfaces, structs,
// slices, arrays and maps (unexported fields too, read only) and returns
// up to max paths that end on the pointer target. Functions (closures),
// channels and unsafe pointers are not looked into.
func findPaths(v reflect.Value, target uintptr, max int) []string {
	var out []string
	seen := map[uintptr]bool{}
	var walk func(v reflect.Value, path string, depth int)
	walk = func(v reflect.Value, path string, depth int) {
		if len(out) >= max || depth > 40 || !v.IsValid() {
			return
		}
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() {
				return
			}
			p := v.Pointer()
			if p == target && path != "" {
				out = append(out, path)
				return
			}
			if seen[p] {
				return
			}
			seen[p] = true
			walk(v.Elem(), path, depth+1)
		case reflect.Interface:
			walk(v.Elem(), path, depth+1)
		case reflect.Struct:
			for i := range v.NumField() {
				walk(v.Field(i), path+"."+v.Type().Field(i).Name, depth+1)
			}
		case reflect.Slice:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			fallthrough
		case reflect.Array:
			if !strings.Contains(v.Type().Elem().String(), "*") && v.Type().Elem().Kind() != reflect.Struct && v.Type().Elem().Kind() != reflect.Interface && v.Type().Elem().Kind() != reflect.Map && v.Type().Elem().Kind() != reflect.Slice {
				return // bytes, numbers: nothing to reach
			}
			for i := range v.Len() {
				walk(v.Index(i), fmt.Sprintf("%s[%d]", path, i), depth+1)
			}
		case reflect.Map:
			if v.IsNil() || seen[v.Pointer()] {
				return
			}
			seen[v.Pointer()] = true
			it := v.MapRange()
			for it.Next() {
				walk(it.Key(), path+"{key "+fmt.Sprint(it.Key().Type())+"}", depth+1)
				walk(it.Value(), path+"{value}", depth+1)
			}
		}
	}
	walk(v, "", 0)
	return out
}
