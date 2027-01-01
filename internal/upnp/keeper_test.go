package upnp

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const port = 36001

// keep starts a keeper with the routers given, on short times.
func keep(t *testing.T, udp bool, log *slog.Logger, find Discoverer) *Keeper {
	t.Helper()
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	k := Start(Options{Port: port, UDP: udp, Discover: find, Log: log,
		Times: Times{Renew: 20 * time.Millisecond, Retry: 20 * time.Millisecond, Close: 200 * time.Millisecond}})
	t.Cleanup(func() { stop(t, k) })
	return k
}

func (f *igd) find(t *testing.T) Discoverer {
	g := f.gateway(t)
	return func(context.Context) ([]Router, error) { return []Router{g}, nil }
}

func stop(t *testing.T, k *Keeper) time.Duration {
	t.Helper()
	start := time.Now()
	k.Stop()
	select {
	case <-k.Ended():
	case <-time.After(2 * time.Second):
		t.Fatal("the keeper does not end")
	}
	return time.Since(start)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

func answered(t *testing.T, k *Keeper) Status {
	t.Helper()
	eventually(t, "an answer", func() bool { return k.Status().State == Answered })
	return k.Status()
}

// open checks a result, whatever its time.
func (r Result) is(o Outcome, external, code int) bool {
	return r.Outcome == o && r.External == external && r.Code == code && r.At.IsZero() == (o != Open)
}

func TestOpensRenewsAndRemoves(t *testing.T) {
	f := newIGD(t)
	theirs := Entry{"127.0.0.1", 80, true, "web", 0}
	f.rules["TCP 80"] = theirs
	k := keep(t, true, nil, f.find(t))
	st := answered(t, k)
	if st.Port != port || !st.TCP.is(Open, port, 0) || !st.UDP.is(Open, port, 0) {
		t.Fatalf("status = %+v", st)
	}
	eventually(t, "a renewal", func() bool { return f.called("AddPortMapping TCP 36001") > 2 })
	if now := k.Status(); now != st {
		t.Errorf("a renewal changed the status: %+v, was %+v", now, st)
	}
	f.with(func() {
		if f.rules["TCP 36001"] != (Entry{"127.0.0.1", port, true, Desc, time.Hour}) || f.leases["TCP 36001"] != "3600" {
			t.Errorf("rule %+v, lease %s", f.rules["TCP 36001"], f.leases["TCP 36001"])
		}
	})
	stop(t, k)
	if len(f.rules) != 1 || f.rules["TCP 80"] != theirs {
		t.Errorf("rules left = %v", f.rules)
	}
}

func TestTCPAloneAndPermanentRules(t *testing.T) {
	f := newIGD(t)
	f.permanent = true
	k := keep(t, false, nil, f.find(t))
	if st := answered(t, k); !st.TCP.is(Open, port, 0) || st.UDP != (Result{}) {
		t.Errorf("status = %+v", st)
	}
	f.with(func() {
		if f.leases["TCP 36001"] != "0" {
			t.Errorf("lease = %q", f.leases["TCP 36001"])
		}
	})
	stop(t, k)
	if len(f.rules) != 0 || f.called("AddPortMapping UDP") != 0 {
		t.Errorf("rules %v, calls %v", f.rules, f.calls)
	}
}

// The rules of others are read and left: never written over, renewed or
// removed.
func TestRulesOfOthersAreNotTouched(t *testing.T) {
	for name, c := range map[string]struct {
		rule Entry
		out  Outcome
		code int
	}{
		"another device":           {Entry{"192.0.2.7", port, true, "PlayStation", 0}, Refused, CodeConflict},
		"another device, our name": {Entry{"192.0.2.7", port, true, Desc, 0}, Refused, CodeConflict},
		"to us, by hand":           {Entry{"127.0.0.1", port, true, "torrent", 0}, Already, 0},
		"to us, our name, by hand": {Entry{"127.0.0.1", port, true, Desc, 0}, Already, 0},
		"to us, our name, a day":   {Entry{"127.0.0.1", port, true, Desc, 24 * time.Hour}, Already, 0},
		"to us, latin1":            {Entry{"127.0.0.1", port, true, "Citt\xe0", 0}, Already, 0},
		"another port, a bare &":   {Entry{"127.0.0.1", 80, true, "Tom & Jerry", 0}, Refused, CodeOtherRule},
		"the name of a device":     {Entry{"nas.lan", port, true, "torrent", 0}, Refused, CodeTaken},
		"its name and ours":        {Entry{"nas.lan", port, true, Desc, time.Minute}, Refused, CodeTaken},
		"to us, off":               {Entry{"127.0.0.1", port, false, "torrent", 0}, Refused, CodeOtherRule},
		"to us, another port":      {Entry{"127.0.0.1", 80, true, "web", 0}, Refused, CodeOtherRule},
	} {
		t.Run(name, func(t *testing.T) {
			f := newIGD(t)
			f.service, f.any = serviceIP2, 40112 // not even another port
			f.rules["TCP 36001"], f.rules["UDP 36001"] = c.rule, c.rule
			k := keep(t, true, nil, f.find(t))
			if st := answered(t, k); !st.TCP.is(c.out, 0, c.code) || !st.UDP.is(c.out, 0, c.code) {
				t.Errorf("status = %+v", st)
			}
			eventually(t, "another round", func() bool { return f.called("GetSpecific") > 4 })
			stop(t, k)
			if f.rules["TCP 36001"] != c.rule || f.rules["UDP 36001"] != c.rule || len(f.rules) != 2 || f.called("Add")+f.called("Delete") != 0 {
				t.Errorf("rules %v, calls %v", f.rules, f.calls)
			}
		})
	}
}

// Ours became of another while the app ran (the lease ended): it stays.
func TestARuleTakenMeanwhileIsNotRemoved(t *testing.T) {
	f := newIGD(t)
	k := Start(Options{Port: port, Discover: f.find(t), Log: slog.New(slog.DiscardHandler), Times: Times{Renew: time.Hour}})
	answered(t, k)
	other := Entry{"192.0.2.7", port, true, "PlayStation", 0}
	f.with(func() { f.rules["TCP 36001"] = other })
	stop(t, k)
	if f.rules["TCP 36001"] != other || f.called("Delete") != 0 {
		t.Errorf("rules %v, calls %v", f.rules, f.calls)
	}
}

// One of ours, left by a run that died, is renewed and removed at the end.
// So is one whose description the router has changed.
func TestOurRulesAreKnown(t *testing.T) {
	f := newIGD(t)
	f.rules["TCP 36001"] = Entry{"127.0.0.1", port, true, Desc, 9 * time.Second}
	k := keep(t, false, nil, f.find(t))
	if st := answered(t, k); !st.TCP.is(Open, port, 0) {
		t.Errorf("status = %+v", st)
	}
	f.with(func() { f.rename = "EMINENZA (upnp)" })
	eventually(t, "the other name", func() bool { e, _ := f.rule("TCP 36001"); return e.Desc != Desc })
	n := f.called("Add")
	eventually(t, "renewals", func() bool { return f.called("Add") > n+2 })
	if st := k.Status(); st.TCP.Outcome != Open {
		t.Errorf("status = %+v", st)
	}
	stop(t, k)
	if len(f.rules) != 0 {
		t.Errorf("rules left = %v", f.rules)
	}
}

// A router that cannot read a rule is asked all the same: its 718 is the
// conflict.
func TestRouterThatCannotRead(t *testing.T) {
	f := newIGD(t)
	f.refuse["GetSpecificPortMappingEntry"] = 401
	f.rules["UDP 36001"] = Entry{"192.0.2.7", port, true, "PlayStation", 0}
	k := keep(t, true, nil, f.find(t))
	if st := answered(t, k); !st.TCP.is(Open, port, 0) || st.UDP != (Result{Outcome: Refused, Code: CodeConflict, Unread: true}) {
		t.Errorf("status = %+v", st)
	}
	stop(t, k)
	if len(f.rules) != 1 || f.called("DeletePortMapping UDP") != 0 {
		t.Errorf("rules %v, calls %v", f.rules, f.calls)
	}
}

// Another port only from IGD:2, and only for a refusal that is neither a
// conflict nor a permission.
func TestAnotherPort(t *testing.T) {
	for _, c := range []struct {
		service string
		code    int
		want    Result
	}{
		{serviceIP2, 501, Result{Outcome: Open, External: 40112}},
		{serviceIP2, CodeNotAuthorized, Result{Outcome: Refused, Code: CodeNotAuthorized}},
		{serviceIP2, CodeConflict, Result{Outcome: Refused, Code: CodeConflict}},
		{serviceIP1, 501, Result{Outcome: Refused, Code: 501}},
	} {
		f := newIGD(t)
		f.service, f.any = c.service, 40112
		f.refuse["AddPortMapping"] = c.code
		k := keep(t, false, nil, f.find(t))
		if st := answered(t, k); !st.TCP.is(c.want.Outcome, c.want.External, c.want.Code) {
			t.Errorf("%s %d: %+v", c.service, c.code, st)
		}
		if c.want.Outcome == Open {
			// The next one gets another port still: the one before goes.
			f.with(func() { f.any = 40113 })
			eventually(t, "the new port", func() bool { return k.Status().TCP.External == 40113 })
			if _, ok := f.rule("TCP 40112"); ok {
				t.Error("the port of before is still open")
			}
		}
		stop(t, k)
		if len(f.rules) != 0 {
			t.Errorf("%s %d: rules left %v", c.service, c.code, f.rules)
		}
	}
}

// The router goes and comes back, without its rules: opened again, and the log
// has a line for each change, not for each round.
func TestRouterGoesAndComesBack(t *testing.T) {
	f := newIGD(t)
	var mu sync.Mutex
	gone := true
	setGone := func(v bool) { mu.Lock(); gone = v; mu.Unlock() }
	g := f.gateway(t)
	g.http.Timeout = 30 * time.Millisecond
	searches := 0
	var out syncBuffer
	find := func(context.Context) ([]Router, error) {
		mu.Lock()
		defer mu.Unlock()
		searches++
		if gone {
			return nil, nil
		}
		return []Router{g}, nil
	}
	k := Start(Options{Port: port, Discover: find, Log: slog.New(slog.NewTextHandler(&out, nil)),
		Times: Times{Renew: 20 * time.Millisecond, Retry: 20 * time.Millisecond, Close: 200 * time.Millisecond, Hold: time.Millisecond}})
	t.Cleanup(func() { stop(t, k) })
	if st := k.Status(); st.State != Searching && st.State != NoRouter {
		t.Errorf("at the start: %+v", st)
	}
	none := func(s State) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return searches > 3 && k.Status().State == s }
	}
	eventually(t, "no router", none(NoRouter))
	setGone(false)
	first := answered(t, k)
	setGone(true)
	f.with(func() { f.hang, f.rules = true, map[string]Entry{} })
	mu.Lock()
	searches = 0
	mu.Unlock()
	eventually(t, "the router gone", none(Gone))
	setGone(false)
	f.with(func() { f.hang = false })
	if st := answered(t, k); !st.TCP.At.After(first.TCP.At) {
		t.Errorf("opened again at %v, first at %v", st.TCP.At, first.TCP.At)
	}
	stop(t, k)
	log := out.String()
	if a, b, c := strings.Count(log, "no router answers"), strings.Count(log, "no longer answers"), strings.Count(log, "the port on the router"); a != 1 || b != 1 || c != 2 {
		t.Errorf("lines: %d, %d and %d, want 1, 1 and 2:\n%s", a, b, c, log)
	}
}

