package embedded

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/anacrolix/dht/v2"
	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/mse"
	"github.com/anacrolix/torrent/storage"
	infohash_v2 "github.com/anacrolix/torrent/types/infohash-v2"
	"golang.org/x/time/rate"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/store"
	"github.com/manuwazhere/eminenza/internal/svcerr"
	"github.com/manuwazhere/eminenza/internal/upnp"
)

// Role is what a torrent is to the app; it takes the place of the category
// of qBittorrent.
type Role = download.Role

const (
	// Managed: a torrent of the requests, the only one List and Get show.
	Managed = download.RoleManaged
	// Manual: added by hand, outside the requests: ErrNotOurs to them.
	Manual = download.RoleManual
	// Retiring: its request deleted, it seeds until the minimum ratio and
	// then goes with its files (phase 2, session 4); not listed, like Manual.
	Retiring = download.RoleRetiring
)

// service is the name of the engine in the errors of a service.
const service = "motore torrent"

// stallAfter is how long a download may go without receiving data before
// it is stalled.
const stallAfter = 2 * time.Minute

// listenTCP opens our TCP listener of the bind; a test may replace it.
var listenTCP = net.Listen

// addToLibrary gives a torrent to the library; a test may replace it with
// one that refuses.
var addToLibrary = (*torrent.Client).AddTorrentSpec

// maxListenAttempts is how many ports are tried for the TCP listener of
// the bind with port 0, its port taken in TCP.
const maxListenAttempts = 10

// maxTorrentFile caps the size of a .torrent fetched from a URL.
const maxTorrentFile = 10 << 20

// Engine is the embedded torrent engine, a download.Downloader.
type Engine struct {
	cfg       Config
	now       func() time.Time
	libConfig func(*torrent.ClientConfig) // the tests' only; nil in the app
	readHook  func(key string)            // the tests' only: called first by every reading (reads.go); nil in the app
	bound     *bound                      // nil without the bind
	resolving *bound                      // bound, or with no bind the names alone; never nil once boot set it
	http      *http.Client

	onComplete func() // called by the sampler, outside mu, once a turn in which a torrent became complete (SetOnComplete); under mu
	onUp       func() // called once, outside mu, when startRetry has started the engine (SetOnUp); under mu

	cl    *torrent.Client
	dht   *dht.Server    // ours, on udp: with the bind and uTP off only
	udp   net.PacketConn // its socket, on the port of the TCP listener
	store storage.ClientImplCloser
	guard *guardedStore // the same storage as store, with its refusals (guardstore.go)
	pc    *completion
	dl    *rate.Limiter // the download limit; rate.Inf for none
	ul    *rate.Limiter // the upload limit; rate.Inf for none
	conns *connCounter  // with Config.CountConns only
	port  *upnp.Keeper  // the port on the router (portmap.go), under mu; nil: UPnP off, or not started
	peer  peerPort      // the port the engine chooses with the router (peerport.go)

	stop chan struct{}
	wg   sync.WaitGroup

	// The trackers (trackers.go). names: nil when offline, set by boot
	// before any torrent.
	names        *trackerNames
	announces    *announceLog
	trackersWake chan struct{}

	saveMu         sync.Mutex      // one write of the torrents in the database at a time
	pendingDeletes []pendingDelete // under saveMu: removals from the database that failed, tried again at the next save
	saveErrors     atomic.Int64
	budgetMu       sync.Mutex // one applyBudget at a time; the brake's changes too

	reads flights // the readings running (reads.go)

	// The brake (brake.go): how many times it was put on, the speed of the
	// data to the storage measured by the flusher (bytes per second, 0: not
	// yet), and the limit of the memory found (memory.go; 0: none).
	brakeTightens atomic.Int64
	arrival       atomic.Int64
	memLimit      atomic.Int64
	checked       atomic.Int64 // bytes of the pieces downloaded and checked good, as the brake saw them (checks_mib_s)
	checks        checksMeter  // the speed of the checks, from checked (memory.go)
	peaks         ratePeak     // the highest total speeds since the minute of the memory (memory.go)
	incoming      incoming     // the last connections the peers opened to us, by what they prove (incoming.go)

	last lastStop // the last stop, read at the start (shutdown.go)

	flushes     atomic.Int64 // flushes of files made (flush.go), the one in Close too
	flushErrors atomic.Int64 // flushes in the background that failed
	flushStreak atomic.Int64 // of them, in a row up to now (FlushFailures)

	// The sampler's only: the addresses banned by the library (for wrong
	// data) already seen, the new ones not told in the log yet, and when
	// the log last told some.
	banned     map[string]bool
	bannedNew  []string
	bannedTold time.Time

	// mu guards the fields below. It is never held while waiting for the
	// network, nor around a call into the library that may block.
	mu          sync.Mutex
	entries     []*entry    // an entry being added has t nil and is not shown
	seedMin     float64     // the seeding thresholds in force (SetSeedRatios)
	seedMax     float64     // 0: no maximum
	maxActive   int         // downloads at once, the others queued (SetMaxActive); 0: no queue
	braked      bool        // the brake is on (brake.go)
	brakeReason BrakeReason // why, set before it is put on
	brakeOns    []time.Time // when the brake was put on, the last minute (detail.go)
	rates       peerRates   // the speeds of the peers of the panel (detail.go); its own mutex
	// allTime: the bytes of all time as saved in the database (totals.go);
	// pendingMoved: those of the torrents removed whose row is still to
	// delete (pendingDeletes).
	allTime      store.EngineMoved
	pendingMoved store.EngineMoved
	// removing are the content paths whose files a removal is deleting
	// now: an add that would put files there waits (ErrBusy, or whenInfo).
	removing []string
	diskGone bool  // the disk of the downloads was away at the start (diskAway)
	down     error // set: the engine does not answer (bind unavailable, closed)
	closed   bool
	// restored: boot ended restore well in this process. Only then does Close
	// write the mark of a clean close: an engine that did not judge and bring
	// back its torrents says nothing of them, and the mark of the start
	// (not clean) stays for the next one.
	restored bool
	onDelete func(hash string, files bool)
}

// entry is a torrent of the engine.
type entry struct {
	t        *torrent.Torrent
	id       string         // the hash it is listed under, fixed: v1, or v2 cut to 40
	hashes   indexer.Hashes // under mu: the v2 hash of a v1 magnet comes with the metadata
	role     Role
	paused   bool
	trackers [][]string // as given, by name, fixed; what the library has may be by address
	given    [][]string // what the library has (giveTrackers); under mu
	// trackersMu is held while the library gets new trackers, and by remove
	// while it drops the torrent. Taken before mu.
	trackersMu sync.Mutex
	added      time.Time
	infoAt     time.Time // when the metadata came; zero before
	direct     []string  // the peers given in its magnet (x.pe), dialed again when it leaves the queue; fixed
	// dataBefore: some file of the torrent was on the disk when its
	// metadata came, before any piece was asked for. Its first check is a
	// check of data that were there (decideState: settling).
	dataBefore bool
	// fresh: added in this run (not brought back by restore or reconcile)
	// and not yet told in the log with its pieces (whenInfo); under mu.
	fresh bool

	uploadedBase   int64 // bytes sent in the runs before this one
	downloadedBase int64 // useful bytes received in the runs before this one
	// savedUp, savedDown: the counters as its row in the database has them,
	// already in the totals of all time (totals.go).
	savedUp, savedDown int64
	complete           time.Time // when it was first complete; zero: not yet
	ignoreMax          bool      // seeds on past the maximum ratio: resumed there by the person
	seedStopped        bool      // the sampler's: its upload stopped at the maximum ratio
	retireHits         int       // the sampler's: rounds in a row a retiring torrent was at the minimum
	verifying          bool      // Recheck is checking every piece again
	// judging: from its add until checkForeign has judged its files on the
	// disk (whenInfo), for a torrent not trusted: with data there, shown
	// as checking (settlingCheck), so that no monitor, adoption or removal
	// takes it as complete before the judgement; no data out (wantUp) and
	// not marked complete by the sampler (message 075, finding 2). The
	// library's own first check is off for it (DisableInitialPieceCheck,
	// (B)): only the completion of its pieces kept from an earlier run (a
	// row not judged: a stop before own) can bring it to 100% before
	// checkForeign starts (messages 052 and 075).
	judging bool
	// checkFailed: its judgement left pieces whose completion is not known
	// (knowRest): in error ("check failed"), no data in or out, not marked
	// judged and no piece asked for; Recheck judges it again (whenInfo,
	// with judgeKeep as its keep).
	checkFailed, judgeKeep bool
	// inWhenInfo: from the start of whenInfo (addSpecs, or Recheck after
	// a check that failed) until it ends, after DownloadAll or at any way
	// out. Meanwhile Recheck and Redownload are kept for its end
	// (recheckAfter), not run in parallel: a check of verify in parallel
	// would read the same pieces and see its verifying turned off by
	// checkForeign (message 066).
	inWhenInfo bool
	// recheckAfter: a Recheck or Redownload asked while inWhenInfo, started
	// once at the end of whenInfo (endWhenInfo), however many were asked
	// (D46); recheckFetch: one of them was a Redownload.
	recheckAfter, recheckFetch bool
	// invalid: a magnet whose metadata came with files outside its folder
	// (validPaths): in error, stopped for good, removed without its files.
	invalid bool
	// conflict: its files would land on another torrent's (guardedStore,
	// checkForeign): in error, stopped, nothing written, removed without
	// its files; a send that failed.
	conflict bool
	// content is where its files are, DOWNLOAD_DIR/name, once its metadata
	// are known (at the add for a .torrent, whenInfo for a magnet); "":
	// none yet, or invalid. Under mu. remove looks at it to keep the files
	// another torrent has.
	content string

	// The queue (queue.go). full: complete at the last sample. counted: it
	// counted for the queue at the last requeue, holding a slot unless
	// queued. queueHeld: its download disallowed by the queue and not given
	// back yet. queueTold, queuedAt: its wait told in the log, from then.
	full      bool
	counted   bool
	queued    bool
	queueHeld bool
	// brakeHeld: its download disallowed by the brake, given back when the
	// brake lets go (brake.go).
	brakeHeld bool
	queueTold bool
	queuedAt  time.Time

	// checkHeld: its data held by a check again (Recheck, no fetch) of a
	// torrent stopped for a missing file, until the check ends (verify).
	checkHeld bool

	// From the sampler.
	activity time.Time    // last time data came in or went out
	moved    int64        // bytes in and out at the last sample
	samples  []rateSample // the samples of the last speedWindow, the oldest first (speeds)
	speed    int64        // bytes per second in, over the samples
	upSpeed  int64        // bytes per second out, over the samples
	avail    float64      // distributed copies of the pieces missing; -1 unknown

	// The files on the disk, looked at by the flusher and by torrentOf at
	// most every filesCheckEvery: missing is a file of the torrent not there, or
	// shorter than its checked pieces need; once set it stays for the run.
	filesAt time.Time
	missing string
	// writeFault: missing is set because the storage keeps failing to keep
	// a piece of that file (checkWrites), not because the file is gone.
	writeFault bool
	// startCheck: missing was set at the start for a complete torrent whose
	// files are there and whose pieces are to be checked first
	// (diskcheck.go), until that check starts: shown as checking.
	startCheck bool
	// copied: retiring when the data were copied (store.OwnedByCopy): it goes
	// only whole, and never takes files that are not its own (retiring.go).
	copied bool
	// diskHeld: the disk of the downloads was away at the start, and the
	// torrent was not a complete one with its files known missing: no data,
	// no peer, not judged, until a start finds the disk.
	diskHeld bool
	// refetch: complete before, its data asked again by Redownload and not
	// all there yet; kept in its row.
	refetch bool

	// The sampler's only: the pieces refused for wrong data already told in
	// the log, and when.
	badTold   int64
	badToldAt time.Time

	flushedRead int64 // the flusher's only: the useful bytes in at its last flush of the files
}

// hash is the hash the torrent is listed under: v1, or v2 cut to 40.
func (e *entry) hash() string { return e.id }

// New starts the engine. A bind that is set but not there, or a port that
// cannot be had (PortError), does not fail: the engine starts down and every
// call answers with a service error; it tries again by itself while the cause
// may pass (mayPass).
func New(cfg Config) (*Engine, error) {
	return newEngineWith(cfg, time.Now, nil)
}

// newEngineWith is New with the clock given and, for the tests only, a
// change of the library's configuration before its client starts
// (libConfig: the callbacks of a diagnosis; nil: none).
func newEngineWith(cfg Config, now func() time.Time, libConfig func(*torrent.ClientConfig)) (*Engine, error) {
	if err := cfg.check(); err != nil {
		return nil, err
	}
	if cfg.DB == nil {
		return nil, errors.New("embedded: no database for the torrents of the engine")
	}
	e := &Engine{cfg: cfg, now: now, libConfig: libConfig, stop: make(chan struct{}), announces: newAnnounceLog(), trackersWake: make(chan struct{}, 1),
		seedMin: max(cfg.SeedRatioMin, 1), seedMax: max(cfg.SeedRatioMax, 0), maxActive: cfg.MaxActive}
	ip, err := e.bindAddr()
	if err == nil {
		err = e.boot(ip)
	}
	switch {
	case err == nil:
		e.openPort()
	case e.cl != nil:
		// The client runs: stopped as a whole.
		e.Close()
		return nil, err
	case mayPass(err):
		// The engine starts down, with no client and no thread but the one
		// that tries again.
		e.waitFor(err)
		e.wg.Add(1) // Close waits for it, and for the boot it may be in
		go e.startRetry(err)
	case ip == nil && cfg.Bind != "", errors.As(err, new(*PortError)):
		// A bind that cannot come back (an address that is not IPv4) or a
		// port that cannot be had is a setting to change, and the page that
		// changes it is of this process: the engine alone stays down.
		e.stayDown(err)
	default:
		return nil, err
	}
	return e, nil
}

// bindAddr is the address of the bind, nil without one.
func (e *Engine) bindAddr() (net.IP, error) {
	if e.cfg.Bind == "" {
		return nil, nil
	}
	return bindIP(e.cfg.Bind) // no lock: it asks the system
}

// mayPass reports whether what keeps the engine from starting may pass by
// itself, so that startRetry tries again: the bind that is not there, the
// port that another program has.
func mayPass(err error) bool {
	var pe *PortError
	return errors.Is(err, ErrBindUnavailable) || errors.As(err, &pe) && pe.Retried()
}

