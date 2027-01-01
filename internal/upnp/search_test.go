package upnp

import (
	"bytes"
	"context"
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"
)

// line is a router that opens only some ports; it notes the ones read.
type line struct {
	*strange
	f *igd

	mu   sync.Mutex
	read []int // of TCP, once each
}

// newLine makes one: code is the refusal of a port, 0 for a yes.
func newLine(t *testing.T, code func(p Proto, port int) int) *line {
	f := newIGD(t)
	f.service, f.any = serviceIP2, 40112 // it could give another port
	g := f.gateway(t)
	l := &line{f: f, strange: &strange{Router: g}}
	l.strange.add = func(ctx context.Context, r Rule) error {
		if c := code(r.Proto, r.External); c != 0 {
			return &Error{Action: "AddPortMapping", Code: c}
		}
		return g.Add(ctx, r)
	}
	l.strange.read = func(ctx context.Context, p Proto, external int) (Entry, error) {
		l.mu.Lock()
		if p == TCP && (len(l.read) == 0 || l.read[len(l.read)-1] != external) {
			l.read = append(l.read, external)
		}
		l.mu.Unlock()
		return g.Mapping(ctx, p, external)
	}
	return l
}

func in(lo, hi int) func(Proto, int) int {
	return func(_ Proto, port int) int {
		if port < lo || port > hi {
			return CodeConflict
		}
		return 0
	}
}

func never(Proto, int) int { return CodeConflict }

func quickSearch(t *testing.T, o SearchOptions) SearchResult {
	t.Helper()
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	o.Times.Close = 200 * time.Millisecond
	return Search(context.Background(), o)
}

// A line with only some of the ports: one of them is found, in 8 ports at
// most, each in a block of its own; the keeper renews the same rule, never
// closed, also on a router whose rules have no lease.
func TestSearchFindsAPortForTheKeeper(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		for range 10 {
			l := newLine(t, in(32768, 40959))
			l.f.permanent = permanent
			var out bytes.Buffer
			res := quickSearch(t, SearchOptions{UDP: true, Discover: only(l), Keep: true, Log: slog.New(slog.NewTextHandler(&out, nil))})
			if res.Outcome != Found || res.Port < 32768 || res.Port > 40959 || res.Held == nil || res.Tried > 8 || len(l.read) != res.Tried {
				t.Fatalf("%+v, read %v\n%s", res, l.read, out.String())
			}
			blocks := map[int]bool{}
			for _, p := range l.read {
				blocks[p/8192] = true
			}
			if len(blocks) != res.Tried {
				t.Errorf("ports %v: not one for each block", l.read)
			}
			k := Start(Options{Port: res.Port, UDP: true, Discover: only(l), Held: res.Held, Log: slog.New(slog.DiscardHandler), Times: Times{Close: 200 * time.Millisecond}})
			if st := answered(t, k); !st.TCP.is(Open, res.Port, 0) || !st.UDP.is(Open, res.Port, 0) || !st.Accepted() {
				t.Errorf("permanent %v: status = %+v", permanent, st)
			}
			if l.f.called("Delete") != 0 || len(l.f.rules) != 2 {
				t.Errorf("rules %v, calls %v", l.f.rules, l.f.calls)
			}
			stop(t, k)
			if len(l.f.rules) != 0 {
				t.Errorf("permanent %v: rules left %v", permanent, l.f.rules)
			}
		}
	}
}

// Without Keep the rule of the trial is closed; that of a keeper which runs
// stays.
func TestSearchWhileAKeeperRuns(t *testing.T) {
	l := newLine(t, func(Proto, int) int { return 0 })
	k := keep(t, false, nil, only(l))
	answered(t, k)
	res := quickSearch(t, SearchOptions{Discover: only(l), Not: port})
	if res.Outcome != Found || res.Port == port || res.Held != nil {
		t.Errorf("%+v", res)
	}
	if _, ok := l.f.rule("TCP 36001"); !ok || k.Status().TCP.Outcome != Open {
		t.Error("the port of the keeper was closed")
	}
	if _, ok := l.f.rule("TCP " + strconv.Itoa(res.Port)); ok {
		t.Error("the port of the trial is still open")
	}
}

// How a search ends without a port, and after how many; nothing is left on the
// router, and another external port (AddAny) is never asked for.
func TestSearchThatFindsNothing(t *testing.T) {
	refuse := func(code int) func(Proto, int) int { return func(Proto, int) int { return code } }
	for name, c := range map[string]struct {
		code  func(Proto, int) int
		set   func(*line)
		want  SearchOutcome
		tried int
	}{
		"refuses all":     {code: never, want: NoneAccepted, tried: 8},
		"another code":    {code: refuse(501), want: NoneAccepted, tried: 8},
		"not authorized":  {code: refuse(CodeNotAuthorized), want: NotAuthorized, tried: 1},
		"may not be read": {code: refuse(0), set: func(l *line) { l.f.refuse["GetSpecificPortMappingEntry"] = CodeNotAuthorized }, want: NotAuthorized, tried: 1},
		"silent": {code: refuse(0), set: func(l *line) {
			l.strange.read = func(context.Context, Proto, int) (Entry, error) { return Entry{}, context.DeadlineExceeded }
		}, want: NoAnswer, tried: 1},
		"TCP alone": {code: func(p Proto, _ int) int {
			if p == UDP {
				return CodeConflict
			}
			return 0
		}, want: NoneAccepted, tried: 8},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLine(t, c.code)
			if c.set != nil {
				c.set(l)
			}
			if res := quickSearch(t, SearchOptions{UDP: true, Discover: only(l), Keep: true}); res != (SearchResult{Outcome: c.want, Tried: c.tried}) {
				t.Errorf("%+v, want %s after %d", res, c.want, c.tried)
			}
			if len(l.f.rules) != 0 || l.f.called("AddAny") != 0 {
				t.Errorf("rules %v, calls %v", l.f.rules, l.f.calls)
			}
		})
	}
	none := func(context.Context) ([]Router, error) { return nil, nil }
	if res := quickSearch(t, SearchOptions{Discover: none}); res != (SearchResult{Outcome: NoAnswer}) {
		t.Errorf("no router: %+v", res)
	}
}

