package embedded

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/upnp"
)

// With TORRENT_PORT=0 and UPnP the engine looks for a port that the router
// opens, and keeps it from a start to the next (Config.PortFile). With none
// kept it searches before it listens; the one kept is listened on at once,
// and when the router refuses it another is searched in the background, good
// from the next start: the engine never changes port while it runs. A port
// that somebody chose is never changed.

// PortFileName is the name of Config.PortFile, in DATA_DIR.
const PortFileName = "peer-port.json"

// peerPortFile is Config.PortFile.
type peerPortFile struct {
	Port int `json:"port"`
}

// portSearchEvery is how long after a search the next one in the background
// may start: the router says what it opens, and seldom changes its mind.
const portSearchEvery = 6 * time.Hour

var (
	// ErrPortChosen: the port is not the engine's to change (a TORRENT_PORT,
	// a TORRENT_BIND, or UPnP off).
	ErrPortChosen = errors.New("the port of the peers is not chosen by the engine")
	// ErrPortSearch: a search is running.
	ErrPortSearch = errors.New("a port is being searched already")
)

// peerPort is what the engine knows of the port it chooses.
type peerPort struct {
	// Of the start only, before the engine is shared.
	first int        // to listen on; 0: any
	held  *upnp.Held // first, open on the router by the search; nil: not

	searches sync.WaitGroup // Close waits for them
	fileMu   sync.Mutex     // one write of the file at a time; taken before Engine.mu

	// Under Engine.mu.
	kept      int // the one of the file
	unkept    int // the one the file could not take, told once in the log
	next      int // found while the engine runs: good from the next start
	searching bool
	searched  time.Time // the end of the last search; zero: none, or at the start with no answer
}

// routers is where the routers are searched, and the times of the keeper;
// false when the engine asks them nothing: UPnP off, or none within reach.
func (e *Engine) routers() (upnp.Discoverer, upnp.Times, bool) {
	find, times, ok := e.reachable()
	return find, times, ok && e.cfg.UPnP
}

// reachable is routers whatever UPnP is: false with a bind (a VPN has its own
// port), or offline without the router of a test.
func (e *Engine) reachable() (upnp.Discoverer, upnp.Times, bool) {
	switch h := e.cfg.hooks; {
	case e.cfg.Bind != "":
	case h != nil && h.routers != nil:
		return h.routers, h.routerTimes, true
	case !e.cfg.Offline:
		return upnp.Discover, upnp.Times{}, true
	}
	return nil, upnp.Times{}, false
}

// choosesPort reports whether the port is the engine's to choose.
func (e *Engine) choosesPort() bool {
	_, _, ok := e.routers()
	return ok && e.cfg.Port == 0
}

// firstPort chooses the port of this start, before the engine listens: the
// one kept, or one that the router opens now, or any (0). Only without one
// kept it waits, for the time of a search at most.
func (e *Engine) firstPort() {
	if !e.choosesPort() {
		return
	}
	if kept := e.keptPort(); kept != 0 {
		if e.mayListen(kept) {
			e.peer.first = kept
			e.mu.Lock()
			e.peer.kept = kept
			e.mu.Unlock()
			return
		}
		e.log().Warn("embedded: the port of the last time is taken here, or is the one of the web interface: another is searched", "port", kept)
	}
	ctx, cancel := e.untilStop(context.Background())
	defer cancel()
	res := e.searchPort(ctx, true)
	if res.Outcome != upnp.NoAnswer && res.Outcome != upnp.Interrupted {
		e.mu.Lock()
		e.peer.searched = time.Now()
		e.mu.Unlock()
	}
	if res.Outcome != upnp.Found {
		return
	}
	e.peer.first, e.peer.held = res.Port, res.Held
	if err := e.keepPort(res.Port, false); err != nil {
		e.log().Warn("embedded: the port found is not kept for the next start", "port", res.Port, "err", err)
	}
}

// untilStop is ctx ended also by the close of the engine, or by the stop of
// the process while the engine starts (Config.Stopping).
func (e *Engine) untilStop(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-e.stop:
		case <-e.cfg.Stopping: // nil: never
		case <-ctx.Done():
		}
		cancel()
	}()
	return ctx, cancel
}

