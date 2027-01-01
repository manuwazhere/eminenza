package embedded

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent/tracker/udp"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The trackers of the torrents (message 514). The library resolves the name
// of a UDP tracker with the resolver of the system at every packet, so it
// gets those trackers by address only, whatever TORRENT_BIND and TORRENT_DNS,
// and the names are asked to our resolver here, in the background: no add
// and no start waits for a name. A tracker whose name is not known yet is
// kept back, shown as such, and given to the library when the address comes.

// nameLookups is how many names are asked at once.
const nameLookups = 8

// nameTimes are the times of the names; a zero is its default.
type nameTimes struct {
	timeout time.Duration // of one lookup
	first   time.Duration // before the first new try, and between two for a tracker that fails
	most    time.Duration // the longest wait for a name the DNS says is not there
	mute    time.Duration // the same while the DNS does not answer: its return is seen in minutes
	keep    time.Duration // how long the address of a name no torrent uses is remembered
	good    time.Duration // how long an answer of a tracker proves its address: longer than the usual wait between two announces
}

func (t nameTimes) orDefaults() nameTimes {
	return nameTimes{
		timeout: cmp.Or(t.timeout, 10*time.Second),
		first:   cmp.Or(t.first, time.Minute),
		most:    cmp.Or(t.most, 15*time.Minute),
		mute:    cmp.Or(t.mute, 3*time.Minute),
		keep:    cmp.Or(t.keep, 10*time.Minute),
		good:    cmp.Or(t.good, 2*time.Hour),
	}
}

// nameKey is a name to resolve, once however many trackers have it.
type nameKey struct {
	host    string
	network string // "ip4" or "ip6"
}

// nameState is what is known of a name.
type nameState struct {
	ip      string        // the last address; "" none yet
	failed  bool          // the last lookup gave none
	blocked bool          // it gave 0.0.0.0 or ::, as a DNS that blocks a name does
	busy    bool          // being asked
	asked   time.Time     // when it was last asked
	next    time.Time     // when to ask it; zero: nothing to ask
	wait    time.Duration // the last wait after a failure
	used    time.Time     // when a torrent last had it

	heard time.Time       // the last answer of the tracker at ip to a torrent, a refusal included; zero: none since ip is in use, or too old when an announce failed (again)
	mute  map[string]bool // addresses that answered no torrent while they were in use
	round bool            // every address of the name was mute: the changes slow down
}

// trackerNames are the names of the UDP trackers and their addresses.
type trackerNames struct {
	lookup func(ctx context.Context, network, host string) ([]net.IP, error)
	only4  bool // with the bind: IPv4 only
	times  nameTimes

	mu sync.Mutex // a leaf: nothing is called with it held
	m  map[nameKey]*nameState
}

func newTrackerNames(b *bound, times nameTimes) *trackerNames {
	times = times.orDefaults()
	// Recent enough to be the lookup of the other family or torrent, never
	// the one before a new try (first is the shortest wait).
	recent := min(times.first/2, 30*time.Second)
	return &trackerNames{only4: b.ip != nil, times: times, m: map[nameKey]*nameState{},
		lookup: func(ctx context.Context, network, host string) ([]net.IP, error) {
			return b.lookupFamily(ctx, network, host, recent)
		}}
}

// read says what a tracker needs: a name to resolve (key), nothing (key
// empty, state TrackerPending: it goes to the library as it is), or that it
// cannot be used.
func (n *trackerNames) read(tracker string) (u *url.URL, key nameKey, state download.TrackerState) {
	u, err := url.Parse(tracker)
	if err != nil {
		return nil, key, download.TrackerInvalid
	}
	switch u.Scheme {
	case "udp", "udp4", "udp6":
	default:
		// HTTP trackers connect with our dialer, which has the names too.
		return u, key, download.TrackerPending
	}
	host := u.Hostname()
	if host == "" || u.Port() == "" {
		return nil, key, download.TrackerInvalid
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if n.only4 && (u.Scheme == "udp6" || !ip.Unmap().Is4()) {
			return nil, key, download.TrackerNoIPv6
		}
		return u, key, download.TrackerPending
	}
	if u.Scheme != "udp6" {
		return u, nameKey{strings.ToLower(host), "ip4"}, download.TrackerPending
	}
	if n.only4 {
		return nil, key, download.TrackerNoIPv6
	}
	return u, nameKey{strings.ToLower(host), "ip6"}, download.TrackerPending
}