// waitFor leaves the engine down for err, which may pass, and says it once in
// the log.
func (e *Engine) waitFor(err error) {
	e.markDown(err)
	if errors.Is(err, ErrBindUnavailable) {
		e.log().Error("embedded: bind address not available: the engine is down and tries again", "every", bindRetryEvery.String(), "bind", e.cfg.Bind, "err", err)
		return
	}
	e.log().Error("embedded: port taken by another program: the engine is down and tries again", "every", portRetryEvery.String(), "port", e.cfg.Port, "err", err)
}

// stayDown leaves an engine that has not started down until the service
// restarts, and says why in the log.
func (e *Engine) stayDown(err error) {
	e.markDown(fmt.Errorf("%w: %w", ErrNotStarted, err))
	e.log().Error("embedded: the engine could not start: it stays down until the service restarts", "err", err)
}

// PortError: the engine could not listen on its port. Port is TORRENT_PORT, 0
// when any was good and none could be had. Err holds EADDRINUSE, EACCES or
// ErrWebPort.
type PortError struct {
	Port int
	Err  error
}

func (e *PortError) Error() string {
	return fmt.Sprintf("embedded: listen on port %d: %v", e.Port, e.Err)
}

func (e *PortError) Unwrap() error { return e.Err }

// Retried reports whether the engine tries the port again by itself: a chosen
// one that another program has. Anything else does not change by itself.
func (e *PortError) Retried() bool { return e.Port != 0 && errors.Is(e.Err, syscall.EADDRINUSE) }

// ErrWebPort: the port is the one of the web interface.
var ErrWebPort = errors.New("it is the port of the web interface")

// listenError is err of a start, as a PortError when it is about the port of
// the listeners: taken, or not allowed. Anything else (an address that is not
// there any more) stays as it is.
func listenError(port int, err error) error {
	var op *net.OpError
	if errors.Is(err, ErrWebPort) {
		return &PortError{Port: port, Err: err}
	}
	if errors.As(err, &op) && op.Op == "listen" && (errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.EACCES)) {
		return &PortError{Port: port, Err: err}
	}
	return fmt.Errorf("embedded: %w", err)
}

// portTaken reports whether a try with port 0 is to be made again on another
// port: this one is taken in TCP, or it is the one of the web interface.
func portTaken(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, ErrWebPort)
}

// ErrNotStarted is what a down engine answers with when it could not start and
// does not try again (the database, a port not allowed): a restart of the
// service is needed. Never with a bind or a port it waits for (mayPass).
var ErrNotStarted = errors.New("the engine did not start")

// errBootClosed is boot's when the engine was closed before or while it ran.
var errBootClosed = errors.New("closed while it started")

// boot starts the engine on ip (nil: no bind): the client, the threads and
// the torrents of the database. Nothing is held while it runs; what the
// calls of other threads read is published under mu, and down, if it was
// set, goes last, after restore, so that no call sees the torrents half
// there. Called by newEngineWith, or by startRetry, again when the port was
// taken: one that failed before its client ran leaves nothing open.
func (e *Engine) boot(ip net.IP) (err error) {
	cfg := e.cfg
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return errBootClosed
	}
	if cfg.Port != 0 && cfg.Port == cfg.webPort(ip) {
		// Not even tried: the engine starts before the web interface, which
		// would then find its port taken.
		return &PortError{Port: cfg.Port, Err: ErrWebPort}
	}
	// Before anything starts or is written: it may wait for the router.
	e.firstPort()
	defer func() {
		if err != nil {
			e.dropHeld()
		}
	}()
	var bd *bound
	dns := ""
	if ip != nil || cfg.DNS != "" {
		dns, _ = dnsServer(cfg.DNS) // checked by cfg.check
	}
	res := newBound(ip, dns)
	res.remember(e.stop)
	h := &http.Client{Timeout: 30 * time.Second}
	switch {
	case ip != nil:
		bd = res
		h.Transport = &http.Transport{DialContext: res.dialContext}
	case dns != "":
		h.Transport = &http.Transport{DialContext: res.dialContext, Proxy: http.ProxyFromEnvironment}
	default: // the transport of the system, but for the names
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = res.dialContext
		h.Transport = tr
	}
	var names *trackerNames
	if !cfg.Offline {
		var times nameTimes
		if cfg.hooks != nil {
			times = cfg.hooks.names
		}
		names = newTrackerNames(res, times)
	}
	e.mu.Lock()
	e.bound, e.resolving, e.http, e.names = bd, res, h, names
	if names != nil {
		e.announces.answered = names.answered // before the library has any torrent
	}
	e.mu.Unlock()
	// The state of a binary from before the database first, so that the
	// mark of its stop is read against its torrents.
	if err := e.importState(context.Background()); err != nil {
		return err
	}
	allTime, err := e.cfg.DB.EngineTotals(context.Background())
	if err != nil {
		return fmt.Errorf("embedded: %w", err)
	}
	e.mu.Lock()
	e.allTime = allTime
	e.mu.Unlock()
	last, err := e.readStop()
	if err != nil {
		return err
	}
	e.last = last
	disk, err := e.surveyDisk(context.Background())
	if err != nil {
		return fmt.Errorf("embedded: the torrents of the database: %w", err)
	}
	e.mu.Lock()
	e.diskGone = disk.gone
	e.mu.Unlock()
	// Not clean from here, before anything starts: a process that dies while
	// the engine starts leaves a stop that is not clean.
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return fmt.Errorf("embedded: %w", err)
	}
	if err := e.markRunning(last); err != nil {
		return err
	}
	if err := e.start(!disk.noFolder); err != nil {
		// Nothing ran: the mark goes back to what it was.
		if merr := e.writeMark(shutdownMark{Clean: last.clean, Closed: last.closed}); merr != nil {
			e.log().Warn("embedded: putting the shutdown mark back", "err", merr)
		}
		return err
	}
	if !last.clean {
		e.log().Warn("embedded: the last stop was not clean: torrents that may have lost pieces are checked again", "last_clean_close", last.closedValue())
	}
	mw := newMemoryWatch()
	mw.check(e, true)
	e.checks.sample(e.now(), e.checked.Load())
	e.wg.Add(5)
	go e.sampler()
	go e.trackerLoop()
	go e.flusher()
	go e.memoryLoop(mw)
	go e.brakeLoop()
	if err := e.restore(context.Background(), disk); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.restored = true // restore ended well, even if Close came meanwhile
	if e.closed {
		return errBootClosed // Close has the last word: down stays "engine closed"
	}
	e.down = nil
	return nil
}

// startRetry starts an engine that is down for something that may pass (why,
// mayPass): it looks for the bind every bindRetryEvery, for the port every
// portRetryEvery, and boots the engine when they are there; one may give way
// to the other. A start that fails for any other reason is told and not tried
// again: the engine stays down, with ErrNotStarted, until the service
// restarts.
func (e *Engine) startRetry(why error) {
	defer e.wg.Done()
	every := func() time.Duration {
		if errors.Is(why, ErrBindUnavailable) {
			return bindRetryEvery
		}
		return portRetryEvery
	}
	since := time.Now()
	told := since
	tick := time.NewTicker(every())
	defer tick.Stop()
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
		}
		forBind := errors.Is(why, ErrBindUnavailable)
		ip, err := e.bindAddr()
		unusable := err != nil
		if err == nil && !forBind {
			err = e.tryPort(ip)
		}
		if err == nil {
			err = e.boot(ip)
		}
		switch {
		case err == nil:
			if forBind {
				e.log().Info("embedded: bind address available, engine started", "after", time.Since(since).Round(time.Second).String(), "bind", e.cfg.Bind)
			} else {
				e.log().Info("embedded: port free, engine started", "after", time.Since(since).Round(time.Second).String(), "port", e.cfg.Port)
			}
			e.log().Info("embedded engine ready", "download_dir", e.SaveRoot(), "listening", e.ListenAddrs())
			e.openPort()
			// Up, restored and said: whoever waits for the engine (the monitor)
			// is told, outside the lock. Never on the paths that end down.
			e.mu.Lock()
			up := e.onUp
			e.mu.Unlock()
			if up != nil {
				up()
			}
			return
		case errors.Is(err, errBootClosed):
			return
		case mayPass(err):
			if errors.Is(err, ErrBindUnavailable) != forBind {
				why, told = err, time.Now()
				e.waitFor(err)
				tick.Reset(every())
				continue
			}
			if time.Since(told) < bindReminderEvery {
				continue
			}
			told = time.Now()
			down := time.Since(since).Round(time.Second).String()
			if forBind {
				e.log().Warn("embedded: bind address still not available: the engine is down", "bind", e.cfg.Bind, "for", down, "err", err)
			} else {
				e.log().Warn("embedded: port still taken by another program: the engine is down", "port", e.cfg.Port, "for", down, "err", err)
			}
			continue
		}
		e.markDown(fmt.Errorf("%w: %w", ErrNotStarted, err))
		switch {
		case unusable:
			e.log().Error("embedded: bind address unusable: the engine stays down until the service restarts", "bind", e.cfg.Bind, "err", err)
		case forBind:
			e.log().Error("embedded: bind address available but the engine could not start: it stays down until the service restarts", "bind", e.cfg.Bind, "err", err)
		default:
			e.log().Error("embedded: port free but the engine could not start: it stays down until the service restarts", "port", e.cfg.Port, "err", err)
		}
		return
	}
}

// tryPort is the error of a port still taken, nil otherwise: a look before a
// boot, which reads the files of every torrent and writes the mark of the
// stop, too much for every try. Whatever else is wrong, boot tells.
func (e *Engine) tryPort(ip net.IP) error {
	v, host := "", ""
	if ip != nil {
		v, host = "4", ip.String()
	}
	if err := tryListen(v, host, e.cfg.Port, e.wantsUDP()); errors.Is(err, syscall.EADDRINUSE) {
		return &PortError{Port: e.cfg.Port, Err: err}
	}
	return nil
}

// SetOnUp sets what startRetry calls, once, when the engine, down for the lack
// of its bind or for its port taken, has started (restore done, down cleared, "ready" said). It is
// not called by a start that works at once (the first round of whoever
// waits comes after it), nor when the start fails for good. nil: nothing. The function runs on the thread of the retry: it must
// not block.
func (e *Engine) SetOnUp(f func()) {
	e.mu.Lock()
	e.onUp = f
	e.mu.Unlock()
}

// SetOnComplete sets what the sampler calls, at most once per turn and outside
// every lock, when at least one torrent has become complete in that turn (the
// monitor is then woken to import it at once). Not called for a torrent
// already complete when the engine restarts, nor for one still being judged.
// nil: nothing. The function runs on the thread of the sampler: it must not
// block.
func (e *Engine) SetOnComplete(f func()) {
	e.mu.Lock()
	e.onComplete = f
	e.mu.Unlock()
}