// searchPort asks the routers for a port that is not one of not, nor the one
// of the next start. No lock is held.
func (e *Engine) searchPort(ctx context.Context, keep bool, not ...int) upnp.SearchResult {
	find, times, _ := e.reachable()
	return upnp.Search(ctx, upnp.SearchOptions{
		UDP: e.wantsUDP(), Discover: find, Keep: keep, Log: e.log(), Times: times, Skip: e.notThese(not),
	})
}

// notThese reports the ports that are not to be proposed: those of not, the
// one kept for the next start, and those the engine could not listen on.
func (e *Engine) notThese(not []int) func(port int) bool {
	e.mu.Lock()
	not = append(slices.Clone(not), e.peer.next, e.peer.kept)
	e.mu.Unlock()
	return func(port int) bool { return slices.Contains(not, port) || !e.mayListen(port) }
}

// wantsUDP is usesUDP before the engine listens.
func (e *Engine) wantsUDP() bool { return e.cfg.UTP || !e.cfg.Offline }

// mayListen reports whether the engine, with no bind, could listen on port:
// not the web interface's, and free here in TCP and UDP.
func (e *Engine) mayListen(port int) bool {
	return port != e.cfg.webPort(nil) && tryListen("", "", port, true) == nil
}

// tryListen listens for a moment on a port, in TCP and also in UDP. v is the
// version of IP, empty for both.
func tryListen(v, host string, port int, udp bool) error {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	l, err := listenTCP("tcp"+v, addr)
	if err != nil {
		return err
	}
	defer l.Close()
	if !udp {
		return nil
	}
	pc, err := net.ListenPacket("udp"+v, addr)
	if err != nil {
		return err
	}
	return pc.Close()
}

// keptPort reads the port kept by a run before; 0 for none, or for a file
// that cannot be used, which the log tells.
func (e *Engine) keptPort() int {
	if e.cfg.PortFile == "" {
		return 0
	}
	data, err := os.ReadFile(e.cfg.PortFile)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	var f peerPortFile
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if err == nil && (f.Port < 1024 || f.Port > 65535) {
		err = fmt.Errorf("port %d", f.Port)
	}
	if err != nil {
		e.log().Warn("embedded: the port of the last time cannot be read: another is searched", "file", e.cfg.PortFile, "err", err)
		return 0
	}
	return f.Port
}

// keepPort writes the port for the next starts: the one listened on, unless
// another was found meanwhile, or that one (found).
func (e *Engine) keepPort(port int, found bool) error {
	e.peer.fileMu.Lock()
	defer e.peer.fileMu.Unlock()
	e.mu.Lock()
	next := e.peer.next
	e.mu.Unlock()
	if !found && next != 0 {
		return nil
	}
	if e.cfg.PortFile != "" {
		data, err := json.Marshal(peerPortFile{Port: port})
		if err == nil {
			err = writeAtomic(e.cfg.PortFile, append(data, '\n'))
		}
		if err != nil {
			return fmt.Errorf("embedded: keep the port of the peers: %w", err)
		}
	}
	e.mu.Lock()
	e.peer.kept = port
	if found {
		e.peer.next = port
	}
	e.mu.Unlock()
	return nil
}

// routerTold is called by the keeper after each round: a port of ours that
// the router opened is kept, one that it refused brings a search, seldom.
func (e *Engine) routerTold(st upnp.Status) {
	e.mu.Lock()
	keep := st.Accepted() && e.peer.kept != st.Port && e.peer.next == 0
	search := st.Rejected() && e.peer.next == 0 && !e.peer.searching &&
		(e.peer.searched.IsZero() || time.Since(e.peer.searched) >= portSearchEvery)
	e.mu.Unlock()
	switch {
	case keep:
		err := e.keepPort(st.Port, false)
		if err == nil {
			return
		}
		e.mu.Lock()
		told := e.peer.unkept == st.Port
		e.peer.unkept = st.Port
		e.mu.Unlock()
		if !told { // the keeper comes back at every renewal
			e.log().Warn("embedded: the port the router opened is not kept for the next start", "port", st.Port, "err", err)
		}
	case search:
		go func() {
			// Its outcome is in the log and in portStatus.
			_, err := e.SearchPort(context.Background())
			select {
			case <-e.stop:
				return
			default:
			}
			if err != nil && !errors.Is(err, ErrPortSearch) {
				e.log().Warn("embedded: search of another port", "err", err)
			}
		}()
	}
}