// A rule that is there is never written over nor removed, not even one that
// comes to us: the search goes on to the next block.
func TestSearchLeavesTheRulesOfOthers(t *testing.T) {
	for name, e := range map[string]Entry{
		"another device": {"192.0.2.7", 5000, true, "PlayStation", 0},
		"to us, by hand": {"127.0.0.1", 0, true, "torrent", 0},
		"in doubt":       {"nas.lan", 5000, true, Desc, time.Minute},
	} {
		l := newLine(t, func(Proto, int) int { return 0 })
		read := l.strange.read
		l.strange.read = func(ctx context.Context, p Proto, external int) (Entry, error) {
			if external/8192 == 3 {
				return read(ctx, p, external)
			}
			read(ctx, p, external)
			e := e
			if e.Port == 0 {
				e.Port = external
			}
			return e, nil
		}
		res := quickSearch(t, SearchOptions{Discover: only(l)})
		if res.Outcome != Found || res.Port/8192 != 3 || l.f.called("Add") != 1 || l.f.called("Delete") != 1 {
			t.Errorf("%s: %+v, calls %v", name, res, l.f.calls)
		}
	}
}

// The ports not to try are never asked of the router.
func TestSearchSkips(t *testing.T) {
	l := newLine(t, never)
	low := func(port int) bool { return port < 57344 }
	if res := quickSearch(t, SearchOptions{Discover: only(l), Skip: low}); res.Outcome != NoneAccepted || res.Tried != 1 || l.read[0] < 57344 {
		t.Errorf("%+v, read %v", res, l.read)
	}
	o := SearchOptions{Not: 2000, Skip: func(port int) bool { return port != 2000 && port != 2001 }}
	for range 100 {
		if p := o.draw(0); p == 2000 {
			t.Fatal("the port of today was drawn")
		}
	}
	for block := range searchBlocks {
		for range 200 {
			if p := (SearchOptions{}).draw(block); p < 1024 || p > 65535 || p/8192 != block {
				t.Fatalf("block %d: %d", block, p)
			}
		}
	}
}

// Stopped, or out of time, while the router has a request: the rule may be
// there, and goes; the search ends in the time of a close.
func TestSearchInterrupted(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		l := newLine(t, func(Proto, int) int { return 0 })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		add := l.strange.add
		l.strange.add = func(ctx context.Context, r Rule) error {
			if err := add(ctx, r); err != nil {
				return err
			}
			if stopped {
				cancel()
			}
			<-ctx.Done()
			return ctx.Err()
		}
		o := SearchOptions{Discover: only(l), Log: slog.New(slog.DiscardHandler), Times: Times{Close: 200 * time.Millisecond}}
		if !stopped {
			o.Limit = 100 * time.Millisecond
		}
		start := time.Now()
		if res := Search(ctx, o); res != (SearchResult{Outcome: Interrupted, Tried: 1}) {
			t.Errorf("stopped %v: %+v", stopped, res)
		}
		if d := time.Since(start); d > time.Second || len(l.f.rules) != 0 {
			t.Errorf("stopped %v: %v, rules left %v", stopped, d, l.f.rules)
		}
	}
}

// Which outcomes keep a port, and which bring a search of another.
func TestAcceptedAndRejected(t *testing.T) {
	open, other := Result{Outcome: Open, External: port}, Result{Outcome: Open, External: 40112}
	no := func(code int) Result { return Result{Outcome: Refused, Code: code} }
	for _, c := range []struct {
		st       Status
		yes, bad bool
	}{
		{Status{State: Answered, TCP: open}, true, false},
		{Status{State: Answered, TCP: open, UDP: open}, true, false},
		{Status{State: Answered, TCP: Result{Outcome: Already}, UDP: open}, true, false},
		{Status{State: Answered, TCP: open, UDP: no(718)}, false, true},
		{Status{State: Answered, TCP: open, UDP: Result{Outcome: Silent}}, false, false},
		{Status{State: Answered, TCP: other}, false, true},
		{Status{State: Answered, TCP: no(718)}, false, true},
		{Status{State: Answered, TCP: no(CodeTaken)}, false, true},
		{Status{State: Answered, TCP: no(606)}, false, false},
		{Status{State: Answered, TCP: no(0)}, false, false},
		{Status{State: Answered, TCP: Result{Outcome: Missing}}, false, false},
		{Status{State: NoRouter}, false, false},
		{Status{State: Gone}, false, false},
		{Status{State: Searching}, false, false},
	} {
		c.st.Port = port
		if c.st.Accepted() != c.yes || c.st.Rejected() != c.bad {
			t.Errorf("%+v: accepted %v, rejected %v", c.st, c.st.Accepted(), c.st.Rejected())
		}
	}
}