// place gives a tracker as the library gets it; "" when it does not, and
// then the state says why.
func (n *trackerNames) place(tracker string) (string, download.TrackerState) {
	u, key, state := n.read(tracker)
	if u == nil {
		return "", state
	}
	if key.host == "" {
		return tracker, state
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.m[key]
	switch {
	case s == nil || s.ip == "" && !s.failed:
		return "", download.TrackerResolving
	case s.blocked:
		return "", download.TrackerBlocked
	case s.ip == "":
		return "", download.TrackerUnresolved
	}
	u.Host = net.JoinHostPort(s.ip, u.Port())
	if u.Scheme == "udp" && !n.only4 {
		u.Scheme = "udp4" // the address is; the library would try it over IPv6 too
	}
	return u.String(), state
}

// sixth is the tracker over IPv6 of one to announce to over both families
// (udp:// with no bind), as udp6://; "" when there is none. place and read
// are of the IPv4 one then.
func (n *trackerNames) sixth(tracker string) string {
	u, key, _ := n.read(tracker)
	if n.only4 || key.host == "" || u.Scheme != "udp" {
		return ""
	}
	u.Scheme = "udp6"
	return u.String()
}

// places gives a tracker as the library gets it, once for each family with an
// address; with none, the state says why. A family the name has no address of
// is no fault of the tracker.
func (n *trackerNames) places(tracker string) ([]string, download.TrackerState) {
	var out []string
	p, state := n.place(tracker)
	if p != "" {
		out = append(out, p)
	}
	if six := n.sixth(tracker); six != "" {
		if p6, state6 := n.place(six); p6 != "" {
			out, state = append(out, p6), state6
		}
	}
	return out, state
}

// tiers gives the trackers the library gets now, in the order given; the
// tiers given are left as they are.
func (n *trackerNames) tiers(given [][]string) [][]string {
	var out [][]string
	for _, tier := range given {
		var t []string
		for _, tr := range tier {
			ps, _ := n.places(tr)
			t = append(t, ps...)
		}
		if len(t) > 0 {
			out = append(out, t)
		}
	}
	return out
}

// need marks the names the trackers have: one not known is to be asked now,
// one no torrent has any more is forgotten after a while.
func (n *trackerNames) need(all [][][]string, now time.Time) {
	keys := map[nameKey]bool{}
	for _, given := range all {
		for _, tier := range given {
			for _, tr := range tier {
				if _, key, _ := n.read(tr); key.host != "" {
					keys[key] = true
				}
				if six := n.sixth(tr); six != "" {
					_, key, _ := n.read(six)
					keys[key] = true
				}
			}
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for key := range keys {
		if n.m[key] == nil {
			n.m[key] = &nameState{next: now}
		}
		n.m[key].used = now
	}
	maps.DeleteFunc(n.m, func(_ nameKey, s *nameState) bool { return !s.busy && now.Sub(s.used) > n.times.keep })
}

// due takes up to free names to ask now, the ones waiting for longer first,
// and says how long until the next (idle when there is none).
func (n *trackerNames) due(now time.Time, free int, idle time.Duration) (keys []nameKey, wait time.Duration) {
	n.mu.Lock()
	defer n.mu.Unlock()
	wait = idle
	for key, s := range n.m {
		switch {
		case s.busy || s.next.IsZero() || !s.used.Equal(now):
		case s.next.After(now):
			wait = min(wait, s.next.Sub(now))
		default:
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b nameKey) int {
		return cmp.Or(n.m[a].next.Compare(n.m[b].next), cmp.Compare(a.host, b.host), cmp.Compare(a.network, b.network))
	})
	keys = keys[:min(len(keys), free)] // the others when one of these ends
	for _, key := range keys {
		n.m[key].busy, n.m[key].asked = true, now
	}
	return keys, wait
}

// ask looks a name up. Not under a lock.
func (n *trackerNames) ask(ctx context.Context, key nameKey) {
	lctx, cancel := context.WithTimeout(ctx, n.times.timeout)
	defer cancel()
	ips, err := n.lookup(lctx, key.network, key.host)
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.m[key] // there: one being asked is not forgotten
	s.busy = false
	s.blocked = err == nil && len(ips) > 0 && !slices.ContainsFunc(ips, func(ip net.IP) bool { return !ip.IsUnspecified() })
	if s.blocked {
		s.ip = "" // nothing to contact, not even at the address of before
	} else if err == nil && len(ips) > 0 {
		s.use(ips)
		s.failed, s.wait, s.next = false, 0, time.Time{}
		return
	}
	if errors.Is(err, errNoFamily) {
		// The name is there, only not in this family: no failure to try again
		// soon, and none at all for an address had before.
		s.failed, s.wait, s.next = s.ip == "", 0, time.Time{}
		if s.failed {
			s.next = now.Add(n.times.most)
		}
		return
	}
	// An address had before stays in use: better an old one than none.
	s.failed = true
	most := n.times.mute
	var de *net.DNSError
	if err == nil || errors.As(err, &de) && de.IsNotFound {
		most = n.times.most
	}
	s.wait = min(max(2*s.wait, n.times.first), most)
	s.next = now.Add(s.wait)
}

// use takes one of the addresses of an answer. The one in use stays while the
// answer has it, whatever the order (many DNS change it at every answer): a
// change makes every torrent of the tracker leave it and announce again. It is
// left, for one not tried yet, only when it answered no torrent since it is in
// use, or an announce failed with its last answer too old (again); with all of
// them mute the turn starts again.
func (s *nameState) use(ips []net.IP) {
	var all, others []string
	for _, ip := range ips {
		if all = append(all, ip.String()); ip.String() != s.ip {
			others = append(others, ip.String())
		}
	}
	heard := !s.heard.IsZero()
	if slices.Contains(all, s.ip) && (heard || len(others) == 0) {
		return
	}
	if s.mute == nil {
		s.mute = map[string]bool{}
	}
	if s.ip != "" && !heard {
		s.mute[s.ip] = true
	}
	untried := slices.IndexFunc(others, func(ip string) bool { return !s.mute[ip] })
	if untried < 0 {
		clear(s.mute)
		s.round, untried = true, 0
	}
	s.ip, s.heard = others[untried], time.Time{}
}

// answered notes that the tracker at an address answered a torrent, were it to
// refuse it: the address is good.
func (n *trackerNames) answered(ip string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, s := range n.m {
		if s.ip == ip {
			s.heard, s.round, s.mute = time.Now(), false, nil
		}
	}
}

// again asks for the names of an address whose tracker did not answer: it may
// have moved. No more often than times.first, or than times.most once every
// address of the name was mute. An answer of it older than times.good proves
// it no more: a tracker that answered and then died leaves its place (message
// 538, 2). Only here, at an announce that failed: silence alone says nothing.
func (n *trackerNames) again(ip string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, s := range n.m {
		if s.ip == ip && time.Since(s.heard) > n.times.good {
			s.heard = time.Time{}
		}
		if s.ip == ip && !s.busy && s.next.IsZero() {
			wait := n.times.first
			if s.round {
				wait = n.times.most
			}
			s.next = s.asked.Add(wait)
		}
	}
}

// count says how many names have an address, of either family, and how many
// do not.
func (n *trackerNames) count() (known, unknown int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	hosts := map[string]bool{}
	for key, s := range n.m {
		hosts[key.host] = hosts[key.host] || s.ip != ""
	}
	for _, has := range hosts {
		if has {
			known++
		} else {
			unknown++
		}
	}
	return known, unknown
}

// slots is how many lookups run at once: the two of a name with both families
// are one question.
func (n *trackerNames) slots() int {
	if n.only4 {
		return nameLookups
	}
	return 2 * nameLookups
}

// trackerLoop keeps the trackers of the torrents: it asks for the names, a
// few at once, and gives the library what is known. It ends with the
// engine, and a lookup running ends with it.
func (e *Engine) trackerLoop() {
	defer e.wg.Done()
	ctx, cancel := context.WithCancel(context.Background())
	answers := make(chan struct{}, 2*nameLookups)
	var lookups sync.WaitGroup
	defer lookups.Wait()
	defer cancel()
	// The counts are told once they stand still for a while: at a start the
	// torrents and the answers come one after the other.
	const idle, still = 5 * time.Minute, 30 * time.Second
	busy, told, seen, since := 0, [2]int{}, [2]int{}, time.Time{}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		wait := time.Duration(idle)
		if n := e.names; n != nil {
			now := time.Now()
			n.need(e.trackersByName(), now)
			e.giveTrackers()
			var keys []nameKey
			keys, wait = n.due(now, n.slots()-busy, idle)
			for _, key := range keys {
				busy++
				lookups.Go(func() {
					n.ask(ctx, key)
					answers <- struct{}{}
				})
			}
			known, unknown := n.count()
			if counts := [2]int{known, unknown}; counts != seen {
				seen, since = counts, now
			}
			if seen != told {
				if left := still - now.Sub(since); left > 0 {
					wait = min(wait, left)
				} else {
					told = seen
					// How many, never which: the log has no address of a tracker.
					e.log().Info("embedded: names of the trackers", "resolved", known, "not_resolved", unknown)
				}
			}
		}
		e.announces.prune(e.infoHashes())
		timer.Reset(wait)
		select {
		case <-e.stop:
			return
		case <-answers:
			busy--
		case <-e.trackersWake:
		case ip := <-e.announces.failed:
			if e.names != nil {
				e.names.again(ip)
			}
		case <-timer.C:
		}
	}
}

// wakeTrackers makes trackerLoop look at the torrents now.
func (e *Engine) wakeTrackers() {
	select {
	case e.trackersWake <- struct{}{}:
	default: // it has one to see already
	}
}

// trackersByName are the trackers of every torrent, as given.
func (e *Engine) trackersByName() [][][]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([][][]string, 0, len(e.entries))
	for _, en := range e.entries {
		out = append(out, en.trackers) // never changed after the add
	}
	return out
}

// infoHashes are the hashes the torrents announce.
func (e *Engine) infoHashes() map[string]bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]bool{}
	for _, en := range e.entries {
		out[strings.ToLower(en.hashes.V1)] = true
	}
	return out
}

