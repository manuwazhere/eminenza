//go:build spikeprobe

package embedded

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	g "github.com/anacrolix/generics"
	anlog "github.com/anacrolix/log"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// The pieces of our adapter added one at a time to the library alone, for
// the bisection of the download that stops with a seed connected (NOTES):
//
//	SPIKE_DIAL=1        our TCP listener and dialer on the address (option A
//	                    of the bind: DisableTCP, AddListener, AddDialer)
//	SPIKE_CALLBACKS=1   the callbacks of the tests (testLibConfig: requests,
//	                    messages read)
//	SPIKE_COMPLETION=1  our completion (completion.go) instead of the
//	                    library's bolt
//	SPIKE_SAMPLER=1     what the engine reads of a torrent every second (its
//	                    sampler) and every 50 ms (waitFor): stats, piece state
//	                    runs, peers and their pieces
//	SPIKE_KEEPALIVE=10s a shorter KeepAliveTimeout, to measure it as a
//	                    mitigation of the lost wake-up (not a default)
//	SPIKE_NOUTP=1       uTP off (DisableUTP), TCP only (not a default)
//
// In every step each client logs at Debug, keeping the lines about its
// connections (who closes one, and why), and a stopped download prints
// them with the addresses each torrent knows (KnownSwarm).
// Nothing else of the engine. SPIKE_RUNS downloads (300 by default); each
// ends complete, complete after a pause, or stopped (nothing for 90 s), and
// the summary counts them with the transport of the first connection.
func TestLibraryBisect(t *testing.T) {
	on := func(k string) bool { return os.Getenv(k) == "1" }
	dial, callbacks, ours, sampler := on("SPIKE_DIAL"), on("SPIKE_CALLBACKS"), on("SPIKE_COMPLETION"), on("SPIKE_SAMPLER")
	noUTP := on("SPIKE_NOUTP")
	runs := 300
	if v, err := strconv.Atoi(os.Getenv("SPIKE_RUNS")); err == nil {
		runs = v
	}
	// The transport of the first connection of the leecher, from the
	// library's PeerConnAdded callback.
	logs := map[string]*connLog{}
	var firstMu sync.Mutex
	first := ""
	// client returns the client and a func that closes it with its listener
	// and storage (the bolt of the completion), once.
	client := func(dir string, leecher bool) (*torrent.Client, func()) {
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
		cfg.NoDefaultPortForwarding, cfg.DisableWebtorrent, cfg.DisableIPv6 = true, true, true
		if dial {
			cfg.DisableTCP = true
		}
		if d, err := time.ParseDuration(os.Getenv("SPIKE_KEEPALIVE")); err == nil {
			cfg.KeepAliveTimeout = d
		}
		if noUTP {
			cfg.DisableUTP = true
		}
		clog := &connLog{}
		cfg.Logger = anlog.NewLogger(filepath.Base(dir)).WithFilterLevel(anlog.Debug)
		cfg.Logger.Handlers = []anlog.Handler{clog}
		logs[dir] = clog
		if callbacks && testLibConfig != nil {
			testLibConfig(cfg)
		}
		if leecher {
			cfg.Callbacks.PeerConnAdded = append(cfg.Callbacks.PeerConnAdded, func(pc *torrent.PeerConn) {
				firstMu.Lock()
				if first == "" {
					first = pc.Network
				}
				firstMu.Unlock()
			})
		}
		// As the engine (and the library for its own sockets): with port 0,
		// a TCP port taken makes the client try another.
		var cl *torrent.Client
		var l net.Listener
		for attempt := 1; ; attempt++ {
			cl, err = torrent.NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !dial {
				break
			}
			l, err = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(cl.LocalPort())))
			if err == nil {
				break
			}
			cl.Close()
			if !errors.Is(err, syscall.EADDRINUSE) || attempt == maxListenAttempts {
				t.Fatal(err)
			}
		}
		if dial {
			cl.AddListener(l)
			cl.AddDialer(torrent.NetworkDialer{Network: "tcp4", Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1")}}})
		}
		var once sync.Once
		closeAll := func() {
			once.Do(func() {
				cl.Close()
				if l != nil {
					l.Close()
				}
				st.Close()
			})
		}
		t.Cleanup(closeAll)
		return cl, closeAll
	}
	// read is what the engine reads of a torrent: the sampler, and Get.
	read := func(tor *torrent.Torrent) {
		info := infoOf(tor)
		_ = tor.Stats()
		_ = tor.Name()
		if info == nil {
			return
		}
		ranges := verifiedRanges(tor, info)
		_ = verifiedBytes(ranges, 0, tor.Length())
		_ = availability(tor, info, ranges)
		for _, pc := range tor.PeerConns() {
			_ = pc.PeerPieces()
		}
	}

	outcomes := map[string]int{}
	durations := map[string]int{}
	transports := map[string]int{}
	var pauses []string
	for run := 1; run <= runs; run++ {
		checkSpace(t, run)
		sdir, ldir := runDir(t, "seeder"), runDir(t, "leecher")
		data := makeTorrent(t, sdir, "Film", 256<<10, map[string]int{"film.mkv": 3<<20 + 123, "extra/info.nfo": 1000})
		mi, err := metainfo.Load(strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		s, closeS := client(sdir, false)
		st, err := s.AddTorrent(mi)
		if err != nil {
			t.Fatal(err)
		}
		<-st.GotInfo()
		for deadline := time.Now().Add(20 * time.Second); st.BytesMissing() > 0; {
			if time.Now().After(deadline) {
				t.Fatalf("run %d: the seeder did not check its data", run)
			}
			time.Sleep(20 * time.Millisecond)
		}
		firstMu.Lock()
		first = ""
		firstMu.Unlock()
		l, closeL := client(ldir, true)
		addr := ""
		for _, a := range s.ListenAddrs() {
			if a.Network() == "tcp" {
				addr = a.String()
			}
		}
		lt, err := l.AddMagnet("magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString() + "&dn=Film&x.pe=" + addr)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-lt.GotInfo()
			lt.DownloadAll()
		}()
		start := time.Now()
		ctx, stop := context.WithCancel(context.Background())
		if sampler {
			go func() {
				tick := time.NewTicker(50 * time.Millisecond)
				defer tick.Stop()
				for i := 0; ; i++ {
					select {
					case <-ctx.Done():
						return
					case <-tick.C:
					}
					read(lt) // Get, every 50 ms
					if i%20 == 0 {
						read(lt) // the sampler, every second
						read(st)
					}
				}
			}()
		}
		transport := func() string {
			firstMu.Lock()
			defer firstMu.Unlock()
			if first == "" {
				return "none"
			}
			return first
		}
		lastMissing, lastMove, paused := int64(-1), time.Now(), time.Duration(0)
		outcome := ""
		for outcome == "" {
			if lt.Info() != nil {
				m := lt.BytesMissing()
				if m == 0 {
					outcome = "complete"
					if paused > 0 {
						outcome = "complete after a pause"
					}
					break
				}
				if m != lastMissing {
					if idle := time.Since(lastMove); lastMissing >= 0 && idle > 2*time.Second {
						paused += idle
						pauses = append(pauses, fmt.Sprintf("run %d: pause of %s (%s)", run, idle.Round(100*time.Millisecond), transport()))
					}
					lastMissing, lastMove = m, time.Now()
				}
			}
			if time.Since(lastMove) > 90*time.Second {
				outcome = "stopped: " + stopMode(lt, st)
			} else if time.Since(start) > 180*time.Second {
				outcome = "very slow: not complete in 180 s, still moving"
			}
			if outcome != "" {
				t.Logf("run %d: %s, first connection %s, last chunk %s ago, %d bytes missing\n"+
					"=== leecher knows %v\n%s\n=== leecher's connection log\n%s\n=== seeder knows %v\n%s\n=== seeder's connection log\n%s",
					run, strings.ToUpper(outcome), transport(), time.Since(lastMove).Round(time.Second), lastMissing,
					known(lt), clientStatus(l), logs[ldir].String(), known(st), clientStatus(s), logs[sdir].String())
			}
			time.Sleep(20 * time.Millisecond)
		}
		stop()
		switch d := time.Since(start); {
		case d < 5*time.Second:
			durations["under 5 s"]++
		case d < 30*time.Second:
			durations["5 to 30 s"]++
		default:
			durations["30 s or more"]++
		}
		outcomes[outcome]++
		transports[transport()]++
		// The clients and their bolt closed first, then the directories of
		// the run go.
		closeL()
		closeS()
		forgetRecords()
		delete(logs, sdir)
		delete(logs, ldir)
		removeRunDir(t, run, sdir)
		removeRunDir(t, run, ldir)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "dial %v, callbacks %v, completion %v, sampler %v, keep-alive %q, uTP off %v, file I/O %q: %d downloads\n", dial, callbacks, ours, sampler,
		os.Getenv("SPIKE_KEEPALIVE"), noUTP, os.Getenv("TORRENT_STORAGE_DEFAULT_FILE_IO"), runs)
	for _, k := range sortedKeys(outcomes) {
		fmt.Fprintf(&b, "  %-60s %d\n", k, outcomes[k])
	}
	for _, k := range sortedKeys(durations) {
		fmt.Fprintf(&b, "  took %-55s %d\n", k, durations[k])
	}
	for _, k := range sortedKeys(transports) {
		fmt.Fprintf(&b, "  first connection %-43s %d\n", k, transports[k])
	}
	for _, p := range pauses {
		fmt.Fprintf(&b, "  %s\n", p)
	}
	t.Logf("SUMMARY %s", b.String())
}

// runDir makes a directory for one run in TMPDIR. The run removes it when
// it ends (removeRunDir), the test's cleanup if the run stops it: with
// t.TempDir the directories of every run stayed until the end of the test,
// and four copies of about 320 runs filled the disk of the server.
func runDir(t *testing.T, name string) string {
	d, err := os.MkdirTemp("", "bisect-"+name+"-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func removeRunDir(t *testing.T, run int, d string) {
	if err := os.RemoveAll(d); err != nil {
		t.Fatalf("run %d: removing %s: %v", run, d, err)
	}
}

// Below these a run does not start: the probe stops with a message while
// the log, often on the same disk, can still be written.
const (
	minFreeBytes      = 512 << 20
	minFreeInodesPart = 20 // 1/20 = 5% of the inodes
)

// checkSpace stops the test when TMPDIR is short of space or inodes.
func checkSpace(t *testing.T, run int) {
	dir := os.TempDir()
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		t.Fatalf("run %d: free space of %s: %v", run, dir, err)
	}
	if free := uint64(fs.Bavail) * uint64(fs.Bsize); free < minFreeBytes {
		t.Fatalf("run %d: %s has %d MiB free, under %d MiB: stopped before the disk is full", run, dir, free>>20, minFreeBytes>>20)
	}
	if fs.Files > 0 && uint64(fs.Ffree)*minFreeInodesPart < uint64(fs.Files) {
		t.Fatalf("run %d: %s has %d of %d inodes free, under 5%%: stopped before they run out", run, dir, fs.Ffree, fs.Files)
	}
}

// stopMode says how a stopped download (missing bytes unchanged for 90 s)
// stands: no connection, a request read and ready at the seeder but not
// sent, or the seeder's queues empty. Whether the leecher has requests
// outstanding is not looked at.
func stopMode(lt, st *torrent.Torrent) string {
	lc, sc := lt.PeerConns(), st.PeerConns()
	if len(lc) == 0 && len(sc) == 0 {
		return "no connection"
	}
	queued := 0
	for _, pc := range sc {
		unread, ready := serverQueues(pc)
		queued += len(unread) + len(ready)
		if len(ready) > 0 {
			return fmt.Sprintf("a request ready at the seeder, not sent (%s)", pc.Network)
		}
	}
	if queued == 0 && len(lc) > 0 {
		return fmt.Sprintf("seeder queues empty, leecher connected (%s)", lc[0].Network)
	}
	return "other"
}

// connLog keeps the last lines a client logs about its connections.
type connLog struct {
	mu    sync.Mutex
	lines []string
}

func (c *connLog) Handle(r anlog.Record) {
	text := r.Msg.Text()
	low := strings.ToLower(text)
	if !strings.Contains(low, "conn") && !strings.Contains(low, "clos") && !strings.Contains(low, "drop") && !strings.Contains(low, "keepalive") {
		return
	}
	c.mu.Lock()
	c.lines = append(c.lines, time.Now().Format("15:04:05.000")+" "+r.Level.LogString()+" "+text)
	if len(c.lines) > 60 {
		c.lines = c.lines[len(c.lines)-60:]
	}
	c.mu.Unlock()
}

func (c *connLog) String() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.lines, "\n")
}

// known is the addresses a torrent knows, to call again: the peers in
// reserve and those connected. Empty after a connection closed: the
// library takes an address out of the reserve when it calls it.
func known(t *torrent.Torrent) []string {
	var out []string
	for _, p := range t.KnownSwarm() {
		out = append(out, fmt.Sprint(p.Addr))
	}
	return out
}

func clientStatus(cl *torrent.Client) string {
	var b strings.Builder
	cl.WriteStatus(&b)
	return b.String()
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