func (e *Engine) start(makeFolder bool) error {
	cfg := e.cfg
	if makeFolder {
		if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
			return fmt.Errorf("embedded: %w", err)
		}
	}
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return fmt.Errorf("embedded: %w", err)
	}
	// Our completion, over bolt, chosen here: the library's default depends
	// on CGO (SQLite with it, bolt without), and its bolt one reads the
	// database once for each piece (completion.go). The files keep their
	// final names (no .part files, with which the library keeps the
	// completion in memory only).
	pc, err := newCompletion(cfg.StateDir)
	if err != nil {
		return fmt.Errorf("embedded: %w", err)
	}
	e.pc = pc
	// The library's log, client and storage, through the filter.
	libLog := slog.New(libLogHandler(e))
	// The file storage behind the check of guardedStore.
	e.guard = newGuardedStore(storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   cfg.DownloadDir,
		FilePathMaker:   storagePath,
		PieceCompletion: pc,
		UsePartFiles:    g.Some(false),
		// The classic file IO, whatever TORRENT_STORAGE_DEFAULT_FILE_IO says
		// (the library reads it only for a storage without DisableMmap):
		// with mmap a file that grows or is replaced under a torrent is not
		// seen, a deleted one keeps its space until the process ends, and
		// one cut short under a mapping faults the process (NOTES, 21
		// November). Only the probes may ask for mmap (probeMmap).
		DisableMmap: !probeMmap(),
		// The checks of the pieces of a file still receiving data read it
		// without SEEK_DATA (patch 8 of the library): on ZFS each one would
		// wait for a txg, and the checks stayed at ~50 MiB/s under the data
		// arriving (outcome 355).
		SkipSeekDataWhileWriting: true,
		Logger:                   libLog,
	}), cfg.DownloadDir, storagePath)
	e.guard.noEmpty = !makeFolder
	e.store = e.guard

	tc := torrent.NewDefaultClientConfig()
	tc.Slogger = libLog
	tc.DataDir = cfg.DownloadDir
	tc.DefaultStorage = e.store
	tc.ListenPort = cfg.Port
	if e.peer.first != 0 {
		tc.ListenPort = e.peer.first
	}
	tc.Seed = true
	tc.DisableWebtorrent = true
	tc.NoDefaultPortForwarding = true // ours does it: openPort
	// Our limiters, always, also with no limit: the library wraps each
	// connection with the download one when it opens (none without it, and
	// a limit set later would miss the connections open), and its default
	// upload one is shared by every client of the process. SetRateLimits
	// changes them while the engine runs.
	dl, ul := rate.NewLimiter(rate.Inf, 0), rate.NewLimiter(rate.Inf, 0)
	setLimiter(dl, cfg.DownloadLimit, downloadBurst(cfg.DownloadLimit))
	setLimiter(ul, cfg.UploadLimit, uploadBurst)
	e.mu.Lock()
	e.dl, e.ul = dl, ul // read by RateLimits and writeStatus, which do not wait for down
	e.mu.Unlock()
	tc.DownloadRateLimiter, tc.UploadRateLimiter = dl, ul
	// The checks of the pieces (brake.go, outcome 350): their reads overlap,
	// so more of them keep up with a slow read path, on one core too.
	tc.PieceHashersPerTorrent, tc.MaxActivePieceHashers = pieceHashers()
	// A torrent starts with the cap per torrent; applyBudget lowers it when
	// a global cap is set.
	tc.EstablishedConnsPerTorrent = cfg.perTorrentConns()
	if cfg.Offline {
		tc.NoDHT, tc.DisableTrackers, tc.DisablePEX, tc.DisableWebseeds = true, true, true, true
	}
	tc.DisableUTP = !cfg.UTP
	switch cfg.Encryption {
	case EncryptionPlainFirst:
		tc.HeaderObfuscationPolicy = torrent.HeaderObfuscationPolicy{Preferred: false, RequirePreferred: false}
	case EncryptionRequire:
		tc.HeaderObfuscationPolicy = torrent.HeaderObfuscationPolicy{Preferred: true, RequirePreferred: true}
		tc.CryptoProvides = mse.CryptoMethodRC4
		tc.CryptoSelector = func(mse.CryptoMethod) mse.CryptoMethod { return mse.CryptoMethodRC4 }
	}
	if b := e.bound; b != nil {
		// Option A of the spike: the library's TCP dialer does not leave
		// from the listen address, so TCP is ours, listener and dialer;
		// uTP and the DHT on it follow ListenHost.
		host := b.ip.String()
		tc.ListenHost = func(string) string { return host }
		tc.DisableTCP = true
		tc.DisableIPv6 = true
		tc.TrackerListenPacket = b.listenPacket
	}
	r := e.resolving
	tc.TrackerDialContext = r.dialContext
	tc.HTTPDialContext = r.dialContext
	if e.bound == nil && cfg.DNS == "" {
		// The library's own transport, which without a dialer of ours has
		// HTTP/2 for the web seeds: a DialContext alone turns it off.
		tc.WebTransport = &http.Transport{Proxy: tc.HTTPProxy, DialContext: r.dialContext, MaxConnsPerHost: 10, ForceAttemptHTTP2: true}
	}
	tc.DhtStartingNodes = func(string) dht.StartingNodesGetter {
		return func() ([]dht.Addr, error) { return r.bootstrap(context.Background()) }
	}
	if cfg.CountConns {
		e.conns = newConnCounter()
		e.conns.install(&tc.Callbacks)
	}
	tc.Callbacks.CompletedHandshake = e.onHandshake
	// With the bind and uTP off the library would open a UDP socket of its
	// own for the DHT, not among its listeners: our TCP listener would then
	// not know its port. The DHT goes on a socket of ours instead, on the
	// port of the TCP listener, which the DHT announces.
	ownDHT := e.bound != nil && !cfg.UTP && !cfg.Offline
	if ownDHT {
		tc.NoDHT = true
	}
	if e.libConfig != nil {
		e.libConfig(tc)
	}
	var ip net.IP
	if e.bound != nil {
		ip = e.bound.ip
	}
	webPort := cfg.webPort(ip) // 0, which no listener has: the two do not meet
	var cl *torrent.Client
	var l net.Listener
	switch {
	case e.bound == nil:
		// With port 0 the system may give the port of the web interface: again.
		for attempt := 1; ; attempt++ {
			cl, err = torrent.NewClient(tc)
			if err != nil && tc.ListenPort != cfg.Port {
				// The one chosen with the router, taken since it was looked at.
				e.log().Warn("embedded: the port chosen cannot be had: any other", "port", tc.ListenPort, "err", err)
				tc.ListenPort = cfg.Port
				continue
			}
			if err != nil {
				e.store.Close()
				return listenError(cfg.Port, err)
			}
			if webPort == 0 || cl.LocalPort() != webPort {
				break
			}
			cl.Close()
			if attempt == maxListenAttempts {
				e.store.Close()
				return &PortError{Port: cfg.Port, Err: ErrWebPort}
			}
		}
	case cfg.UTP:
		// Our TCP listener takes the port the library's uTP socket got.
		// With port 0 that port may be taken in TCP already (by a
		// connection, another process): then, as the library does for its
		// own sockets (listenAllRetry), the client is closed and made
		// again, on another port. A fixed port taken is an error.
		for attempt := 1; ; attempt++ {
			cl, err = torrent.NewClient(tc)
			if err != nil {
				e.store.Close()
				return listenError(cfg.Port, err)
			}
			if port := cl.LocalPort(); port == webPort {
				err = ErrWebPort
			} else {
				l, err = listenTCP("tcp4", net.JoinHostPort(e.bound.ip.String(), strconv.Itoa(port)))
			}
			if err == nil {
				break
			}
			cl.Close()
			if cfg.Port != 0 || !portTaken(err) || attempt == maxListenAttempts {
				e.store.Close()
				return listenError(cfg.Port, fmt.Errorf("tcp listener on the bind: %w", err))
			}
		}
	default:
		// TCP only: our sockets first, UDP for the DHT then TCP on its
		// port, retried as above with port 0; the client after.
		for attempt := 1; ; attempt++ {
			e.udp, l, err = e.bound.listenPair(cfg.Port, ownDHT)
			if err == nil && l.Addr().(*net.TCPAddr).Port == webPort {
				l.Close()
				if e.udp != nil {
					e.udp.Close()
				}
				err = ErrWebPort
			}
			if err == nil {
				break
			}
			if cfg.Port != 0 || !portTaken(err) || attempt == maxListenAttempts {
				e.store.Close()
				return listenError(cfg.Port, fmt.Errorf("listeners on the bind: %w", err))
			}
		}
		cl, err = torrent.NewClient(tc)
		if err != nil {
			l.Close()
			if e.udp != nil {
				e.udp.Close()
			}
			e.store.Close()
			return fmt.Errorf("embedded: %w", err)
		}
		if e.udp != nil {
			e.dht, err = cl.NewAnacrolixDhtServer(e.udp)
			if err != nil {
				cl.Close()
				l.Close()
				e.udp.Close()
				e.store.Close()
				return fmt.Errorf("embedded: dht: %w", err)
			}
			cl.AddDhtServer(torrent.AnacrolixDhtServerWrapper{Server: e.dht})
		}
	}
	if b := e.bound; b != nil {
		cl.AddListener(l)
		cl.AddDialer(torrent.NetworkDialer{Network: "tcp4", Dialer: b.dialer})
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			<-e.stop
			l.Close()
		}()
	}
	// Last, with the listeners and the dialer in: ListenAddrs and writeStatus
	// read the client without waiting for down.
	e.mu.Lock()
	e.cl = cl
	e.mu.Unlock()
	return nil
}

// bootstrap resolves the global DHT nodes, from the memory of the names: every
// torrent asks for them while no node is known.
func (b *bound) bootstrap(ctx context.Context) ([]dht.Addr, error) {
	var out []dht.Addr
	for _, hp := range dht.DefaultGlobalBootstrapHostPorts {
		host, port, err := net.SplitHostPort(hp)
		if err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		ips, err := b.names.Addrs(ctx, host)
		cancel()
		if err != nil {
			continue
		}
		p, _ := strconv.Atoi(port)
		for _, ip := range ips {
			out = append(out, dht.NewAddr(&net.UDPAddr{IP: ip, Port: p}))
		}
	}
	return out, nil
}

// Close stops the engine: from then on every call answers with a service
// error; the goroutines of the engine end, then the library and the store
// close. No lock is held while they do.
func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	e.down = errors.New("engine closed")
	e.mu.Unlock()
	close(e.stop)
	start := time.Now()
	portClosed := e.closePort()
	defer portClosed() // last, with everything on the disk
	e.wg.Wait()
	if e.cl == nil {
		return nil
	}
	// The torrents that got data in this run, to flush once the library
	// writes no more: before the mark of a clean close. What came since the
	// last flush is at most what is left to write (the kernel may have
	// written part of it already).
	var written []*entry
	var torrents, conns int
	var unflushed int64
	e.mu.Lock()
	for _, en := range e.entries {
		if en.t != nil {
			written = append(written, en)
		}
	}
	e.mu.Unlock()
	torrents = len(written)
	for _, en := range written {
		st := en.t.Stats()
		conns += st.ActivePeers
		unflushed += st.BytesReadUsefulData.Int64() - en.flushedRead // the flusher has ended
	}
	written = slices.DeleteFunc(written, func(en *entry) bool {
		st := en.t.Stats()
		return st.BytesReadUsefulData.Int64() == 0
	})
	e.log().Info("embedded: closing", "torrents", torrents, "connections", conns, "unflushed_bytes", unflushed)
	phase := func(name string, since time.Time, attrs ...any) {
		e.log().Info("embedded: close phase", append([]any{"phase", name, "took", time.Since(since).Round(time.Millisecond)}, attrs...)...)
	}

	var errs []error
	t := time.Now()
	if err := e.saveState(); err != nil {
		errs = append(errs, err)
	}
	phase("save the torrents", t)
	t = time.Now()
	errs = append(errs, e.cl.Close()...)
	phase("close the library", t)
	t = time.Now()
	for _, en := range written {
		if err := e.flushFiles(en); err != nil {
			errs = append(errs, fmt.Errorf("embedded: final flush: %w", err))
		}
	}
	e.flushes.Add(1)
	phase("flush the files", t, "torrents", len(written), "bytes", unflushed)
	if e.dht != nil {
		t = time.Now()
		e.dht.Close()
		e.udp.Close() // the DHT may have closed it already: no error kept
		phase("close the DHT", t)
	}
	t = time.Now()
	if err := e.store.Close(); err != nil {
		errs = append(errs, err)
	}
	phase("close the database of the pieces", t)
	e.mu.Lock()
	restored := e.restored
	e.mu.Unlock()
	switch {
	case len(errs) > 0 || !restored:
	case e.diskGone && !e.last.clean:
		// The check after the stop that was not clean could not be made at
		// this start, with the disk of the downloads away: the mark of the
		// start stays, not clean and with the old time, and the start that
		// finds the disk makes it.
		e.log().Info("embedded: the stop before this start was not clean and the disk of the downloads was away: the torrents are checked at the next start")
	default:
		// Last: the state and the pieces (synced by the completion's
		// Close) are on the disk. Not after a boot whose restore did not
		// end well: the mark of the start (not clean) stays.
		t = time.Now()
		errs = append(errs, e.markClean())
		phase("write the mark of a clean close", t)
	}
	err := errors.Join(errs...)
	e.log().Info("embedded: closed", "took", time.Since(start).Round(time.Millisecond), "clean", err == nil && restored)
	return err
}

// listenPort is the port the peers reach the engine at: the one it really
// listens on (TORRENT_PORT 0 lets the system choose it), or the one asked
// for while it listens on none.
func (e *Engine) listenPort() int {
	for _, a := range e.ListenAddrs() {
		if t, ok := a.(*net.TCPAddr); ok && t.Port > 0 {
			return t.Port
		}
	}
	return e.cfg.Port
}

// ListenAddrs returns the addresses the engine listens on.
func (e *Engine) ListenAddrs() []net.Addr {
	cl := e.client()
	if cl == nil {
		return nil
	}
	var out []net.Addr
	for _, l := range cl.Listeners() {
		out = append(out, l.Addr())
	}
	return out
}

// client is the library's client, nil until the engine has started: it
// comes with a boot that may run while others ask.
func (e *Engine) client() *torrent.Client {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cl
}

// Down says why the engine does not answer, nil when it does: the bind that
// is not there or the port taken (PortError.Retried), which it tries again;
// ErrNotStarted when it could not start and does not; or that it is closed.
func (e *Engine) Down() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.down
}

// SaveRoot is the folder of the downloads, for download.FilesRemovable.
func (e *Engine) SaveRoot() string { return e.cfg.DownloadDir }

// Name is the name of the engine in the messages.
func (e *Engine) Name() string { return service }

// Label, Kind and Elsewhere say what the downloader is (download.Describer):
// a torrent that is not the app's is one added by hand (RoleManual).
func (e *Engine) Label() string     { return "il motore integrato" }
func (e *Engine) Kind() string      { return "embedded" }
func (e *Engine) Elsewhere() string { return "fra i torrent aggiunti a mano del motore integrato" }

// unreachable is the error of every call while the engine is down. Under mu.
func (e *Engine) unreachable(op string) error {
	if e.down == nil {
		return nil
	}
	return svcerr.New(service, svcerr.Unreachable, fmt.Errorf("%s: %w", op, e.down))
}

// markDown makes the engine stop answering. Once closed, closed it stays.
func (e *Engine) markDown(err error) {
	e.mu.Lock()
	if !e.closed {
		e.down = err
	}
	e.mu.Unlock()
}

// Add adds the torrents of the app.
func (e *Engine) Add(ctx context.Context, opts download.AddOptions) error {
	return e.add(ctx, opts, Managed)
}

// AddManual adds torrents by hand, outside the requests.
func (e *Engine) AddManual(ctx context.Context, opts download.AddOptions) error {
	return e.add(ctx, opts, Manual)
}

// spec is a torrent to add, with what it was added from: a magnet link, or
// the content of a .torrent.
type spec struct {
	ts     *torrent.TorrentSpec
	hashes indexer.Hashes
	magnet string
	data   []byte
}

func (e *Engine) add(ctx context.Context, opts download.AddOptions, role Role) error {
	if len(opts.URLs) == 0 && len(opts.Files) == 0 {
		return errors.New("add torrent: no urls or files")
	}
	for _, u := range opts.URLs {
		if strings.ContainsAny(u, "\r\n") || strings.TrimSpace(u) == "" {
			return fmt.Errorf("add torrent: invalid url %q", u)
		}
	}
	for _, tf := range opts.Files {
		if len(tf.Data) == 0 {
			return fmt.Errorf("add torrent: empty file %q", tf.Name)
		}
	}
	e.mu.Lock()
	err := e.unreachable("add torrent")
	e.mu.Unlock()
	if err != nil {
		return err
	}

	// Read and fetch everything first, without the lock.
	var specs []spec
	for _, u := range opts.URLs {
		s, err := e.urlSpec(ctx, u)
		if err != nil {
			return err
		}
		specs = append(specs, s)
	}
	for _, tf := range opts.Files {
		s, err := fileSpec(tf.Data)
		if err != nil {
			return fmt.Errorf("add torrent %s: %w", tf.Name, err)
		}
		specs = append(specs, s)
	}
	added := make([]addOpts, len(specs))
	now := e.now()
	for i, s := range specs {
		added[i] = addOpts{role: role, paused: opts.Paused, added: now, trackers: s.ts.Trackers}
	}
	return e.addSpecs(ctx, specs, added)
}