// giveTrackers gives the library the trackers of the torrents that have
// others than the last time. Not one that is being removed: remove takes
// trackersMu before it drops the torrent, with the entry out already.
func (e *Engine) giveTrackers() {
	e.mu.Lock()
	entries := slices.Clone(e.entries)
	e.mu.Unlock()
	for _, en := range entries {
		tiers := e.names.tiers(en.trackers)
		en.trackersMu.Lock()
		e.mu.Lock()
		give := en.t != nil && slices.Contains(e.entries, en) && !slices.EqualFunc(en.given, tiers, slices.Equal)
		if give {
			en.given = tiers
		}
		e.mu.Unlock()
		if give {
			testHookGiveTrackers()
			en.t.ModifyTrackers(tiers) // those kept go on as they were
		}
		en.trackersMu.Unlock()
	}
}

// testHookGiveTrackers runs before the library gets new trackers.
var testHookGiveTrackers = func() {}

// trackersOf are the trackers of a torrent for its panel, as given, each
// with its state: none is left out.
func (e *Engine) trackersOf(en *entry) []download.Tracker {
	e.mu.Lock()
	hash := en.hashes.V1
	e.mu.Unlock()
	var out []download.Tracker
	for _, tier := range en.trackers {
		for _, tr := range tier {
			given, state := []string{tr}, download.TrackerPending
			if e.names != nil {
				given, state = e.names.places(tr)
			}
			if len(given) > 0 {
				state = e.announces.state(hash, given...)
			}
			out = append(out, download.Tracker{URL: tr, State: state})
		}
	}
	return out
}

