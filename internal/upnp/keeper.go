package upnp

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net"
	"slices"
	"sync"
	"time"
)

// Desc is the description of our rules on the router: a rule that goes to us
// with another one is not ours.
const Desc = "Eminenza"

// lease is how long a rule lasts without a renewal: if the app dies the port
// closes by itself.
const lease = time.Hour

// State is where the keeper is.
type State string

const (
	Off       State = ""          // UPnP is off
	Bound     State = "bound"     // on, but the engine leaves from one interface only
	Searching State = "searching" // the first search
	NoRouter  State = "norouter"  // no router answers
	Gone      State = "gone"      // the one that had opened the port no longer answers, and its hour is over
	Answered  State = "answered"  // the router answered: Status.TCP and UDP
)

// Outcome is what the router did for one protocol.
type Outcome string

const (
	NotAsked Outcome = ""        // not needed
	Open     Outcome = "open"    // by us
	Already  Outcome = "already" // by a rule that was there, not ours
	Refused  Outcome = "refused" // Result.Code says why
	Missing  Outcome = "missing" // the router said yes, and has no such rule
	Silent   Outcome = "silent"  // no answer for this protocol
)

// The Codes that are ours and not of UPnP.
const (
	CodeOtherRule = -1 // a rule of this device has the port, turned off or for another port of it
	CodeTaken     = -2 // a rule has the port, and whose it is cannot be told
)

// Result is the outcome for one protocol.
type Result struct {
	Outcome  Outcome
	External int       // the port opened on the router (Open)
	At       time.Time // when it was opened, not renewed (Open)
	Code     int       // of the refusal; 0: an answer not understood
	Free     bool      // refused with CodeConflict, and the router had just said that the port has no rule
	Unread   bool      // refused with CodeConflict by a router that cannot tell its rules: whose the port is, is not known
}

// fine reports whether there is nothing to try again.
func (r Result) fine() bool {
	return r.Outcome == Open || r.Outcome == Already || r.Outcome == NotAsked
}

// Status is what the keeper knows, a plain value.
type Status struct {
	State    State
	Port     int // of the engine
	TCP, UDP Result
	// Next is a port found by a search and good from the next start; 0: none.
	// Not of the keeper: the engine writes it.
	Next int
	// Chosen: somebody chose Port, so that the engine never changes it. Not of
	// the keeper either.
	Chosen bool
}

// Accepted reports whether the router has the port open as the engine has it:
// with the same number from outside, in every protocol asked.
func (st Status) Accepted() bool {
	good := func(r Result) bool { return r.Outcome == Already || r.opens(st.Port) }
	return st.State == Answered && good(st.TCP) && (st.UDP.Outcome == NotAsked || good(st.UDP))
}

// Rejected reports whether the router said no to this port, so that another
// may do: not a silence, an answer not understood, nor a permission denied.
func (st Status) Rejected() bool {
	no := func(r Result) bool {
		return r.Outcome == Refused && r.Code != 0 || r.Outcome == Open && r.External != st.Port
	}
	return st.State == Answered && st.TCP.Code != CodeNotAuthorized && st.UDP.Code != CodeNotAuthorized && (no(st.TCP) || no(st.UDP))
}

// Times are the times of a Keeper; zero: the usual ones. Tests make them
// short.
type Times struct {
	Renew time.Duration // 30 min
	Retry time.Duration // 5 min, after a failure
	Close time.Duration // 2.5 s, for the rules to remove
	Hold  time.Duration // 1 h, the lease: how long a port opened is believed open with no renewal
}

func (t *Times) defaults() {
	set := func(d *time.Duration, def time.Duration) {
		if *d == 0 {
			*d = def
		}
	}
	set(&t.Renew, 30*time.Minute)
	set(&t.Retry, 5*time.Minute)
	set(&t.Close, 2500*time.Millisecond)
	set(&t.Hold, lease)
}

// Options are what a Keeper works with.
type Options struct {
	Port     int  // the port the engine listens on
	UDP      bool // the engine uses UDP too (DHT, uTP)
	Discover Discoverer
	Log      *slog.Logger
	// Held is Port already open, by a Search: renewed as ours. nil: none.
	Held *Held
	// Told is called with the outcome of every round, on the thread of the
	// keeper and outside its lock: it must not block. nil: nothing.
	Told func(Status)
	Times
}