// addOpts is how a torrent is added: new, or restored from the database.
type addOpts struct {
	role       Role
	paused     bool
	added      time.Time
	trackers   [][]string // by name, as given
	uploaded   int64      // bytes sent before this run
	downloaded int64      // useful bytes received before this run
	complete   time.Time  // when it was first complete; zero: not yet
	ignoreMax  bool
	kept       bool // restored: its row is in the database already
	owned      bool // restored and judged in an earlier run (owned_at): trusted
	// invalid: restored, refused in an earlier run when its metadata came
	// (its row marked): added stopped, invalid at once, no metadata asked.
	invalid bool
	// missing: restored complete, with this file not there or not as it
	// should be: added stopped, in «missing files». With startCheck its files
	// are there and the completion does not have all of its pieces: they are
	// checked from the disk at once, still stopped.
	missing    string
	startCheck bool
	diskHeld   bool // restored with the disk away: held (entry.diskHeld)
	copied     bool // entry.copied
	refetch    bool // restored in the middle of a Redownload
}

// addSpecs adds torrents to the library, refusing them all when one is
// there already. A new torrent gets its row in the database first, then
// goes to the library; if the library refuses it, the row goes. So a
// torrent of the requests never comes back after a restart as one added by
// hand, nor not at all. Its .torrent is in the row, now or when its
// metadata come.
func (e *Engine) addSpecs(ctx context.Context, specs []spec, opts []addOpts) error {
	return e.addSpecsWhen(ctx, specs, opts, true)
}

// addSpecsWhen is addSpecs; with up false it does not ask whether the engine
// is down, for restore, which runs while it is (boot, until restore ends).
func (e *Engine) addSpecsWhen(ctx context.Context, specs []spec, opts []addOpts, up bool) error {
	for i := range specs {
		specs[i].ts.Trackers = opts[i].trackers
		if e.cfg.Offline {
			specs[i].ts.Trackers = nil
		} else if e.names != nil {
			// The names not known yet come later (trackerLoop): nothing waits.
			specs[i].ts.Trackers = e.names.tiers(opts[i].trackers)
		}
	}

	if up && e.folderGone() {
		// It would make the folder of the disk that is not there.
		return fmt.Errorf("add torrent: %w: %w", download.ErrDiskGone, download.ErrBusy)
	}
	// The check for a torrent already there reserves the entries under the
	// lock; the library is called after, without it.
	e.mu.Lock()
	if up {
		if err := e.unreachable("add torrent"); err != nil {
			e.mu.Unlock()
			return err
		}
	}
	for i, s := range specs {
		if err := supported(s); err != nil {
			// Read by urlSpec and fileSpec already: a second guard.
			e.mu.Unlock()
			return fmt.Errorf("add torrent %s: %w", s.hashes.Primary(), err)
		}
		if c := specContent(e.cfg.DownloadDir, s); c != "" && e.beingRemoved(c) {
			e.mu.Unlock()
			return fmt.Errorf("add torrent %s: %s: %w", s.hashes.Primary(), c, download.ErrBusy)
		}
		for _, there := range e.entries {
			if hasAny(there.hashes, s.hashes) {
				e.mu.Unlock()
				return fmt.Errorf("add torrent %s: already there: %w", s.hashes.Primary(), download.ErrRejected)
			}
		}
		for _, other := range specs[:i] {
			if hasAny(other.hashes, s.hashes) {
				e.mu.Unlock()
				return fmt.Errorf("add torrent %s: twice in the same add: %w", s.hashes.Primary(), download.ErrRejected)
			}
		}
	}
	now := e.now()
	reserved := make([]*entry, len(specs))
	for i, s := range specs {
		o := opts[i]
		reserved[i] = &entry{id: s.hashes.Primary(), hashes: s.hashes, role: o.role, paused: o.paused, trackers: o.trackers, given: s.ts.Trackers, added: o.added,
			uploadedBase: o.uploaded, downloadedBase: o.downloaded, savedUp: o.uploaded, savedDown: o.downloaded,
			complete: o.complete, ignoreMax: o.ignoreMax, invalid: o.invalid, content: specContent(e.cfg.DownloadDir, s),
			missing: o.missing, startCheck: o.startCheck, recheckAfter: o.startCheck, diskHeld: o.diskHeld, refetch: o.refetch, copied: o.copied,
			activity: now, samples: []rateSample{{at: now}}, avail: -1, full: !o.complete.IsZero(), direct: s.ts.PeerAddrs, fresh: up}
	}
	e.entries = append(e.entries, reserved...)
	e.wg.Add(1) // Close waits for the adding to end
	e.mu.Unlock()
	defer e.wg.Done()

	unreserve := func(i int) {
		e.mu.Lock()
		e.entries = slices.DeleteFunc(e.entries, func(x *entry) bool { return x == reserved[i] })
		e.mu.Unlock()
	}
	var errs []error
	for i, s := range specs {
		if !opts[i].kept {
			if err := e.keep(ctx, e.newRow(s, opts[i])); err != nil {
				unreserve(i)
				if errors.Is(err, store.ErrDuplicate) {
					err = fmt.Errorf("%w: %w", err, download.ErrRejected)
				}
				errs = append(errs, fmt.Errorf("add torrent %s: keeping it in the database: %w", s.hashes.Primary(), err))
				continue
			}
		}
		queued := e.queuesOnAdd(opts[i])
		if queued || opts[i].invalid || opts[i].diskHeld {
			s.ts.PeerAddrs = nil // dialed when it leaves the queue (direct); never when invalid or held
		}
		if opts[i].kept && opts[i].owned {
			// A torrent of the database judged in an earlier run: the files
			// at its paths are its own (guardedStore). One not judged (in
			// conflict, or stopped while its files were checked) is judged
			// again by checkForeign.
			e.guard.trust(s.hashes)
		}
		// To be judged by whenInfo (checkForeign) unless trusted. Its files
		// are read once, by checkForeign: no first check of the library,
		// whose completion of the pieces checkForeign makes known
		// (knowRest). One trusted keeps it (a check after a stop that was
		// not clean).
		toJudge := !opts[i].invalid && !opts[i].diskHeld && !e.guard.isTrusted(s.hashes)
		// One stopped for its files is checked by Recheck, or by the check
		// of the start.
		s.ts.DisableInitialPieceCheck = toJudge || opts[i].missing != "" || opts[i].diskHeld
		// AddTorrentSpec does not wait for the network: hashing and
		// fetching go on in the library's own goroutines.
		t, _, err := addToLibrary(e.cl, s.ts)
		if err == nil {
			en := reserved[i]
			t.SetOnWriteChunkError(func(err error) { e.writeFailed(en, err) })
		}
		if err == nil && (opts[i].paused || opts[i].missing != "") {
			// The library takes no pause from the spec (its fields
			// DisallowDataDownload and DisallowDataUpload are not read):
			// the torrent is stopped here, before any piece is asked for.
			t.DisallowDataDownload()
			t.DisallowDataUpload()
		}
		if err == nil && queued {
			t.DisallowDataDownload()
			t.SetMaxEstablishedConns(0)
		}
		if err == nil && toJudge {
			// Nothing goes out before its files on the disk are judged
			// (judging, wantUp): the library would seed the pieces it keeps
			// complete from an earlier run (message 075, finding 2).
			t.DisallowDataUpload()
		}
		if err == nil && (opts[i].invalid || opts[i].diskHeld) {
			// Held: nothing until a start finds the disk. Refused in an earlier run (its row marked): stopped as whenInfo
			// stops it, no data and no peer, so its metadata are not asked
			// for again (D3).
			t.DisallowDataDownload()
			t.DisallowDataUpload()
			t.SetMaxEstablishedConns(0)
		}
		queued = queued && err == nil
		// With its metadata (a .torrent), whether its files were there is
		// known before the torrent is shown: no piece is asked for yet
		// (whenInfo asks), so they are not ours.
		before := err == nil && infoOf(t) != nil && e.anyFileOnDisk(t)
		if err != nil && !opts[i].kept {
			e.forget(s.hashes.Primary(), nil, 0, 0)
		}
		if err != nil {
			e.guard.forget(s.hashes)
		}
		judging := err == nil && toJudge
		e.mu.Lock()
		if err != nil {
			e.entries = slices.DeleteFunc(e.entries, func(x *entry) bool { return x == reserved[i] })
			switch {
			case errors.Is(err, download.ErrUnsafePaths):
				// Refused by the storage's check (guardedStore).
				errs = append(errs, fmt.Errorf("add torrent %s: %w: %w", s.hashes.Primary(), err, download.ErrRejected))
			case errors.Is(err, download.ErrFilesTaken):
				// In the place of another torrent (guardedStore): a send
				// that failed, not a refusal of the torrent.
				errs = append(errs, fmt.Errorf("add torrent %s: %w", s.hashes.Primary(), err))
			default:
				errs = append(errs, fmt.Errorf("add torrent %s: %v: %w", s.hashes.Primary(), err, download.ErrRejected))
			}
		} else {
			reserved[i].t, reserved[i].dataBefore = t, before
			reserved[i].queued, reserved[i].queueHeld = queued, queued
			reserved[i].judging = judging
			// With the condition of the launch below: an invalid torrent has
			// no whenInfo to turn it off (message 068).
			reserved[i].inWhenInfo = !opts[i].invalid && !opts[i].diskHeld
		}
		e.mu.Unlock()
		if err == nil && !opts[i].invalid && !opts[i].diskHeld {
			e.wg.Add(1)
			go e.whenInfo(reserved[i], s.data == nil)
		}
	}
	e.applyBudget()
	e.wakeTrackers()
	return errors.Join(errs...)
}

// specContent is where the files of a spec go, DOWNLOAD_DIR/name; "" for a
// magnet without its metadata.
func specContent(root string, s spec) string {
	if info := specInfo(s); info != nil {
		return filepath.Join(root, info.BestName())
	}
	return ""
}

// beingRemoved reports whether a removal is deleting files in the same
// place as content. Under mu.
func (e *Engine) beingRemoved(content string) bool {
	return slices.ContainsFunc(e.removing, func(r string) bool { return samePlace(r, content) })
}

// newRow is the row of a torrent added now.
func (e *Engine) newRow(s spec, o addOpts) store.EngineTorrent {
	var content string
	if info := specInfo(s); info != nil {
		content = filepath.Join(e.cfg.DownloadDir, info.BestName())
	}
	return store.EngineTorrent{Hash: s.hashes.Primary(), V1: s.hashes.V1, V2: s.hashes.V2, Role: string(o.role), Metainfo: s.data,
		Magnet: s.magnet, ContentPath: content, Trackers: o.trackers, AddedAt: o.added, Paused: o.paused}
}

// applyBudget puts torrents in and out of the queue (requeue), gives back
// the data held by the queue to the torrents with nothing else stopping
// them, and sets the cap of peers of every torrent (connsBudget): seeds
// (complete, retiring ones too) and downloads (not complete) their share, 0
// for a torrent queued or with its seeding done at the maximum ratio
// (nothing goes out: peers would only take memory). A torrent paused or
// with a file missing keeps its cap. Called when a torrent comes in, goes,
// is stopped or let go, completes, stops or starts seeding again, or the
// queue changes; the library drops the worst connections over a lowered
// cap. Its calls take the library's lock: never under mu, one at a time.
func (e *Engine) applyBudget() {
	e.budgetMu.Lock()
	defer e.budgetMu.Unlock()
	now := e.now()
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	moves := e.requeue(now)
	e.tellQueue(now, moves)
	var seeds, downloads, none []*torrent.Torrent
	var giveBack []*entry
	for _, en := range e.entries {
		if en.t == nil {
			continue
		}
		if en.queueHeld && !en.queued && !en.paused && en.missing == "" && !en.verifying && !en.invalid && !en.conflict {
			en.queueHeld = false
			if e.braked {
				en.brakeHeld = true // the brake gives it back when it lets go
			} else {
				giveBack = append(giveBack, en)
			}
		}
		switch {
		case en.paused || en.missing != "":
		case en.queued || en.invalid || en.conflict || en.diskHeld || (en.full && en.seedStopped):
			none = append(none, en.t)
		case en.full:
			seeds = append(seeds, en.t)
		default:
			downloads = append(downloads, en.t)
		}
	}
	seedCap, downloadCap := connsBudget(e.cfg.perTorrentConns(), e.cfg.seedConns(), e.cfg.MaxConns, len(seeds), len(downloads))
	e.mu.Unlock()
	for _, en := range moves.in {
		e.syncDataLocked(en, "queue in")
	}
	for _, t := range none {
		t.SetMaxEstablishedConns(0)
	}
	for _, t := range seeds {
		t.SetMaxEstablishedConns(seedCap)
	}
	for _, t := range downloads {
		t.SetMaxEstablishedConns(downloadCap)
	}
	for _, en := range moves.out {
		if len(en.direct) > 0 {
			en.t.AddPeers(directPeers(en.direct))
		}
	}
	for _, en := range giveBack {
		e.syncDataLocked(en, "queue out")
	}
}