// announceLog keeps how the last announce of each torrent to each tracker
// went. The library has no callback for it, only a debug line of its log
// («announced»), which logFilter hands over.
type announceLog struct {
	failed chan string // addresses of UDP trackers that did not answer, for trackerLoop
	// answered is told the address of a UDP tracker that answered, a refusal
	// included; nil when nobody asks. Called under no lock.
	answered func(ip string)

	mu   sync.Mutex                 // a leaf
	last map[string]map[string]bool // info hash, then tracker: answered
}

func newAnnounceLog() *announceLog {
	return &announceLog{failed: make(chan string, 16), last: map[string]map[string]bool{}}
}

func (a *announceLog) record(hash, tracker string, err error) {
	a.mu.Lock()
	if a.last[hash] == nil {
		a.last[hash] = map[string]bool{}
	}
	a.last[hash][tracker] = err == nil
	a.mu.Unlock()
	if !strings.HasPrefix(tracker, "udp") {
		return
	}
	u, perr := url.Parse(tracker)
	if perr != nil {
		return
	}
	// A tracker that refuses a torrent is there: its error came from it.
	if refused := (udp.ErrorResponse{}); err == nil || errors.As(err, &refused) {
		if a.answered != nil {
			a.answered(u.Hostname())
		}
		return
	}
	select {
	case a.failed <- u.Hostname():
	default: // full: the next failure asks again
	}
}