// SearchPort looks for another port that the router opens, while the engine
// runs on its own, and keeps it for the next start (NetStats.Router.Next).
// The rule of the trial is closed; the port of today is not touched. It lasts
// some seconds, less if ctx or the engine ends. An outcome that is not Found
// is no error: the port kept stays as it was.
func (e *Engine) SearchPort(ctx context.Context) (upnp.SearchResult, error) {
	if !e.choosesPort() {
		return upnp.SearchResult{}, fmt.Errorf("embedded: %s: %w", opSearchPort, ErrPortChosen)
	}
	return e.search(ctx, 0)
}

const opSearchPort = "search a port"

// AnotherPort is the search asked for by a person, who may have written a
// port and a choice of UPnP that are not those of the engine that runs: the
// port written is not proposed. With router the routers are asked as in
// SearchPort, and what is found is kept only when the port written is 0 (the
// engine chooses): another one is for the person to save. Without, or when the
// engine has a bind, no router is asked, nothing is kept, and the port is one
// free here (upnp.FreeHere). The port of today, and its rule, are not touched.
func (e *Engine) AnotherPort(ctx context.Context, written int, router bool) (upnp.SearchResult, error) {
	if _, _, ok := e.reachable(); router && ok {
		return e.search(ctx, written)
	}
	e.mu.Lock()
	err := e.answering(opSearchPort)
	e.mu.Unlock()
	if err != nil {
		return upnp.SearchResult{}, err
	}
	skip := e.notThese([]int{written, e.listenPort()})
	for range 100 {
		if port := freeFrom + rand.IntN(freeTo-freeFrom); !skip(port) {
			return upnp.SearchResult{Outcome: upnp.FreeHere, Port: port}, nil
		}
	}
	return upnp.SearchResult{}, fmt.Errorf("embedded: %s: none free here", opSearchPort)
}

// A port free here is drawn from freeFrom to freeTo: below those that Linux
// gives to the connections that leave (32768), one of which could have it at
// the next start.
const freeFrom, freeTo = 10000, 32768

// answering is the error of an engine down or closed. The caller holds e.mu.
func (e *Engine) answering(op string) error {
	if err := e.unreachable(op); err != nil {
		return err
	}
	if e.closed {
		return errBootClosed
	}
	return nil
}

// search is a search while the engine runs, one at a time. written is the port
// somebody has; 0: the engine chooses, and the one found is kept.
func (e *Engine) search(ctx context.Context, written int) (upnp.SearchResult, error) {
	e.mu.Lock()
	err := e.answering(opSearchPort)
	if err == nil && e.peer.searching {
		err = fmt.Errorf("embedded: %s: %w", opSearchPort, ErrPortSearch)
	}
	if err != nil {
		e.mu.Unlock()
		return upnp.SearchResult{}, err
	}
	e.peer.searching = true
	e.peer.searches.Add(1) // under mu, before Close waits
	e.mu.Unlock()
	defer e.peer.searches.Done()
	defer func() {
		e.mu.Lock()
		e.peer.searching = false
		if written == 0 {
			e.peer.searched = time.Now()
		}
		e.mu.Unlock()
	}()
	ctx, cancel := e.untilStop(ctx)
	defer cancel()
	res := e.searchPort(ctx, false, written, e.listenPort())
	if written == 0 && res.Outcome == upnp.Found {
		// Next is of an engine that chooses: another one takes the port kept
		// only once its settings change.
		if err := e.keepPort(res.Port, e.choosesPort()); err != nil {
			return res, err
		}
	}
	return res, nil
}