// whenInfo waits for the metadata of a torrent, judges the files on the disk
// (checkForeign), marks it judged in the database with its .torrent (keep:
// it was added from a magnet; own) and only then asks for every piece.
// A torrent paused asks for them too: the pause stops the data (Disallow),
// and Resume needs nothing more than to let them through.
func (e *Engine) whenInfo(en *entry, keep bool) {
	defer e.wg.Done()
	// Every way out ends whenInfo and the judgement (judging) together:
	// refused, in conflict, closed, stopped, its check failed; a judgement
	// done ends it before own.
	defer e.endWhenInfo(en)
	t := en.t
	// A magnet whose metadata the storage refused (guardedStore: files
	// outside its folder, two files at the same place, or a file of length
	// 0 that another torrent has;
	// a .torrent is refused at the add): in error, no piece asked for, no
	// data in or out, no peer, and its metadata not kept; it stays until it
	// is removed, never with its files (remove). The library never shows
	// its metadata, so the refusal is waited for next to them.
	invalid := func(err error) {
		e.mu.Lock()
		en.invalid = true
		e.mu.Unlock()
		e.syncData(en, "invalid")
		t.SetMaxEstablishedConns(0) // the library would ask its peers for the metadata again
		// Kept for the next start (D3) when the refusal depends on the
		// torrent alone (files outside its folder, two files at the same
		// place): without the mark the magnet would ask for its metadata
		// again and hold a place in the queue until they came. A file of
		// length 0 that another torrent has (errEmptyFileInUse) depends on
		// the disk: not kept, the next start judges the metadata again,
		// as before c (D8; review of c, message 044, finding 4a). A row
		// removed meanwhile is no matter; another failure is told, and the
		// next start learns it again from the metadata. The window between
		// en.invalid and the UPDATE (finding 4b) can mark only a refusal
		// that would come again.
		if !errors.Is(err, errEmptyFileInUse) {
			if merr := e.cfg.DB.MarkEngineTorrentInvalid(context.Background(), en.hash()); merr != nil && !errors.Is(merr, store.ErrNotFound) {
				e.log().Warn("embedded: keeping a refused torrent as invalid in the database", "hash", en.hash(), "err", merr)
			}
		}
		msg := "embedded: torrent refused: its files would go outside its folder"
		switch {
		case errors.Is(err, errEmptyFileInUse):
			msg = "embedded: torrent refused: a file of length 0 of it has another torrent's data"
		case errors.Is(err, errPathsConflict):
			msg = "embedded: torrent refused: two of its files would be at the same place"
		}
		e.log().Warn(msg, "hash", en.hash(), "err", err)
		e.applyBudget()
	}
	// A torrent whose files would land on another torrent's, or on files of
	// the disk not its own (ErrFilesTaken: also a refusal of the library's
	// storage, guardedStore.OpenTorrent): stopped as an invalid one, its
	// place left to others, and the monitor tells a send that failed.
	conflict := func(err error) {
		e.mu.Lock()
		en.conflict = true
		hs := en.hashes
		e.mu.Unlock()
		e.syncData(en, "conflict")
		t.SetMaxEstablishedConns(0)
		e.guard.unclaim(hs)
		e.log().Warn("embedded: torrent stopped: its files would land on another torrent's", "hash", en.hash(), "err", err)
		e.applyBudget()
	}
	for got := false; !got; {
		e.mu.Lock()
		hs := en.hashes
		e.mu.Unlock()
		refused, changed := e.guard.refusal(hs)
		if errors.Is(refused, download.ErrFilesTaken) {
			conflict(refused)
			return
		}
		if refused != nil {
			invalid(refused)
			return
		}
		select {
		case <-t.GotInfo():
			got = true
		case <-changed:
		case <-t.Closed():
			return
		case <-e.stop:
			return
		}
	}
	// The check of the storage again, on the metadata as the library has
	// them: a second guard, never the first.
	if err := validPaths(infoOf(t)); err != nil {
		invalid(err)
		return
	}
	// Its place is known now. A removal deleting files there (a magnet
	// whose metadata came while another torrent with the same name goes
	// with its files): no piece is asked for until it is over.
	content := filepath.Join(e.cfg.DownloadDir, infoOf(t).BestName())
	for {
		e.mu.Lock()
		en.content = content
		busy := e.beingRemoved(content)
		e.mu.Unlock()
		if !busy {
			break
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-t.Closed():
			return
		case <-e.stop:
			return
		}
	}
	// Before any piece is asked for: files on the disk that no torrent
	// claims are judged by their contents (checkForeign).
	if err := e.checkForeign(en, t, infoOf(t)); err != nil {
		switch {
		case errors.Is(err, errStopped):
		case errors.Is(err, errCheckFailed):
			e.checkFailedNow(en, keep, err)
		default:
			conflict(err)
		}
		return
	}
	// Judged: no longer shown as checking for that (own may try again for
	// long when the database does not answer).
	e.judged(en)
	// Were its files on the disk already? Then its first check is a check
	// of data (settling), not of nothing. (A .torrent was looked at in
	// addSpecs already.)
	before := e.anyFileOnDisk(t)
	e.mu.Lock()
	en.infoAt = e.now()
	en.dataBefore = en.dataBefore || before
	e.mu.Unlock()
	var meta []byte
	if keep {
		var b bytes.Buffer
		mi := t.Metainfo()
		if err := mi.Write(&b); err != nil {
			e.log().Warn("embedded: the metadata of a magnet cannot be written: no piece asked for", "hash", en.hash(), "err", err)
			return
		}
		meta = b.Bytes()
	}
	if !e.own(en, t, meta) {
		return
	}
	e.tellAdded(en, t)
	if keep {
		e.save() // its v2 hash at once; a failure is told, and the next save tries again
	}
	t.DownloadAll()
}

// tellAdded says in the log, once, a torrent added in this run with its
// metadata: the size of its pieces sets the pace of its checks (message
// 356). Not for the torrents brought back at a start, nor at a check again.
func (e *Engine) tellAdded(en *entry, t *torrent.Torrent) {
	e.mu.Lock()
	fresh := en.fresh
	en.fresh = false
	e.mu.Unlock()
	info := infoOf(t)
	if !fresh || info == nil {
		return
	}
	files := len(info.UpvertedFiles())
	e.log().Info("embedded: torrent added", "hash", en.hash(), "name", t.Name(), "size", info.TotalLength(),
		"pieces", info.NumPieces(), "piece_size", pieceSizeText(info.PieceLength), "files", files)
}

// pieceSizeText is the size of a piece in words: "256 KiB", "4 MiB" (bytes
// for a size that is not a whole number of KiB).
func pieceSizeText(n int64) string {
	switch {
	case n > 0 && n%(1<<20) == 0:
		return strconv.FormatInt(n>>20, 10) + " MiB"
	case n > 0 && n%(1<<10) == 0:
		return strconv.FormatInt(n>>10, 10) + " KiB"
	}
	return strconv.FormatInt(n, 10) + " B"
}

// checkFailedNow stops a torrent whose judgement left pieces of unknown
// completion (errCheckFailed): in error, no data in or out, not marked
// judged, no piece asked for; Recheck judges it again with keep.
func (e *Engine) checkFailedNow(en *entry, keep bool, err error) {
	e.mu.Lock()
	en.checkFailed, en.judgeKeep = true, keep
	e.mu.Unlock()
	e.syncData(en, "check failed")
	e.log().Warn("embedded: pieces of unknown completion after the judgement; the torrent is stopped until Recheck", "hash", en.hash(), "err", err)
	e.applyBudget()
}

// endWhenInfo ends a whenInfo: inWhenInfo and judging off under one lock
// (review of (A) and (B), message 075, finding 1). Turned off one after the
// other, a Recheck in between of a torrent whose check failed would start
// a judgement again (verify: inWhenInfo off) whose judging the old whenInfo
// then turned off: shown as downloading, removed with its files, before
// its judgement.
// Its data go out again (judging, wantUp), unless something else holds
// them. A Recheck or Redownload asked meanwhile (recheckAfter) is taken
// under the same lock and starts then (D46), after the lock, in the
// goroutine of whenInfo: verify sees closed and adds to wg under one lock,
// so a Close either refuses it or waits for it.
func (e *Engine) endWhenInfo(en *entry) {
	testHookWhenInfoEnd()
	e.mu.Lock()
	again, fetch := en.recheckAfter, en.recheckFetch
	en.recheckAfter, en.recheckFetch = false, false
	en.inWhenInfo, en.judging = false, false
	e.mu.Unlock()
	e.syncData(en, "judged")
	if again {
		e.recheckAsked(en, fetch)
	}
}

// recheckAsked starts the check asked during the judgement of a torrent
// (endWhenInfo): verify decides, with all its checks of now (closed,
// removed, invalid, in conflict, check failed: judged again). A Redownload
// fetches only if a file is missing now: else DownloadAll asks for every
// piece already, and it is a check again. What verify refuses is told,
// never a WARN: the caller had its nil.
func (e *Engine) recheckAsked(en *entry, fetch bool) {
	e.mu.Lock()
	fetch = fetch && en.missing != ""
	e.mu.Unlock()
	op := "check torrent again"
	if fetch {
		op = "download torrent again"
	}
	if err := e.verify(op, en.hash(), fetch); err != nil {
		e.log().Info("embedded: check again asked during the judgement: not done", "hash", en.hash(), "err", err)
		return
	}
	e.log().Info("embedded: check again asked during the judgement: started", "hash", en.hash(), "fetch", fetch)
}

// testHookWhenInfoEnd runs at the end of whenInfo, before endWhenInfo takes
// the lock: a test calls Recheck there.
var testHookWhenInfoEnd = func() {}

// judged ends the judgement of a torrent's files on the disk (judging):
// its data may go out (wantUp).
func (e *Engine) judged(en *entry) {
	e.mu.Lock()
	en.judging = false
	e.mu.Unlock()
	e.syncData(en, "judged")
}

// ownRetry is the first wait before a mark of a torrent judged (own) is
// tried again; it doubles up to ownRetryMax.
var ownRetry, ownRetryMax = time.Second, 30 * time.Second

// own marks a torrent judged in the database (OwnEngineTorrent), with its
// .torrent for a magnet (meta) and the place of its files, before any piece is asked for: only a
// torrent marked is trusted at a start, so one that wrote a piece is always
// marked. Without mu (a write to the database). A failure is tried again
// until it goes: no piece is asked for meanwhile. false when the torrent or
// the engine closed, or its row went (removed): nothing to ask for.
func (e *Engine) own(en *entry, t *torrent.Torrent, meta []byte) bool {
	wait := ownRetry
	var content string
	if info := infoOf(t); info != nil {
		content = filepath.Join(e.cfg.DownloadDir, info.BestName())
	}
	for {
		err := e.cfg.DB.OwnEngineTorrent(context.Background(), en.hash(), meta, content, e.now())
		if err == nil {
			return true
		}
		if errors.Is(err, store.ErrNotFound) {
			return false
		}
		e.log().Warn("embedded: the torrent judged cannot be marked in the database: no piece asked for, tried again", "hash", en.hash(), "in", wait, "err", err)
		select {
		case <-time.After(wait):
		case <-t.Closed():
			return false
		case <-e.stop:
			return false
		}
		wait = min(2*wait, ownRetryMax)
	}
}

func hasAny(a, b indexer.Hashes) bool {
	tor := download.Torrent{Hash: a.Primary(), InfoHashV1: a.V1, InfoHashV2: a.V2}
	return tor.Has(b.All()...)
}

// urlSpec reads a magnet link, or fetches the .torrent of an http(s) URL.
func (e *Engine) urlSpec(ctx context.Context, u string) (spec, error) {
	if strings.HasPrefix(strings.ToLower(u), "magnet:") {
		ts, err := torrent.TorrentSpecFromMagnetUri(u)
		if err != nil {
			return spec{}, fmt.Errorf("add torrent: magnet: %v: %w", err, download.ErrRejected)
		}
		h, err := indexer.MagnetHashes(u)
		if err != nil {
			return spec{}, fmt.Errorf("add torrent: magnet: %v: %w", err, download.ErrRejected)
		}
		s := spec{ts: ts, hashes: h, magnet: u}
		if err := supported(s); err != nil {
			return spec{}, fmt.Errorf("add torrent: magnet: %w", err)
		}
		return s, nil
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return spec{}, fmt.Errorf("add torrent: not a magnet or http(s) url")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return spec{}, fmt.Errorf("add torrent: %w", err)
	}
	resp, err := e.http.Do(req)
	if err != nil {
		return spec{}, fmt.Errorf("add torrent: fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return spec{}, fmt.Errorf("add torrent: fetch: status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTorrentFile+1))
	if err != nil {
		return spec{}, fmt.Errorf("add torrent: fetch: %w", err)
	}
	if len(data) > maxTorrentFile {
		return spec{}, fmt.Errorf("add torrent: .torrent over %d bytes", maxTorrentFile)
	}
	return fileSpec(data)
}

// fileSpec reads a .torrent.
func fileSpec(data []byte) (spec, error) {
	h, err := indexer.TorrentHashes(data)
	if err != nil {
		return spec{}, fmt.Errorf("%v: %w", err, download.ErrRejected)
	}
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return spec{}, fmt.Errorf("%v: %w", err, download.ErrRejected)
	}
	ts, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return spec{}, fmt.Errorf("%v: %w", err, download.ErrRejected)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return spec{}, fmt.Errorf("%v: %w", err, download.ErrRejected)
	}
	if err := validPaths(&info); err != nil {
		return spec{}, fmt.Errorf("%w: %w", err, download.ErrRejected)
	}
	s := spec{ts: ts, hashes: h, data: data}
	if err := supported(s); err != nil {
		return spec{}, err
	}
	return s, nil
}

// supported refuses a torrent of BitTorrent v2 only (a magnet with no btih,
// a .torrent with no v1 pieces): the library has no v1 hash for it and
// would panic on its add (AddTorrentOpt wants one). Refused before its row
// is kept, so that it never comes back at a start.
func supported(s spec) error {
	if s.ts.InfoHash.IsZero() {
		return fmt.Errorf("BitTorrent v2 only, the engine takes a torrent with a v1 hash: %w: %w", download.ErrUnsupported, download.ErrRejected)
	}
	return nil
}

// snapshot returns the entries, under the lock; nil and the error when down.
func (e *Engine) snapshot(op string) ([]*entry, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.unreachable(op); err != nil {
		return nil, err
	}
	var out []*entry
	for _, en := range e.entries {
		if en.t != nil {
			out = append(out, en)
		}
	}
	return out, nil
}