// Keeper keeps the port open on the router until Close.
type Keeper struct {
	o     Options
	exact bool // of a Search: never another external port (AddAny)
	stop  context.CancelFunc
	ended chan struct{}

	mu sync.Mutex // never held during a call
	st Status

	// The goroutine's only.
	links  map[string]*link // the routers asked, by name; kept before they are asked
	cur    *link            // the one whose answer is the status
	failed bool             // the last round
}

// link is a router and what we did on it: never mixed with another's.
type link struct {
	Router
	recs map[Proto]*record
}

func newLink(r Router) *link { return &link{Router: r, recs: map[Proto]*record{TCP: {}, UDP: {}}} }

// record is what we did on a router for a protocol.
type record struct {
	reads bool // it has told what rule a port has, or that there is none
	asked bool // a rule was asked for, and the router did not say no
	open  bool // and it said yes
	perm  bool // the rule has no lease, or the router does not say it
	ext   int
	ip    string    // our address then
	at    time.Time // of the opening
	until time.Time // when its hour ends
	seen  Entry     // our rule as the router keeps it: it may change what we wrote
}

// forget clears what we did: the rule is not there, or is not ours.
func (rec *record) forget() { *rec = record{reads: rec.reads} }

// made reports whether e is the rule this process asked for: where it went
// then, with our description or the one the router gave it, and a lease that
// ours can have. One become permanent was made by somebody else.
func (rec record) made(e Entry, port int) bool {
	if !rec.open && !(rec.asked && rec.reads) || e.Port != port {
		return false
	}
	known := rec.seen != Entry{}
	switch {
	case e.Client != rec.ip && !(known && e.Client == rec.seen.Client),
		e.Desc != Desc && !(known && e.Desc == rec.seen.Desc):
		return false
	case e.Lease <= 0:
		return rec.perm
	}
	return e.Lease <= max(lease, rec.seen.Lease)
}

// verdict is whose the rule of an external port is.
type verdict string

const (
	free      verdict = "free"       // none
	ours      verdict = "ours"       // ours, to renew and to remove
	oursOld   verdict = "ours, old"  // ours, to the address we had before
	already   verdict = "already"    // to us, on: it does the work, and is not ours
	otherRule verdict = "other rule" // to us, off or for another port
	foreign   verdict = "foreign"    // of another device
	taken     verdict = "taken"      // there is one, whose cannot be told
	blind     verdict = "blind"      // the router has no way to tell: its answer to the request does
	unclear   verdict = "unclear"    // an answer that does not tell: nothing is asked
	silent    verdict = "silent"     // no answer
)

// whose judges a reading (e, err) of the external port, with what we did (rec),
// our address and our port. It is the only place that does: what it does not
// call ours, or free, is never written over nor removed. A rule this process
// did not open is ours only with our description and a lease of ours, left by
// a run that died: a permanent one may be made by hand, with any name.
func whose(e Entry, err error, rec record, ip string, port int) verdict {
	if err != nil {
		code, answered := refusal(err)
		switch {
		case !answered:
			return silent
		case code == CodeNoSuchEntry:
			return free
		case !rec.reads && (code == 401 || code == 501 || code == 602):
			return blind // the action is not there; had it worked before, it is
		}
		return unclear
	}
	if rec.made(e, port) {
		if rec.ip != ip {
			return oursOld
		}
		return ours
	}
	client := net.ParseIP(e.Client)
	switch {
	case client == nil:
		return taken // the name of a device, perhaps ours
	case !client.Equal(net.ParseIP(ip)):
		return foreign
	case e.Port != port:
		return otherRule
	case e.Desc == Desc && e.Lease > 0 && e.Lease <= lease:
		return ours
	case !e.Enabled:
		return otherRule
	}
	return already
}

// refused is the outcome of a verdict that ends there.
func (v verdict) refused() Result {
	code := map[verdict]int{foreign: CodeConflict, otherRule: CodeOtherRule, taken: CodeTaken}[v]
	return Result{Outcome: Refused, Code: code}
}

// Start starts a keeper; it does not wait for anything.
func Start(o Options) *Keeper {
	o.Times.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	k := &Keeper{o: o, stop: cancel, ended: make(chan struct{}), st: Status{State: Searching, Port: o.Port},
		links: map[string]*link{}}
	if h := o.Held; h != nil && h.Port == o.Port {
		k.cur = h.l
		k.links[h.l.Name()] = h.l
	}
	go k.run(ctx)
	return k
}

