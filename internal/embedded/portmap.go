package embedded

import (
	"time"

	"github.com/manuwazhere/eminenza/internal/upnp"
)

// The port on the router (TORRENT_UPNP) is asked for by our keeper
// (internal/upnp), never by the library, whose calls have no timeout and tell
// how they went only in its log.

// openPort starts the keeper, once the engine listens; it waits for nothing.
// Never with the bind (a VPN has its own port), nor offline without the
// router of a test.
func (e *Engine) openPort() {
	find, times, ok := e.routers()
	if !ok {
		return
	}
	o := upnp.Options{Port: e.listenPort(), UDP: e.usesUDP(), Discover: find, Log: e.log(), Times: times}
	if e.choosesPort() {
		o.Told = e.routerTold
	}
	// The port the search left open goes to the keeper; when the engine does
	// not listen on it, taken meanwhile, it is closed.
	if h := e.peer.held; h != nil && h.Port == o.Port {
		o.Held, e.peer.held = h, nil
	}
	e.mu.Lock()
	closed := e.closed // Close, which came while the engine started, stops no keeper
	if !closed {
		e.port = upnp.Start(o)
	}
	e.mu.Unlock()
	if closed && o.Held != nil {
		e.peer.held = o.Held
	}
	e.dropHeld()
}

// dropHeld closes the port that the search of the start left open and no
// keeper has.
func (e *Engine) dropHeld() {
	if h := e.peer.held; h != nil {
		e.peer.held = nil
		h.Close()
	}
}

// keeper is the keeper of the port, nil when there is none.
func (e *Engine) keeper() *upnp.Keeper {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.port
}

// usesUDP reports whether the engine has a UDP socket on its port: uTP, or
// the DHT, which without uTP has one all the same.
func (e *Engine) usesUDP() bool { return e.cfg.UTP || len(e.client().DhtServers()) > 0 }

// portStatus is how the port on the router is, without asking it.
func (e *Engine) portStatus() upnp.Status {
	e.mu.Lock()
	k, next := e.port, e.peer.next
	e.mu.Unlock()
	switch {
	case k != nil:
		st := k.Status()
		st.Next, st.Chosen = next, e.cfg.Port != 0
		return st
	case e.cfg.UPnP && e.cfg.Bind != "":
		return upnp.Status{State: upnp.Bound}
	}
	return upnp.Status{}
}

// closePort starts closing the port on the router and returns what waits for
// the end, short whatever the router does (upnp.Times.Close): the rest of
// Close goes on meanwhile.
func (e *Engine) closePort() (wait func()) {
	k := e.keeper()
	if k == nil {
		return e.peer.searches.Wait // one may run with UPnP off here (AnotherPort)
	}
	start := time.Now()
	k.Stop()
	return func() {
		<-k.Ended()
		e.peer.searches.Wait() // ended with e.stop, and as short
		e.log().Info("embedded: close phase", "phase", "close the port on the router", "took", time.Since(start).Round(time.Millisecond))
	}
}