// find returns the managed entry with the hash.
func (e *Engine) find(op, hash string) (*entry, error) {
	if !download.ValidHash(hash) {
		return nil, fmt.Errorf("%s: invalid info hash %q", op, hash)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.unreachable(op); err != nil {
		return nil, err
	}
	for _, en := range e.entries {
		tor := download.Torrent{Hash: en.hash(), InfoHashV1: en.hashes.V1, InfoHashV2: en.hashes.V2}
		if en.t != nil && tor.Has(hash) {
			if en.role != Managed {
				return nil, fmt.Errorf("%s %s: %w", op, hash, download.ErrNotOurs)
			}
			return en, nil
		}
	}
	return nil, fmt.Errorf("%s %s: %w", op, hash, download.ErrNoTorrent)
}

// infoOf returns the metadata of a torrent once the library is done setting
// them up, nil before. Info() alone is not enough: it is set before the rest
// (the length, the files), which other methods read without the library's
// lock; the close of GotInfo comes after, and orders those reads.
func infoOf(t *torrent.Torrent) *metainfo.Info {
	select {
	case <-t.GotInfo():
		return t.Info()
	default:
		return nil
	}
}

// singleV2 reports whether a torrent with v2 metadata (v2 or hybrid) is of
// one file named as the torrent. The library reads the files of such a
// torrent from the file tree and would keep it as name/name, a folder;
// qBittorrent (libtorrent) keeps it as name, like a v1 torrent of one file,
// and so does the engine: in its storage (storagePath) and in every path it
// gives (filePath).
func singleV2(info *metainfo.Info) bool {
	if !info.HasV2() || info.FileTree.NumEntries() != 1 {
		return false
	}
	sub, ok := info.FileTree.Dir[info.Name]
	return ok && !sub.IsDir()
}

// probeAllowsMmap lets the probes of the spike (tag spikeprobe, in a file of
// the tests: testmain_probe_test.go) open the file storage with mmap when
// TORRENT_STORAGE_DEFAULT_FILE_IO=mmap asks for it, to compare it with
// classic. Never true in the binary.
var probeAllowsMmap = false

// probeMmap reports whether the file storage is opened with mmap: only for
// a probe that asks for it (probeAllowsMmap).
func probeMmap() bool {
	return probeAllowsMmap && os.Getenv("TORRENT_STORAGE_DEFAULT_FILE_IO") == "mmap"
}

// storagePath is the FilePathMaker of the file storage: the library's
// default (the name of the torrent, then the path of the file), except for
// a single v2 file (singleV2), kept as name.
func storagePath(o storage.FilePathMakerOpts) string {
	if singleV2(o.Info) {
		return o.Info.BestName()
	}
	var parts []string
	if o.Info.BestName() != metainfo.NoName {
		parts = append(parts, o.Info.BestName())
	}
	return filepath.Join(append(parts, o.File.BestPath()...)...)
}

// filePath is where a file of the torrent is under DOWNLOAD_DIR, with
// slashes: the library's path, except for a single v2 file (singleV2).
func filePath(info *metainfo.Info, f *torrent.File) string {
	if singleV2(info) {
		return info.BestName()
	}
	return f.Path()
}

// findAny returns the entry with the hash, whatever its role.
func (e *Engine) findAny(hash string) (*entry, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, en := range e.entries {
		tor := download.Torrent{Hash: en.hash(), InfoHashV1: en.hashes.V1, InfoHashV2: en.hashes.V2}
		if en.t != nil && tor.Has(hash) {
			return en, nil
		}
	}
	return nil, fmt.Errorf("torrent %s: %w", hash, download.ErrNoTorrent)
}

// List returns the torrents of the app. It waits for the reading until ctx
// ends (reads.go). Every caller gets its own copy of the slice: the callers
// joined to one reading may sort or change what they get.
func (e *Engine) List(ctx context.Context) ([]download.Torrent, error) {
	const op = "list torrents"
	out, err := shared(ctx, e, op, "list", func() ([]download.Torrent, error) {
		entries, err := e.snapshot(op)
		if err != nil {
			return nil, err
		}
		var out []download.Torrent
		for _, en := range entries {
			if en.role == Managed {
				out = append(out, e.torrentOf(en))
			}
		}
		return out, nil
	})
	return slices.Clone(out), err
}

// Get returns a torrent of the app. It waits for the reading until ctx ends
// (reads.go).
func (e *Engine) Get(ctx context.Context, hash string) (download.Torrent, error) {
	const op = "get torrent"
	return shared(ctx, e, op, "get "+hash, func() (download.Torrent, error) {
		en, err := e.find(op, hash)
		if err != nil {
			return download.Torrent{}, err
		}
		return e.torrentOf(en), nil
	})
}

// torrentOf reads a torrent from the library. Not under mu.
func (e *Engine) torrentOf(en *entry) download.Torrent {
	t := en.t
	e.mu.Lock()
	hashes, paused, added, dataBefore, verifying, queued, braked, invalid := en.hashes, en.paused, en.added, en.dataBefore, en.verifying, en.queued, en.brakeHeld, en.invalid
	brakeReason := e.brakeReason
	conflict, judging, checkFailed, diskHeld := en.conflict, en.judging, en.checkFailed, en.diskHeld
	startCheck := en.startCheck
	activity, speed, upSpeed, avail := en.activity, en.speed, en.upSpeed, en.avail
	role, upBase, downBase := en.role, en.uploadedBase, en.downloadedBase
	completeAt := en.complete
	e.mu.Unlock()
	stats := t.Stats()
	out := download.Torrent{
		Hash:         hashes.Primary(),
		InfoHashV1:   hashes.V1,
		InfoHashV2:   hashes.V2,
		Name:         t.Name(),
		SavePath:     e.cfg.DownloadDir,
		LastActivity: activity.Unix(),
		Availability: avail,
		Role:         role,
		UpSpeed:      upSpeed,
		NumPeers:     stats.ActivePeers,
		Uploaded:     upBase + stats.BytesWrittenData.Int64(),
		Downloaded:   downBase + stats.BytesReadUsefulData.Int64(),
		AddedAt:      added,
		CompletedAt:  completeAt,
	}
	info := infoOf(t)
	if info == nil {
		switch {
		case invalid:
			// Its metadata refused by the storage (guardedStore): the
			// library never shows them.
			out.State, out.Detail, out.Invalid = download.StateError, "invalid torrent", true
		case conflict:
			out.State, out.Detail, out.Conflict = download.StateError, "files of another torrent", true
		case diskHeld:
			out.State, out.Detail = download.StateError, "disk missing"
		case paused:
			out.State, out.Detail = download.StatePaused, "paused"
		case queued:
			out.State, out.Detail = download.StateQueued, "queued"
		default:
			out.State, out.Detail = download.StateMeta, "metadata"
		}
		stillSpeed(&out)
		return out
	}
	if hashes.V2 == "" && info.HasV2() {
		// A v1 magnet of a hybrid: the v2 hash is known with the metadata.
		mi := t.Metainfo()
		v2 := infohash_v2.HashBytes(mi.InfoBytes)
		hashes.V2 = hex.EncodeToString(v2[:])
		out.InfoHashV2 = hashes.V2
		e.mu.Lock()
		en.hashes.V2 = hashes.V2
		e.mu.Unlock()
	}
	out.Size = t.Length()
	out.Ratio = seedRatio(out.Uploaded, out.Downloaded, out.Size)
	// One reading of the piece states for the progress and the checks: two
	// could see a piece checked between them (the progress without it, no
	// check left).
	runs := t.PieceStateRuns()
	ranges := rangesOf(runs, info)
	done := verifiedBytes(ranges, 0, out.Size)
	if out.Size > 0 {
		out.Progress = float64(done) / float64(out.Size)
	} else {
		out.Progress = 1
	}
	out.ContentPath = filepath.Join(e.cfg.DownloadDir, info.BestName())
	out.NumSeeds = stats.ConnectedSeeders
	out.DLSpeed = speed
	if speed > 0 {
		out.ETA = (out.Size - done) / speed
	}
	checking, rechecking := pieceChecks(runs, dataBefore)
	onDisk := done > 0
	if (checking || judging) && !onDisk {
		onDisk = e.anyFileOnDisk(t)
	}
	writeFault := e.checkWrites(en)
	in := stateInput{
		invalid: invalid, conflict: conflict, checkFailed: checkFailed, diskHeld: diskHeld,
		missing: e.checkFiles(en, ranges) != "" && !startCheck, writeFault: writeFault,
		paused: paused, verifying: verifying || startCheck, judging: judging, queued: queued, braked: braked, brakeReason: brakeReason, seedDone: e.seedOver(en, done == out.Size, stats, out.Size),
		checking: checking, rechecking: rechecking, onDisk: onDisk, done: done, size: out.Size,
		sinceActivity: e.now().Sub(activity), sinceAdded: e.now().Sub(added),
	}
	out.State, out.Detail = decideState(in)
	out.Invalid, out.Conflict, out.Checking = invalid, conflict, in.settlingCheck()
	stillSpeed(&out)
	return out
}

// stillSpeed shows no speed for a torrent that moves no data on purpose:
// paused (seeding done too), queued or in error. The speeds are over the
// last speedWindow, and a torrent just stopped would show its last seconds
// as moving.
func stillSpeed(out *download.Torrent) {
	switch out.State {
	case download.StatePaused, download.StateQueued, download.StateError:
		out.DLSpeed, out.UpSpeed, out.ETA = 0, 0, 0
	}
}

// filesCheckEvery is how long the engine trusts what it saw of the files of
// a torrent on the disk: a stat of each file at most this often, from the
// round of the flusher (checkAllFiles) and from List and Get. Atomic: a
// test changes it while the flusher reads it.
var filesCheckEvery atomic.Int64

func init() { filesCheckEvery.Store(int64(30 * time.Second)) }

// filesCheckAfter is filesCheckEvery as a duration.
func filesCheckAfter() time.Duration { return time.Duration(filesCheckEvery.Load()) }

// checkFiles returns the file of the torrent missing on the disk, "" when
// none, looking at the disk at most every filesCheckEvery. A torrent found
// with a file missing stops downloading and uploading: it is not fetched
// again on its own, and the file stays missing until Recheck finds its data
// back or Redownload fetches them. A torrent being checked again is not
// looked at: the check decides (verify). Not under mu.
func (e *Engine) checkFiles(en *entry, ranges [][2]int64) string {
	now := e.now()
	e.mu.Lock()
	missing, at, verifying := en.missing, en.filesAt, en.verifying
	e.mu.Unlock()
	if verifying || missing != "" || (!at.IsZero() && now.Sub(at) < filesCheckAfter()) {
		return missing
	}
	missing = missingFile(e.cfg.DownloadDir, infoOf(en.t), en.t.Files(), ranges)
	e.mu.Lock()
	en.filesAt = now
	first := missing != "" && en.missing == ""
	if first {
		en.missing = missing
		en.refetch = false // gone after it was asked again: not on purpose any more
	}
	e.mu.Unlock()
	if first {
		e.syncData(en, "missing file")
		e.log().Warn("embedded: a file of the torrent is missing on the disk; the torrent is stopped", "hash", en.hash(), "file", missing)
		e.applyBudget()
	}
	return missing
}

// markFailLimit is how many times in a row the storage may fail to keep
// the same piece hashed right (a flush that fails) before the torrent is
// stopped: each failure fetches the piece again, without end.
const markFailLimit = 3

// checkWrites stops a torrent whose storage keeps failing to keep the same
// piece (the library counts it for each piece: MarkCompleteFailures), as a
// missing file stops it: no data in or out, in error, until Recheck or
// Redownload gives it another try. It reports whether the torrent is
// stopped for that. Not under mu.
func (e *Engine) checkWrites(en *entry) bool {
	e.mu.Lock()
	missing, fault, verifying := en.missing, en.writeFault, en.verifying
	e.mu.Unlock()
	if missing != "" || verifying {
		return fault
	}
	piece, n := en.t.MarkCompleteFailures()
	if n < markFailLimit {
		return false
	}
	file := pieceFile(infoOf(en.t), en.t.Files(), piece)
	e.mu.Lock()
	first := en.missing == "" && !en.verifying
	if first {
		en.missing, en.writeFault = file, true
	}
	e.mu.Unlock()
	if !first {
		return false
	}
	e.syncData(en, "write fault")
	e.log().Warn("embedded: the disk keeps failing to keep a piece of the torrent; the torrent is stopped", "hash", en.hash(),
		"piece", piece, "file", file, "failures", n)
	e.applyBudget()
	return true
}

// pieceFile is the path of the first file with bytes in the piece, the
// name of the torrent when none is found.
func pieceFile(info *metainfo.Info, files []*torrent.File, piece int) string {
	if info == nil {
		return ""
	}
	begin := int64(piece) * info.PieceLength
	for _, f := range files {
		if f.Length() > 0 && f.Offset()+f.Length() > begin {
			return filePath(info, f)
		}
	}
	return info.BestName()
}

// missingFile returns the path of the first file not on the disk as its
// checked pieces need it, "" when none. A file must reach the end of the
// last checked byte in it: all its length when it is complete, and nothing
// when no piece of it is checked yet (the file storage writes a file only
// when a piece of it comes, and may leave it short until its last piece).
// Empty files and padding files are left out.
func missingFile(root string, info *metainfo.Info, files []*torrent.File, ranges [][2]int64) string {
	for _, f := range files {
		off, length := f.Offset(), f.Length()
		if length == 0 || strings.Contains(f.FileInfo().Attr, "p") {
			continue
		}
		var need int64
		for _, r := range ranges {
			if lo, hi := max(r[0], off), min(r[1], off+length); hi > lo {
				need = max(need, hi-off)
			}
		}
		if need == 0 {
			continue
		}
		p := filePath(info, f)
		st, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil || !st.Mode().IsRegular() || st.Size() < need || (need == length && st.Size() != length) {
			return p
		}
	}
	return ""
}

// verifiedRanges returns the byte ranges of the torrent covered by checked
// pieces. The library's BytesCompleted counts the chunks written to pieces
// not checked yet too: the progress of the engine counts checked pieces
// only, so 100% means every piece checked. It reads the library's piece
// state, which counts a piece once MarkComplete returned. MarkComplete
// flushes a file (fsync with the classic storage) when the piece completes
// it, before recording the piece (the patch flush-completed-file): every
// file complete, and so 100%, counts only after the flush of that file, and
// the import never reads data still to be written. It does not hold for the
// pieces in between: one counts before its data are surely on the disk
// (they reach it with the kernel's writeback and the flushes in the
// background, flush.go); after a crash, the check after a stop that was not
// clean finds the ones lost. The progress is never read from our
// completion, which has a piece complete before MarkComplete returns
// (TestProgressAfterTheFlush).
func verifiedRanges(t *torrent.Torrent, info *metainfo.Info) [][2]int64 {
	return rangesOf(t.PieceStateRuns(), info)
}

// rangesOf is verifiedRanges from a reading of the piece states, for a
// caller that reads other things from the same reading.
func rangesOf(runs []torrent.PieceStateRun, info *metainfo.Info) [][2]int64 {
	var out [][2]int64
	total := info.TotalLength()
	var i int64
	for _, r := range runs {
		begin, end := i*info.PieceLength, min((i+int64(r.Length))*info.PieceLength, total)
		if r.Complete && end > begin {
			out = append(out, [2]int64{begin, end})
		}
		i += int64(r.Length)
	}
	return out
}

// verifiedBytes is how much of [begin, end) the ranges cover.
func verifiedBytes(ranges [][2]int64, begin, end int64) int64 {
	var n int64
	for _, r := range ranges {
		if lo, hi := max(r[0], begin), min(r[1], end); hi > lo {
			n += hi - lo
		}
	}
	return n
}

// availability is the distributed copies of the pieces still missing among
// the connected peers, as qBittorrent says it: the fewest copies of any of
// them, plus the share of them with more than that. Below 1 some missing
// piece is nowhere: a download stalled with it may never end.
func availability(t *torrent.Torrent, info *metainfo.Info, verified [][2]int64) float64 {
	n := info.NumPieces()
	var have []interface{ Contains(uint32) bool }
	for _, pc := range t.PeerConns() {
		have = append(have, pc.PeerPieces())
	}
	least, above, missing := -1, 0, 0
	counts := make([]int, 0, n)
	for i := range n {
		begin := int64(i) * info.PieceLength
		if verifiedBytes(verified, begin, begin+1) == 1 {
			continue // checked: not missing
		}
		c := 0
		for _, h := range have {
			if h.Contains(uint32(i)) {
				c++
			}
		}
		counts = append(counts, c)
		missing++
		if least < 0 || c < least {
			least = c
		}
	}
	if missing == 0 {
		return -1
	}
	for _, c := range counts {
		if c > least {
			above++
		}
	}
	return float64(least) + float64(above)/float64(missing)
}

// Seeding is what the seeding of a torrent of the app has done: the bytes
// sent and received in every run, and how long since it was first complete
// (zero when not complete yet).
type Seeding struct {
	Uploaded   int64
	Downloaded int64
	Size       int64
	For        time.Duration
}

// Ratio is the ratio of the torrent (seedRatio).
func (s Seeding) Ratio() float64 { return seedRatio(s.Uploaded, s.Downloaded, s.Size) }

// Seeding returns the seeding of a torrent of the app.
func (e *Engine) Seeding(_ context.Context, hash string) (Seeding, error) {
	en, err := e.find("torrent seeding", hash)
	if err != nil {
		return Seeding{}, err
	}
	stats := en.t.Stats()
	sent, got := stats.BytesWrittenData.Int64(), stats.BytesReadUsefulData.Int64()
	var size int64
	if infoOf(en.t) != nil {
		size = en.t.Length()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := Seeding{Uploaded: en.uploadedBase + sent, Downloaded: en.downloadedBase + got, Size: size}
	if !en.complete.IsZero() {
		out.For = e.now().Sub(en.complete)
	}
	return out, nil
}

// writeStatus writes, for a diagnosis, the tokens of the download limiter
// and the library's status of every torrent and peer (flags, requests).
func (e *Engine) writeStatus(w io.Writer) {
	e.mu.Lock()
	dl, cl := e.dl, e.cl
	e.mu.Unlock()
	if dl != nil {
		fmt.Fprintf(w, "download limiter: %.0f tokens, limit %.0f B/s, burst %d\n", dl.Tokens(), float64(dl.Limit()), dl.Burst())
	}
	if cl != nil {
		cl.WriteStatus(w)
	}
}

// Diagnosis is what the engine knows about the peers of a torrent, for the
// tests: read only.
type Diagnosis struct {
	Peers     []string // network and address of each connected peer
	BadPieces int64    // pieces that failed their check
	BannedIPs []string // of the whole client: the library bans an IP, for every torrent, after bad data
	FromPeers int64    // useful bytes received from peers
	// The connected peers by where the library found them: Tr a tracker,
	// Hg and Ha the DHT, X PEX, I incoming, M the magnet.
	Sources map[string]int
}

// DHTServer is what a DHT server of the engine knows.
type DHTServer struct {
	GoodNodes int
}

// DHT returns the engine's DHT servers; none with the DHT off.
func (e *Engine) DHT() []DHTServer {
	var out []DHTServer
	for _, s := range e.cl.DhtServers() {
		w, ok := s.(torrent.AnacrolixDhtServerWrapper)
		if !ok {
			continue
		}
		st := w.Server.Stats()
		out = append(out, DHTServer{GoodNodes: st.GoodNodes})
	}
	return out
}

// Diagnose returns the Diagnosis of a torrent of the app.
func (e *Engine) Diagnose(_ context.Context, hash string) (Diagnosis, error) {
	en, err := e.find("torrent diagnosis", hash)
	if err != nil {
		return Diagnosis{}, err
	}
	d := Diagnosis{Sources: map[string]int{}}
	for _, pc := range en.t.PeerConns() {
		d.Peers = append(d.Peers, pc.Network+" "+pc.RemoteAddr.String())
		d.Sources[string(pc.Discovery)]++
	}
	stats := en.t.Stats()
	d.BadPieces = stats.PiecesDirtiedBad.Int64()
	d.FromPeers = stats.PeerConns.BytesReadUsefulData.Int64()
	d.BannedIPs = e.cl.BadPeerIPs()
	return d, nil
}

// stateInput is what the state of a torrent with its metadata depends on.
type stateInput struct {
	invalid          bool // files outside its folder (validPaths): in error for good
	conflict         bool // its files would land on another torrent's: in error, a send that failed
	checkFailed      bool // its judgement left pieces of unknown completion (entry.checkFailed)
	diskHeld         bool // the disk of the downloads away since the start (entry.diskHeld)
	missing          bool // a file of the torrent missing on the disk (checkFiles)
	writeFault       bool // with missing: the disk keeps failing to keep a piece (checkWrites)
	paused, checking bool
	verifying        bool        // Recheck is checking every piece again
	judging          bool        // its files on the disk not judged yet (entry.judging)
	queued           bool        // waiting in the queue (queue.go)
	braked           bool        // its download held by the brake (brake.go)
	brakeReason      BrakeReason // why the brake is on; "": the disk
	seedDone         bool        // complete and at the maximum ratio (seedOver)
	rechecking       bool        // among the pieces checked, one whose completion is not known yet
	onDisk           bool        // some piece completed, or some file of the torrent on the disk
	done, size       int64
	sinceActivity    time.Duration
	sinceAdded       time.Duration
}

// decideState is the state of a torrent with its metadata. Settling is a
// check of data that were on the disk already (rechecking: the first check
// of a torrent added with its files there, the check again after a stop that
// was not clean), or any check at 100%: there it stops the import until the
// checks are over (see requests.settling). The pieces just downloaded and
// queued for their check are not settling: the torrent is downloading, and
// they are queued all the time. Checking with nothing on the disk is not
// settling either: the library queues the first check of the pieces even
// when no file is there, and there is nothing to wait for. done counts
// checked pieces only (verifiedRanges).
func decideState(in stateInput) (download.State, string) {
	switch {
	case in.invalid:
		return download.StateError, "invalid torrent"
	case in.conflict:
		return download.StateError, "files of another torrent"
	case in.checkFailed:
		return download.StateError, "check failed"
	case in.diskHeld:
		return download.StateError, "disk missing"
	case in.missing && in.writeFault:
		return download.StateError, "write failed"
	case in.missing:
		return download.StateError, "missing files"
	case in.paused:
		return download.StatePaused, "paused"
	case in.verifying, in.judging && in.onDisk:
		// Checked again, or its files on the disk not judged yet
		// (settlingCheck): first, before the queue.
		return download.StateSettling, "checking"
	case in.queued:
		// Waiting in the queue (TORRENT_MAX_ACTIVE): no data on purpose,
		// never a stall.
		return download.StateQueued, "queued"
	case in.seedDone && !in.checking:
		// Seeding over at the maximum ratio: stopped, though not by a
		// pause. Complete for the monitor (it imports at 100% whatever the
		// state).
		return download.StatePaused, "seeding done"
	case in.settlingCheck():
		return download.StateSettling, "checking"
	case in.done == in.size && !in.checking:
		return download.StateActive, "seeding"
	case in.braked:
		// Held by the brake until its cause is back under: no data on
		// purpose, never a stall. The disk unless another reason is known.
		return download.StateActive, brakeDetails[in.brakeReason]
	case in.sinceActivity < stallAfter || in.sinceAdded < stallAfter:
		return download.StateActive, "downloading"
	}
	return download.StateStalled, "stalled"
}

// pieceChecks reads the checks of the pieces in runs. checking: some piece
// is queued for its check, being checked, or being marked after its check
// (the last step before it counts as complete); rechecking: the torrent had
// data on the disk when its metadata came (dataBefore) and one of those
// pieces is one whose completion the library does not know yet (Ok false):
// the first check of data that were there (a torrent added with its files,
// the check again after a stop that was not clean), not of a piece just
// downloaded.
func pieceChecks(runs []torrent.PieceStateRun, dataBefore bool) (checking, rechecking bool) {
	for _, r := range runs {
		if r.Hashing || r.QueuedForHash || r.Checking || r.Marking {
			checking = true
			if dataBefore && !r.Ok {
				return true, true
			}
		}
	}
	return checking, false
}

// inCheck is download.Torrent.Checking of an entry, read now: under mu (the
// order mu, then the library, holds), for the guard of a removal. onDisk is
// anyFileOnDisk, read before mu: a disk that does not answer holds the
// removal, never the engine.
func (e *Engine) inCheck(en *entry, onDisk bool) bool {
	info := infoOf(en.t)
	if info == nil {
		return false
	}
	runs := en.t.PieceStateRuns()
	size := en.t.Length()
	done := verifiedBytes(rangesOf(runs, info), 0, size)
	checking, rechecking := pieceChecks(runs, en.dataBefore)
	return stateInput{verifying: en.verifying, judging: en.judging, checking: checking, rechecking: rechecking, onDisk: onDisk || done > 0, done: done, size: size}.settlingCheck()
}

// settlingCheck reports whether the torrent is in a check that says whether
// it is complete: checked again (verifying), its files on the disk not
// judged yet (judging, with data there: nothing on the disk is nothing to
// judge), the first check of data that were on the disk
// (rechecking), or any check at 100%. It is
// download.Torrent.Checking, whatever the state shown (a torrent paused or
// queued checks its pieces too), and the settling of decideState.
func (in stateInput) settlingCheck() bool {
	return in.verifying || (in.judging && in.onDisk) || (in.checking && in.onDisk && (in.rechecking || in.done == in.size))
}

// anyFileOnDisk reports whether some file of the torrent is on the disk.
func (e *Engine) anyFileOnDisk(t *torrent.Torrent) bool {
	info := infoOf(t)
	if info == nil {
		return false
	}
	for _, f := range t.Files() {
		if f.Length() == 0 {
			continue // the storage creates it when it opens the torrent
		}
		if h := e.cfg.hooks; h != nil {
			if stat := h.stat.Load(); stat != nil {
				(*stat)()
			}
		}
		if _, err := os.Stat(filepath.Join(e.cfg.DownloadDir, filepath.FromSlash(filePath(info, f)))); err == nil {
			return true
		}
	}
	return false
}

// Files returns the files of a torrent of the app; none before the
// metadata. Every file is wanted: the engine does not leave files out.
func (e *Engine) Files(_ context.Context, hash string) ([]download.File, error) {
	en, err := e.find("torrent files", hash)
	if err != nil {
		return nil, err
	}
	return e.filesOf(en), nil
}

// filesOf returns the files of a torrent, with the part of each checked.
// Not under mu.
func (e *Engine) filesOf(en *entry) []download.File {
	info := infoOf(en.t)
	if info == nil {
		return nil
	}
	var out []download.File
	ranges := verifiedRanges(en.t, info)
	for _, f := range en.t.Files() {
		p := 1.0
		if f.Length() > 0 {
			p = float64(verifiedBytes(ranges, f.Offset(), f.Offset()+f.Length())) / float64(f.Length())
		}
		out = append(out, download.File{Name: filePath(info, f), Size: f.Length(), Progress: p, Wanted: true})
	}
	return out
}

// Delete removes a torrent of the app, with its files when deleteFiles is
// true: the files of the torrent only, then the folders of the torrent left
// empty. It does not decide: download.FilesRemovable does.
func (e *Engine) Delete(_ context.Context, hash string, deleteFiles bool) error {
	en, err := e.find("delete torrent", hash)
	if err != nil {
		return err
	}
	testHookBeforeRemove()
	return e.remove(en, hash, deleteFiles, Managed, removeAny)
}

// DeleteIncomplete is Delete of a torrent of the app planned as not
// complete (it goes at once, whatever the ratio): if it is complete by now,
// nothing is done and the error is ErrBecameComplete, for the caller to
// decide again (requests: left to seed to the minimum, never removed by
// force). One being checked (download.Torrent.Checking: whether it is
// complete is not known yet) is not removed either: ErrChecking. Looked at
// under the lock of the engine, with the entry taken out, as the role and
// the files are.
func (e *Engine) DeleteIncomplete(_ context.Context, hash string, deleteFiles bool) error {
	en, err := e.find("delete torrent", hash)
	if err != nil {
		return err
	}
	testHookBeforeRemove()
	return e.remove(en, hash, deleteFiles, Managed, removeIncomplete)
}

// Remove removes a torrent whatever its role, with its files when
// deleteFiles is true, as Delete does.
func (e *Engine) Remove(ctx context.Context, hash string, deleteFiles bool) error {
	return e.RemoveAs(ctx, hash, "", deleteFiles, false)
}

// RemoveAs is Remove of a torrent with the role of the plan that decided it
// (the Download section, the orphans): if the role is another by now (a
// torrent added by hand linked to a request meanwhile), nothing is done
// and ErrRoleChanged says so. "" is any role. One being checked
// (download.Torrent.Checking) is not removed either: ErrChecking, since
// whether it is complete is not known yet. incomplete: planned as not
// complete; complete by now, it is not removed (ErrBecameComplete), as for
// the requests (removeDecided).
func (e *Engine) RemoveAs(_ context.Context, hash string, role Role, deleteFiles, incomplete bool) error {
	en, err := e.control("remove torrent", hash)
	if err != nil {
		return err
	}
	look := removeChecked
	if incomplete {
		look = removeIncomplete
	}
	testHookBeforeRemove()
	return e.remove(en, hash, deleteFiles, role, look)
}

// removeMode is what a removal looks at, besides the role and the files.
type removeMode int

const (
	// removeAny: a decision taken on a torrent complete, or by the engine
	// itself (a retiring torrent at its minimum): nothing more.
	removeAny removeMode = iota
	// removeChecked: not while it is checked (ErrChecking).
	removeChecked
	// removeIncomplete: planned as not complete: not while it is checked
	// (ErrChecking), and not once complete (ErrBecameComplete).
	removeIncomplete
)

// testHookBeforeRemove runs between the decision of a removal and the
// removal itself: a test puts there what happens meanwhile.
var testHookBeforeRemove = func() {}

// testHookDeletingFiles runs while a removal deletes its files.
var testHookDeletingFiles = func() {}

// remove is Delete and Remove once the entry is found. Under mu, with the
// entry taken out of the list, it checks the role expected (role; "" for
// any) and, when the files are to go, that no other torrent has files in
// the same place (a torrent added since the decision): then the torrent
// goes and its files stay, and the error is ErrFilesKept. It is a guard
// that only keeps, never the decision (requests.filesVerdict and the plans
// of the Download section decide). With look, it refuses one being checked
// (ErrChecking) and one planned as not complete that is complete by now
// (ErrBecameComplete): guards that only refuse. While its files are
// deleted, an add that would put files there is refused (ErrBusy) or waits
// (whenInfo).
func (e *Engine) remove(en *entry, hash string, deleteFiles bool, role Role, look removeMode) error {
	onDisk := look != removeAny && en.t != nil && e.anyFileOnDisk(en.t)
	notOwn := deleteFiles && en.t != nil && !e.wholeIfCopied(en)
	e.mu.Lock()
	i := slices.Index(e.entries, en)
	if i < 0 {
		e.mu.Unlock()
		return fmt.Errorf("delete torrent %s: %w", hash, download.ErrNoTorrent)
	}
	if role != "" && en.role != role {
		e.mu.Unlock()
		return fmt.Errorf("delete torrent %s: %s, not %s: %w", hash, en.role, role, download.ErrRoleChanged)
	}
	// Planned as not complete: complete by now, it is not removed. The
	// library is asked under mu (the order mu, then the library, holds:
	// no callback of the library takes mu), so that no piece checked
	// between the look and the removal is missed by more than this call.
	if look != removeAny && e.inCheck(en, onDisk) {
		// Whether it is complete is not known yet (a check again, the
		// first check after a stop that was not clean, paused or not): a
		// guard that only refuses, never a decision.
		e.mu.Unlock()
		return fmt.Errorf("delete torrent %s: %w", hash, download.ErrChecking)
	}
	// Only the pieces of now, never full (the last sample, up to a
	// second old): a torrent no longer complete (a check again that found
	// a piece damaged, its data fetched again) would be refused as complete
	// (found by the fourth review of 21 November, note 3). BytesMissing
	// counts the bytes written to pieces not checked yet as there: a
	// torrent written to the end is refused too, on the safe side. One whose
	// pieces are not known yet (the first check after a stop that was not
	// clean) is refused above, being checked.
	if look == removeIncomplete && infoOf(en.t) != nil && en.t.BytesMissing() == 0 {
		e.mu.Unlock()
		return fmt.Errorf("delete torrent %s: %w", hash, download.ErrBecameComplete)
	}
	if en.invalid || en.conflict {
		// Its files are not its own and are never deleted (below): the mark
		// of the row must say so, or a stop before the row goes would have
		// the next start delete them (finishRemoval, which does not know of
		// the conflict).
		deleteFiles = false
	}
	if notOwn {
		deleteFiles = false // what has those names here may be of others
	}
	var keptFor string
	content := en.content
	if deleteFiles && content != "" {
		for _, o := range e.entries {
			if o != en && o.content != "" && samePlace(o.content, content) {
				keptFor = o.hash()
				break
			}
		}
	}
	if keptFor != "" {
		deleteFiles = false
	}
	if deleteFiles && content != "" {
		e.removing = append(e.removing, content)
		defer func() {
			e.mu.Lock()
			if j := slices.Index(e.removing, content); j >= 0 {
				e.removing = slices.Delete(e.removing, j, j+1)
			}
			e.mu.Unlock()
		}()
	}
	e.entries = slices.Delete(e.entries, i, i+1)
	onDelete := e.onDelete
	e.mu.Unlock()

	// The row is marked first (1: without the files, 2: with them), saved
	// at once: a stop from here on leaves the mark, and the next start
	// completes the removal (finishRemoval) instead of adding the torrent
	// again. Not saved: nothing is done, the entry is back.
	mode := 1
	if deleteFiles {
		mode = 2
	}
	if err := e.cfg.DB.MarkEngineTorrentRemoving(context.Background(), en.hash(), mode); err != nil {
		e.mu.Lock()
		e.entries = slices.Insert(e.entries, min(i, len(e.entries)), en)
		e.mu.Unlock()
		return fmt.Errorf("delete torrent %s: marking it in the database: %w", hash, err)
	}
	if testCrashInRemove("marked") {
		return errTestCrash
	}
	if onDelete != nil {
		onDelete(en.hash(), deleteFiles)
	}
	if keptFor != "" {
		e.log().Warn("embedded: files of a torrent removed left: another torrent has them", "hash", en.hash(), "other", keptFor, "path", content)
	}

	t := en.t
	info := infoOf(t)
	e.mu.Lock()
	invalid, hashes := en.invalid || en.conflict, en.hashes
	e.mu.Unlock()
	if invalid {
		// Refused by the check of the storage (guardedStore, validPaths):
		// the files its paths point to are not its own, and it never wrote
		// any.
		info = nil
	}
	var paths []string
	if info != nil {
		for _, f := range t.Files() {
			paths = append(paths, filepath.Join(e.cfg.DownloadDir, filepath.FromSlash(filePath(info, f))))
		}
	}
	ih := t.InfoHash()
	down, up := e.counters(en) // read before the library lets it go
	// Its place stays claimed until its files are deleted, marked so that a
	// new torrent may come (whenInfo waits for the end); without files to
	// delete it goes now. Its refusal, if any, too: the library will not
	// open it again.
	deleting := deleteFiles && info != nil
	if deleting {
		e.guard.removing(hashes)
	}
	en.trackersMu.Lock() // no trackers to a torrent dropped (giveTrackers)
	t.Drop()
	en.trackersMu.Unlock()
	if !deleting {
		e.guard.forget(hashes)
	}
	e.applyBudget()
	if testCrashInRemove("dropped") {
		return errTestCrash
	}
	// Its completed pieces are forgotten, files deleted or not: added
	// again, the torrent is checked from what is on the disk.
	var errs []error
	if err := e.pc.Forget(ih); err != nil {
		errs = append(errs, err)
	}
	if deleteFiles && info != nil {
		testHookDeletingFiles()
		for _, p := range paths {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		if info.IsDir() && !singleV2(info) {
			pruneEmpty(filepath.Join(e.cfg.DownloadDir, info.BestName()), paths)
		}
	}
	if deleting {
		e.guard.forget(hashes)
	}
	if testCrashInRemove("files") {
		return errTestCrash
	}
	// The row last: a failure here is tried again at the next save, and a
	// stop before leaves the mark.
	e.forget(en.hash(), en, down, up)
	e.removeLegacyTorrentFile(en.hash())
	if keptFor != "" {
		errs = append(errs, fmt.Errorf("delete torrent %s: the torrent %s has files in %s: %w", hash, keptFor, content, download.ErrFilesKept))
	} else if notOwn {
		errs = append(errs, fmt.Errorf("delete torrent %s: %w", hash, download.ErrFilesNotOwn))
	}
	if len(errs) > 0 {
		return fmt.Errorf("delete torrent %s: %w", hash, errors.Join(errs...))
	}
	return nil
}

// testCrashInRemove, for a test, stops a removal at a stage ("marked",
// "dropped", "files") as a crash would: what was done stays, nothing more.
var testCrashInRemove = func(stage string) bool { return false }

var errTestCrash = errors.New("stopped by a test")

// pruneEmpty removes the folders of the paths left empty, up to root
// included.
func pruneEmpty(root string, paths []string) {
	dirs := map[string]bool{}
	for _, p := range paths {
		for d := filepath.Dir(p); strings.HasPrefix(d, root); d = filepath.Dir(d) {
			dirs[d] = true
			if d == root {
				break
			}
		}
	}
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	// The deepest first.
	slices.SortFunc(list, func(a, b string) int { return len(b) - len(a) })
	for _, d := range list {
		os.Remove(d) // fails on a folder not empty: kept
	}
}

// sampler reads, every Config.SampleEvery (a second), the bytes moved by each torrent: the last
// activity and the speed (over the last speedWindow: speeds); it notes when
// a torrent is first complete, and saves the torrents then and every
// saveEvery (for the bytes moved), or saveRetry after a save that failed.
func (e *Engine) sampler() {
	defer e.wg.Done()
	tick := time.NewTicker(e.cfg.sampleEvery())
	defer tick.Stop()
	lastSave := e.now()
	failed := false
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
		}
		if e.cfg.hooks != nil {
			if h := e.cfg.hooks.sample.Load(); h != nil {
				(*h)()
			}
		}
		entries, err := e.snapshot("sample")
		if err != nil {
			continue
		}
		changed, requeue, finished := false, false, false
		var down, up int64 // the totals of this sample, as the page shows them
		for _, en := range entries {
			e.mu.Lock()
			settled := !en.verifying && en.missing == "" // before its pieces are read
			e.mu.Unlock()
			s := en.t.Stats()
			read, written := s.BytesReadUsefulData.Int64(), s.BytesWrittenData.Int64()
			moved := read + written
			complete, avail, size := false, -1.0, int64(0)
			if info := infoOf(en.t); info != nil {
				ranges := verifiedRanges(en.t, info)
				size = en.t.Length()
				complete = verifiedBytes(ranges, 0, size) == size
				if !complete {
					avail = availability(en.t, info, ranges)
				}
			}
			now := e.now()
			e.mu.Lock()
			if moved != en.moved || en.brakeHeld {
				en.activity = now // braked, no data on purpose: never a stall
			}
			en.speed, en.upSpeed = en.speeds(now, read, written)
			down, up = down+en.speed, up+en.upSpeed
			en.moved = moved
			en.avail = avail
			if en.judging {
				// Not complete before its files on the disk are judged: the
				// pieces kept complete from an earlier run may be on files
				// not its own (message 075, finding 2). No complete_at, no
				// seed, no limit of seeding.
				complete = false
			}
			if complete && en.complete.IsZero() {
				en.complete = now
				changed = true
				finished = true
			}
			if complete && settled && en.refetch && !en.verifying && en.missing == "" {
				en.refetch = false
				changed = true
			}
			if en.full != complete {
				en.full = complete
				requeue = true // a download that completes frees its slot
			}
			e.mu.Unlock()
			e.applySeedMax(en, e.seedOver(en, complete, s, size))
			e.checkRetiring(en, s, size)
			e.tellBadPieces(en, s.PiecesDirtiedBad.Int64(), now)
		}
		e.peaks.note(down, up)
		if requeue {
			e.applyBudget()
		}
		if finished {
			e.mu.Lock()
			done := e.onComplete
			e.mu.Unlock()
			if done != nil {
				done()
			}
		}
		e.tellBanned(e.now())
		since := e.now().Sub(lastSave)
		if changed || since >= saveEvery || (failed && since >= saveRetry) {
			failed = e.save() != nil // told by the save
			lastSave = e.now()
		}
	}
}

// speedWindow is how far back the speed of a torrent looks. With the brake
// the data come in bursts (20 to 26 changes a minute measured): the
// bytes of the last second alone showed 0 B/s most of the time while the
// total grew (message 086).
const speedWindow = 5 * time.Second

// rateSample is a sample of the bytes a torrent moved: useful data in
// (read) and data out (written), as the library counts them.
type rateSample struct {
	at            time.Time
	read, written int64
}

// speeds adds a sample and returns the speeds in and out over the samples
// of the last speedWindow: the bytes since the oldest of them, divided by
// the time since it. Counters that went back (none known; a guard) start
// the window again. A torrent stopped shows 0 at once anyway (torrentOf).
// Under mu.
func (en *entry) speeds(now time.Time, read, written int64) (in, out int64) {
	en.samples = append(en.samples, rateSample{at: now, read: read, written: written})
	drop := 0
	for drop < len(en.samples)-1 && now.Sub(en.samples[drop].at) > speedWindow {
		drop++
	}
	en.samples = slices.Delete(en.samples, 0, drop)
	first := en.samples[0]
	if read < first.read || written < first.written {
		en.samples = append(en.samples[:0], rateSample{at: now, read: read, written: written})
		return 0, 0
	}
	dt := now.Sub(first.at).Seconds()
	if dt <= 0 {
		return 0, 0
	}
	return int64(float64(read-first.read) / dt), int64(float64(written-first.written) / dt)
}

// peerWarnEvery is how often, at most, the log tells of the pieces refused
// for wrong data of a torrent, and of the addresses banned for it. The
// library tells of them below WARN, or not at all, and our filter lets
// through WARN and up only. A variable for the tests.
var peerWarnEvery = time.Minute

// tellBadPieces logs a WARN when more pieces of the torrent were refused
// for wrong data (the library's PiecesDirtiedBad), at most every
// peerWarnEvery: the pieces since the last line are not lost, the next line
// counts them. The sampler's only.
func (e *Engine) tellBadPieces(en *entry, bad int64, now time.Time) {
	if bad <= en.badTold || now.Sub(en.badToldAt) < peerWarnEvery {
		return
	}
	e.log().Warn("embedded: pieces with wrong data refused", "hash", en.hash(), "bad_pieces", bad, "new", bad-en.badTold)
	en.badTold, en.badToldAt = bad, now
}

// tellBanned logs a WARN with the addresses the library banned (for wrong
// data) since the last line, at most every peerWarnEvery. The sampler's
// only.
func (e *Engine) tellBanned(now time.Time) {
	for _, ip := range e.cl.BadPeerIPs() {
		if !e.banned[ip] {
			if e.banned == nil {
				e.banned = map[string]bool{}
			}
			e.banned[ip] = true
			e.bannedNew = append(e.bannedNew, ip)
		}
	}
	if len(e.bannedNew) == 0 || now.Sub(e.bannedTold) < peerWarnEvery {
		return
	}
	e.log().Warn("embedded: peers banned for wrong data", "addresses", e.bannedNew, "banned", len(e.banned))
	e.bannedNew, e.bannedTold = nil, now
}