// Status is the last outcome.
func (k *Keeper) Status() Status {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.st
}

// Stop ends the work and starts removing our rules; Ended is closed when
// that is done, within Times.Close.
func (k *Keeper) Stop() { k.stop() }

// Ended is closed when the keeper has ended.
func (k *Keeper) Ended() <-chan struct{} { return k.ended }

func (k *Keeper) run(ctx context.Context) {
	defer close(k.ended)
	for ctx.Err() == nil {
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		st, err := k.round(rctx)
		cancel()
		if ctx.Err() != nil {
			break
		}
		wait := k.o.Renew
		if err != nil || !st.TCP.fine() || !st.UDP.fine() {
			wait = k.o.Retry
		}
		k.set(st, err)
		if k.o.Told != nil {
			k.o.Told(st)
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	k.remove()
}

// set publishes an outcome and tells it in the log when it is a new one. err
// is why something failed, also with an outcome that still stands.
func (k *Keeper) set(st Status, err error) {
	k.mu.Lock()
	was := k.st
	k.st = st
	k.mu.Unlock()
	first := err != nil && !k.failed
	k.failed = err != nil
	why := []any{"port", st.Port}
	if err != nil {
		why = append(why, "err", clean(err.Error()))
	}
	switch {
	case st == was && first:
		k.o.Log.Warn("upnp: the router failed, tried again", why...)
		return
	case st == was:
		return
	case st.State == NoRouter:
		k.o.Log.Warn("upnp: no router answers", why...)
		return
	case st.State == Gone:
		k.o.Log.Warn("upnp: the router that opened the port no longer answers", why...)
		return
	}
	level := slog.LevelInfo
	attrs := []any{"router", k.cur.Name(), "port", st.Port}
	for _, x := range []struct {
		name string
		r    Result
	}{{"tcp", st.TCP}, {"udp", st.UDP}} {
		if x.r.Outcome == NotAsked {
			continue
		}
		attrs = append(attrs, x.name, string(x.r.Outcome))
		switch x.r.Outcome {
		case Open:
			attrs = append(attrs, x.name+"_external", x.r.External)
		case Refused:
			level = slog.LevelWarn
			attrs = append(attrs, x.name+"_code", x.r.Code)
			if x.r.Free {
				attrs = append(attrs, x.name+"_free", true)
			}
		case Missing, Silent:
			level = slog.LevelWarn
		}
	}
	if err != nil {
		attrs = append(attrs, "err", clean(err.Error()))
	}
	k.o.Log.Log(context.Background(), level, "upnp: the port on the router", attrs...)
}

var (
	errNoRouter = errors.New("no router found")
	errNotSure  = errors.New("it has our name and no lease: perhaps made by hand")
)

// round asks for the port, or renews it: of the router of the last time and,
// when it does not answer or is not understood (its addresses may have
// changed), of those a new search finds. An error: something failed, whatever
// still stands.
func (k *Keeper) round(ctx context.Context) (Status, error) {
	if k.cur != nil {
		st, err := k.ask(ctx, []*link{k.cur})
		if code, _ := refusal(err); err == nil || code != 0 {
			return st, err
		}
	}
	rs, err := k.o.Discover(ctx)
	if err == nil && len(rs) == 0 {
		err = errNoRouter
	}
	// The one we have comes first when it is found again, and last when it is
	// not: what it opened stands for its hour, if no other opens the port.
	var ls []*link
	for _, r := range rs {
		l := k.links[r.Name()]
		if l == nil {
			l = newLink(r)
			k.links[r.Name()] = l
		}
		l.Router = r
		if l == k.cur {
			ls = slices.Insert(ls, 0, l)
		} else {
			ls = append(ls, l)
		}
	}
	if k.cur != nil && !slices.Contains(ls, k.cur) {
		ls = append(ls, k.cur)
	}
	if len(ls) == 0 {
		return Status{State: NoRouter, Port: k.o.Port}, err
	}
	return k.ask(ctx, ls)
}

// ask asks the routers in turn, until one has the port open in TCP; when
// none does, what the first that answered said stands.
func (k *Keeper) ask(ctx context.Context, ls []*link) (Status, error) {
	st := Status{State: Answered, Port: k.o.Port}
	var chosen *link
	var err error
	for _, l := range ls {
		res, rerr := k.open(ctx, l, TCP)
		if chosen == nil || res.fine() || st.TCP.Outcome == Silent && res.Outcome != Silent {
			chosen, st.TCP, err = l, res, rerr
		}
		if res.fine() {
			break
		}
	}
	if st.TCP.Outcome == Silent {
		none := Status{State: NoRouter, Port: k.o.Port}
		if k.cur != nil && k.cur.recs[TCP].open {
			none.State = Gone
		}
		return none, err
	}
	k.cur = chosen
	if k.o.UDP {
		var uerr error
		st.UDP, uerr = k.open(ctx, chosen, UDP)
		if code, _ := refusal(uerr); err == nil || uerr != nil && code == 0 {
			err = uerr // the one that asks for a search
		}
	}
	if st.TCP.fine() && ctx.Err() == nil {
		// What we opened on another router goes, or ends by itself.
		for name, l := range k.links {
			if l != chosen {
				k.closeAll(ctx, []*link{l})
				if ctx.Err() == nil { // stopped meanwhile: remove tries again
					delete(k.links, name)
				}
			}
		}
	}
	return st, err
}

// refusal is the code of a router that answered with an error, 0 for an
// answer not understood; ok is false for a nil error and for a router that did
// not answer.
func refusal(err error) (code int, ok bool) {
	var e *Error
	if errors.As(err, &e) {
		return e.Code, true
	}
	return 0, errors.Is(err, ErrAnswer)
}

// failure is the outcome of a call that failed.
func failure(err error) Result {
	if code, answered := refusal(err); answered {
		return Result{Outcome: Refused, Code: code}
	}
	return Result{Outcome: Silent}
}

// open opens the port in p on l, or renews it. A renewal that fails does not
// close the port: until its hour ends the outcome is the one of before, with
// the error.
func (k *Keeper) open(ctx context.Context, l *link, p Proto) (Result, error) {
	rec := l.recs[p]
	res, err := k.try(ctx, l, p, rec)
	if err != nil && rec.open && time.Now().Before(rec.until) {
		return Result{Outcome: Open, External: rec.ext, At: rec.at}, err
	}
	return res, err
}

// look reads the rule of an external port and judges it.
func (k *Keeper) look(ctx context.Context, r Router, p Proto, ext int, rec *record, ip string) (Entry, verdict, error) {
	e, err := r.Mapping(ctx, p, ext)
	v := whose(e, err, *rec, ip, k.o.Port)
	if err == nil || v == free {
		rec.reads = true
	}
	return e, v, err
}

// try is open without what stood before. The rule that is there is read
// first, and only a port that is free or ours is asked for (whose).
func (k *Keeper) try(ctx context.Context, r Router, p Proto, rec *record) (Result, error) {
	ip, err := r.LocalIP()
	if err != nil {
		return Result{Outcome: Silent}, err
	}
	if rec.ip != ip {
		rec.until = time.Time{} // the rule we have goes elsewhere
	}
	ext := k.o.Port
	if rec.open {
		ext = rec.ext // perhaps another port, given by AddAny
	}
	_, v, err := k.look(ctx, r, p, ext, rec, ip)
	if ext != k.o.Port && !slices.Contains([]verdict{ours, oursOld, blind, unclear, silent}, v) {
		rec.forget() // what we had is gone: from the start
		ext = k.o.Port
		_, v, err = k.look(ctx, r, p, ext, rec, ip)
	}
	switch v {
	case silent, unclear:
		return failure(err), err
	case already:
		rec.forget()
		return Result{Outcome: Already}, nil
	case foreign, otherRule, taken:
		rec.forget()
		return v.refused(), nil
	case oursOld:
		if err := r.Delete(ctx, p, ext); err != nil {
			if code, _ := refusal(err); code != CodeNoSuchEntry {
				return failure(err), err
			}
		}
		rec.forget()
		ext = k.o.Port
	case free:
		rec.forget()
	}

	// Written before asking: the answer may never come.
	rec.asked, rec.ip = true, ip
	if !rec.open {
		rec.ext = ext
	}
	got, err := k.request(ctx, r, rec, Rule{Proto: p, External: ext, Port: k.o.Port, Client: ip, Desc: Desc})
	if err != nil {
		if code, _ := refusal(err); code != 0 && !rec.open {
			rec.asked = false
		}
		res := failure(err)
		res.Free = res.Code == CodeConflict && (v == free || v == oursOld) // that rule has just been removed
		res.Unread = res.Code == CodeConflict && v == blind
		return res, err
	}
	if rec.open && rec.ext != got {
		// AddAny gave another port than the one it had given, just judged ours.
		if err := r.Delete(ctx, p, rec.ext); err != nil {
			k.o.Log.Warn("upnp: the rule of before stays until it ends", "external", rec.ext, "err", clean(err.Error()))
		}
	}
	now := time.Now()
	if !rec.open || rec.ext != got {
		rec.at, rec.seen = now, Entry{}
	}
	rec.open, rec.ext, rec.until = true, got, now.Add(k.o.Hold)

	// The yes of a router is checked, where it can be read.
	e, v, err := k.look(ctx, r, p, got, rec, ip)
	switch {
	case err == nil && e.Port == k.o.Port && (e.Client == ip || v == taken && e.Desc == Desc):
		rec.seen, rec.perm = e, e.Lease <= 0
	case v == free:
		rec.open = false // but asked: it is looked for at the end
		return Result{Outcome: Missing}, nil
	case v == foreign, v == otherRule, v == taken:
		rec.forget()
		return v.refused(), nil
	}
	return Result{Outcome: Open, External: got, At: rec.at}, nil
}

// request asks for a rule, and for another external port of a router that can
// give one (IGD:2) when the refusal is neither a conflict nor a permission.
func (k *Keeper) request(ctx context.Context, r Router, rec *record, rule Rule) (external int, err error) {
	err = withLease(rule, rec, func(x Rule) error { return r.Add(ctx, x) })
	code, _ := refusal(err)
	if code == 0 || k.exact || !r.CanAny() || code == CodeConflict || code == CodeConflictOther || code == CodeNotAuthorized {
		return rule.External, err
	}
	aerr := withLease(rule, rec, func(x Rule) (err error) {
		external, err = r.AddAny(ctx, x)
		return err
	})
	if code, _ := refusal(aerr); aerr != nil && code == 0 {
		k.o.Log.Warn("upnp: a port chosen by the router may stay open until its hour ends: which one is not known",
			"proto", string(rule.Proto), "err", clean(aerr.Error()))
	}
	if aerr != nil {
		return 0, err // the first refusal
	}
	return external, nil
}

// withLease asks with a lease, and without one of a router that has only
// permanent rules.
func withLease(r Rule, rec *record, ask func(Rule) error) error {
	r.Lease = lease
	err := ask(r)
	if code, _ := refusal(err); code == CodeOnlyPermanent {
		r.Lease, rec.perm = 0, true
		err = ask(r)
	}
	return err
}

// remove takes away the rules we opened, on every router, and no other.
func (k *Keeper) remove() {
	k.closeAll(context.Background(), slices.Collect(maps.Values(k.links)))
}

// closeAll removes our rules of the routers, together and in Times.Close.
func (k *Keeper) closeAll(ctx context.Context, ls []*link) {
	ctx, cancel := context.WithTimeout(ctx, k.o.Times.Close)
	defer cancel()
	var wg sync.WaitGroup
	for _, l := range ls {
		wg.Go(func() {
			k.close(ctx, l, TCP)
			k.close(ctx, l, UDP)
		})
	}
	wg.Wait()
}

// close removes our rule, asked for with or without an answer, after reading
// it again. Without reading, only one that said yes, of a router that never
// could tell and in its hour; any other in doubt stays, and the log says it.
func (k *Keeper) close(ctx context.Context, l *link, p Proto) {
	rec := l.recs[p]
	if !rec.asked {
		return
	}
	// Judged with the address of then: it may have changed.
	e, v, err := k.look(ctx, l, p, rec.ext, rec, rec.ip)
	switch {
	case v == ours, v == blind && rec.open && (rec.perm || time.Now().Before(rec.until)):
		err = l.Delete(ctx, p, rec.ext)
		if code, _ := refusal(err); code == CodeNoSuchEntry {
			err = nil
		}
	case v == blind, v == unclear, v == silent:
	case v == already && e.Desc == Desc:
		err = errNotSure
	default:
		return // gone, or of others
	}
	if err != nil {
		k.o.Log.Warn("upnp: a rule may stay on the router until it ends", "router", l.Name(), "proto", string(p), "external", rec.ext,
			"permanent", rec.perm, "err", clean(err.Error()))
		return
	}
	k.o.Log.Info("upnp: port closed on the router", "proto", string(p), "external", rec.ext)
}