// Stopped while it searches, or with the router silent: it ends in its time.
func TestStopIsShort(t *testing.T) {
	k := keep(t, false, nil, func(ctx context.Context) ([]Router, error) { <-ctx.Done(); return nil, ctx.Err() })
	if st := k.Status(); st != (Status{State: Searching, Port: port}) {
		t.Errorf("status = %+v", st)
	}
	if d := stop(t, k); d > 100*time.Millisecond {
		t.Errorf("stopped in %v while searching", d)
	}
	f := newIGD(t)
	k = keep(t, true, nil, f.find(t))
	answered(t, k)
	f.with(func() { f.hang = true })
	if d := stop(t, k); d > 600*time.Millisecond {
		t.Errorf("stopped in %v with the router silent", d)
	}
}

// A second router when the first refuses.
func TestTheRouterThatOpens(t *testing.T) {
	a, b := newIGD(t), newIGD(t)
	a.refuse["AddPortMapping"] = CodeNotAuthorized
	ga, gb := named{a.gateway(t), "a"}, named{b.gateway(t), "b"}
	k := keep(t, true, nil, func(context.Context) ([]Router, error) { return []Router{ga, gb}, nil })
	if st := answered(t, k); !st.TCP.is(Open, port, 0) || !st.UDP.is(Open, port, 0) || a.called("AddPortMapping UDP") != 0 {
		t.Errorf("status = %+v", st)
	}
	stop(t, k)
	if len(b.rules) != 0 {
		t.Errorf("rules left = %v", b.rules)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// named is a router with a name of its own: here they are all on 127.0.0.1.
type named struct {
	Router
	name string
}

func (n named) Name() string { return n.name }

// strange is a router with calls that go as a test says.
type strange struct {
	Router
	ip   func() string
	add  func(ctx context.Context, r Rule) error
	read func(ctx context.Context, p Proto, external int) (Entry, error)
}

func (s *strange) LocalIP() (string, error) {
	if s.ip != nil {
		return s.ip(), nil
	}
	return s.Router.LocalIP()
}

func (s *strange) Add(ctx context.Context, r Rule) error {
	if s.add != nil {
		return s.add(ctx, r)
	}
	return s.Router.Add(ctx, r)
}

func (s *strange) Mapping(ctx context.Context, p Proto, external int) (Entry, error) {
	if s.read != nil {
		return s.read(ctx, p, external)
	}
	return s.Router.Mapping(ctx, p, external)
}

func only(r Router) Discoverer {
	return func(context.Context) ([]Router, error) { return []Router{r}, nil }
}

// Every line of the judgement on a rule.
func TestWhose(t *testing.T) {
	const ip, old = "192.0.2.2", "192.0.2.9"
	code := func(c int) error { return &Error{Code: c} }
	reads := record{reads: true}
	asked := record{reads: true, asked: true, ip: ip}
	opened := record{reads: true, asked: true, open: true, ip: ip}
	perm := opened
	perm.perm = true
	renamed := opened
	renamed.seen = Entry{ip, port, true, "EMI", 2 * time.Hour}
	named := opened
	named.seen = Entry{"pc.lan", port, true, Desc, time.Hour}
	moved := opened
	moved.ip = old
	for name, c := range map[string]struct {
		e    Entry
		err  error
		rec  record
		want verdict
	}{
		"no answer":                         {Entry{}, context.DeadlineExceeded, reads, silent},
		"no rule":                           {Entry{}, code(714), record{}, free},
		"no such action":                    {Entry{}, code(401), record{}, blind},
		"it failed":                         {Entry{}, code(501), record{}, blind},
		"not implemented":                   {Entry{}, code(602), record{}, blind},
		"no such action, and it was there":  {Entry{}, code(401), reads, unclear},
		"another code":                      {Entry{}, code(606), record{}, unclear},
		"not understood":                    {Entry{}, ErrAnswer, record{}, unclear},
		"left by a run that died":           {Entry{ip, port, true, Desc, time.Minute}, nil, reads, ours},
		"our name, permanent":               {Entry{ip, port, true, Desc, 0}, nil, reads, already},
		"our name, too long":                {Entry{ip, port, true, Desc, 2 * time.Hour}, nil, reads, already},
		"another name":                      {Entry{ip, port, true, "x", time.Minute}, nil, reads, already},
		"off":                               {Entry{ip, port, false, "x", 0}, nil, reads, otherRule},
		"another port":                      {Entry{ip, 80, true, Desc, time.Minute}, nil, opened, otherRule},
		"another device":                    {Entry{old, port, true, Desc, time.Minute}, nil, opened, foreign},
		"a name for a device":               {Entry{"pc.lan", port, true, Desc, time.Minute}, nil, opened, taken},
		"opened":                            {Entry{ip, port, true, Desc, time.Minute}, nil, opened, ours},
		"opened, now permanent":             {Entry{ip, port, true, Desc, 0}, nil, opened, already},
		"opened permanent":                  {Entry{ip, port, true, Desc, 0}, nil, perm, ours},
		"opened, now of another name":       {Entry{ip, port, true, "x", time.Minute}, nil, opened, already},
		"opened, renamed by the router":     {Entry{ip, port, true, "EMI", 90 * time.Minute}, nil, renamed, ours},
		"opened, the device by name":        {Entry{"pc.lan", port, true, Desc, time.Minute}, nil, named, ours},
		"opened, to the address of before":  {Entry{old, port, true, Desc, time.Minute}, nil, moved, oursOld},
		"to the address of before, another": {Entry{old, port, true, "x", time.Minute}, nil, moved, foreign},
		"asked, no answer":                  {Entry{ip, port, true, Desc, time.Minute}, nil, asked, ours},
		"asked, no answer, permanent":       {Entry{ip, port, true, Desc, 0}, nil, asked, already},
	} {
		if got := whose(c.e, c.err, c.rec, ip, port); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// An answer to the reading that is not understood: nothing is asked, whatever
// the rule is.
func TestReadingNotUnderstood(t *testing.T) {
	for _, body := range []string{"", "<html>", "<Envelope><Body/></Envelope>", "<Envelope><NewInternalPort>x</NewInternalPort></Envelope>"} {
		f := newIGD(t)
		f.says["GetSpecificPortMappingEntry"] = body
		k := keep(t, true, nil, f.find(t))
		if st := answered(t, k); !st.TCP.is(Refused, 0, 0) || !st.UDP.is(Refused, 0, 0) {
			t.Errorf("%q: status = %+v", body, st)
		}
		stop(t, k)
		if f.called("Add")+f.called("Delete") != 0 {
			t.Errorf("%q: calls %v", body, f.calls)
		}
	}
}

// Stopped while the first request waits: the rule may be there, and goes.
func TestStopDuringTheFirstRequest(t *testing.T) {
	f := newIGD(t)
	g := f.gateway(t)
	done := make(chan struct{})
	r := &strange{Router: g, add: func(ctx context.Context, x Rule) error {
		if err := g.Add(ctx, x); err != nil {
			return err
		}
		close(done)
		<-ctx.Done()
		return ctx.Err()
	}}
	k := keep(t, false, nil, only(r))
	<-done
	stop(t, k)
	if len(f.rules) != 0 {
		t.Errorf("rules left = %v", f.rules)
	}
}

// Our address changed: the rule of before is known, and made again, also one
// without a lease.
func TestOurAddressChanged(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		f := newIGD(t)
		f.permanent = permanent
		var ip atomic.Value
		ip.Store("127.0.0.1")
		k := keep(t, false, nil, only(&strange{Router: f.gateway(t), ip: func() string { return ip.Load().(string) }}))
		answered(t, k)
		ip.Store("127.0.0.9")
		eventually(t, "the new address", func() bool { e, _ := f.rule("TCP 36001"); return e.Client == "127.0.0.9" })
		n := f.called("Get")
		eventually(t, "another round", func() bool { return f.called("Get") > n+3 })
		if st := k.Status(); st.TCP.Outcome != Open {
			t.Errorf("status = %+v", st)
		}
		stop(t, k)
		if len(f.rules) != 0 {
			t.Errorf("rules left = %v", f.rules)
		}
	}
}

// The address of the calls changed: errors that are not UPnP bring a search.
func TestControlAddressChanged(t *testing.T) {
	f := newIGD(t)
	var searches atomic.Int32
	g := f.gateway(t)
	k := keep(t, false, nil, func(context.Context) ([]Router, error) {
		c := *g
		if searches.Add(1) == 1 {
			c.control += "-old"
		}
		return []Router{&c}, nil
	})
	eventually(t, "the port", func() bool { return k.Status().TCP.Outcome == Open })
	n := searches.Load()
	calls := f.called("Add")
	eventually(t, "renewals", func() bool { return f.called("Add") > calls+2 })
	if searches.Load() != n {
		t.Error("searched again with a router that answers")
	}
}

// Silent for UDP alone: TCP is told, and removed.
func TestUDPSilent(t *testing.T) {
	f := newIGD(t)
	g := f.gateway(t)
	k := keep(t, true, nil, only(&strange{Router: g, read: func(ctx context.Context, p Proto, external int) (Entry, error) {
		if p == UDP {
			return Entry{}, context.DeadlineExceeded
		}
		return g.Mapping(ctx, p, external)
	}}))
	if st := answered(t, k); !st.TCP.is(Open, port, 0) || !st.UDP.is(Silent, 0, 0) {
		t.Errorf("status = %+v", st)
	}
	stop(t, k)
	if len(f.rules) != 0 || f.called("AddPortMapping UDP") != 0 {
		t.Errorf("rules %v, calls %v", f.rules, f.calls)
	}
}

// A renewal that fails, for whatever reason, does not close the port before
// its hour ends.
func TestRenewalThatFails(t *testing.T) {
	for name, fail := range map[string]func(f *igd){
		"a code":         func(f *igd) { f.refuse["AddPortMapping"] = 501 },
		"not understood": func(f *igd) { f.says["GetSpecificPortMappingEntry"] = "<html>" },
		"cannot tell":    func(f *igd) { f.refuse["GetSpecificPortMappingEntry"] = 401 },
	} {
		f := newIGD(t)
		k := keep(t, true, nil, f.find(t))
		st := answered(t, k)
		f.with(func() { fail(f) })
		n := f.called("Get")
		eventually(t, "other rounds", func() bool { return f.called("Get") > n+6 })
		if now := k.Status(); now != st {
			t.Errorf("%s: %+v, was %+v", name, now, st)
		}
		stop(t, k)
		// Read, it goes; not read, it stays and ends by itself.
		if left := name != "a code"; (len(f.rules) != 0) != left || left && f.called("Delete") != 0 {
			t.Errorf("%s: rules %v, calls %v", name, f.rules, f.calls)
		}
	}
}

// A router that says yes is read again: no rule, or one of another, is not a
// port opened.
func TestYesWithoutARule(t *testing.T) {
	other := Entry{"192.0.2.7", port, true, "PlayStation", 0}
	for name, c := range map[string]struct {
		does func(f *igd)
		out  Outcome
		code int
	}{
		"nothing":    {func(*igd) {}, Missing, 0},
		"of another": {func(f *igd) { f.rules["TCP 36001"] = other }, Refused, CodeConflict},
	} {
		f := newIGD(t)
		k := keep(t, false, nil, only(&strange{Router: f.gateway(t), add: func(context.Context, Rule) error { f.with(func() { c.does(f) }); return nil }}))
		if st := answered(t, k); !st.TCP.is(c.out, 0, c.code) {
			t.Errorf("%s: status = %+v", name, st)
		}
		stop(t, k)
		if f.called("Delete") != 0 {
			t.Errorf("%s: calls %v", name, f.calls)
		}
	}
}

// A router that keeps the leases and does not tell them: ours is known while
// this process runs.
func TestLeaseNotTold(t *testing.T) {
	f := newIGD(t)
	f.noLease = true
	k := keep(t, false, nil, f.find(t))
	answered(t, k)
	eventually(t, "renewals", func() bool { return f.called("Add") > 3 })
	stop(t, k)
	if len(f.rules) != 0 {
		t.Errorf("rules left = %v", f.rules)
	}
}

// From a router to another: what was opened on the first goes from there, and
// a rule of the user on the second is not taken for it.
func TestAnotherRouter(t *testing.T) {
	a, b := newIGD(t), newIGD(t)
	a.permanent = true
	theirs := Entry{"127.0.0.1", port, true, Desc, 0}
	b.rules["TCP 36001"] = theirs
	ga, gb := a.gateway(t), named{b.gateway(t), "b"}
	var second atomic.Bool
	first := named{&strange{Router: ga, read: func(ctx context.Context, p Proto, external int) (Entry, error) {
		if second.Load() && a.called("silent") == 0 {
			a.with(func() { a.calls = append(a.calls, "silent") })
			return Entry{}, context.DeadlineExceeded // once: then it closes
		}
		return ga.Mapping(ctx, p, external)
	}}, "a"}
	k := keep(t, false, nil, func(context.Context) ([]Router, error) {
		if second.Load() {
			return []Router{gb}, nil
		}
		return []Router{first}, nil
	})
	answered(t, k)
	second.Store(true)
	eventually(t, "the second", func() bool { return k.Status().TCP.Outcome == Already })
	if _, ok := a.rule("TCP 36001"); ok {
		t.Error("the rule is still on the first router")
	}
	stop(t, k)
	if b.rules["TCP 36001"] != theirs || b.called("Add")+b.called("Delete") != 0 {
		t.Errorf("rules %v, calls %v", b.rules, b.calls)
	}
}

// A 718 on a port the router had just called free is not of another device;
// with a rule nothing is said of it, and with no way to read it that is said.
func TestAConflictOnAFreePort(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*igd)
		free bool
		code int
	}{
		"free":           {func(f *igd) { f.refuse["AddPortMapping"] = CodeConflict }, true, CodeConflict},
		"of another":     {func(f *igd) { f.rules["TCP 36001"] = Entry{"192.0.2.7", port, true, "PlayStation", 0} }, false, CodeConflict},
		"cannot read":    {func(f *igd) { f.refuse["GetSpecificPortMappingEntry"], f.refuse["AddPortMapping"] = 401, CodeConflict }, false, CodeConflict},
		"not a conflict": {func(f *igd) { f.refuse["AddPortMapping"] = CodeNotAuthorized }, false, CodeNotAuthorized},
	} {
		t.Run(name, func(t *testing.T) {
			f := newIGD(t)
			c.set(f)
			if st := answered(t, keep(t, false, nil, f.find(t))); st.TCP != (Result{Outcome: Refused, Code: c.code, Free: c.free, Unread: name == "cannot read"}) {
				t.Errorf("status = %+v", st)
			}
		})
	}
}