// state is how the last announce went, to a tracker as given to the library:
// at one address, or at one for each family, and one that answered is enough.
func (a *announceLog) state(hash string, given ...string) download.TrackerState {
	var names []string
	for _, g := range given {
		u, err := url.Parse(g)
		if err != nil {
			return download.TrackerInvalid
		}
		if u.Scheme == "udp" { // the library announces to both
			u.Scheme = "udp4"
			names = append(names, u.String())
			u.Scheme = "udp6"
		}
		names = append(names, u.String())
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state := download.TrackerPending
	for _, name := range names {
		if ok, there := a.last[strings.ToLower(hash)][name]; ok {
			return download.TrackerAnswered
		} else if there {
			state = download.TrackerFailing
		}
	}
	return state
}

// prune forgets the torrents that are not there any more.
func (a *announceLog) prune(there map[string]bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	maps.DeleteFunc(a.last, func(hash string, _ map[string]bool) bool { return !there[hash] })
}

// announcer is the torrent and the tracker a logger of the library was made
// for (its attributes), when it is the one of an announce.
type announcer struct{ hash, tracker string }

func (a announcer) with(attrs []slog.Attr) announcer {
	for _, at := range attrs {
		switch at.Key {
		case "short infohash":
			if h, ok := at.Value.Any().(interface{ HexString() string }); ok {
				a.hash = h.HexString()
			} else if b, ok := at.Value.Any().([20]byte); ok {
				a.hash = hex.EncodeToString(b[:])
			}
		case "url":
			a.tracker = at.Value.String()
		}
	}
	return a
}

func (a announcer) set() bool { return a.hash != "" && a.tracker != "" }
