package upnp

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"
)

// A line that shares its address among customers has only some of the ports,
// and its router does not say which: Search finds one that it opens.

const (
	searchBlocks = 8    // the ports in as many blocks, one port tried in each
	blockSize    = 8192 // of ports
	minPort      = 1024 // the first of the first block
	maxDraws     = 16   // ports drawn in a block, until one may be tried
	searchLimit  = 12 * time.Second
)

// SearchOutcome is how a search ended.
type SearchOutcome string

const (
	Found         SearchOutcome = "found"
	NoneAccepted  SearchOutcome = "none accepted"  // the router said no to every port tried
	NoAnswer      SearchOutcome = "no router"      // none found, or it stopped answering
	NotAuthorized SearchOutcome = "not authorized" // the router lets nobody open ports (606)
	Interrupted   SearchOutcome = "interrupted"    // stopped, or out of time
	// FreeHere is not of Search: no router was to be asked, and the port is one
	// that nothing uses on this machine.
	FreeHere SearchOutcome = "free here"
)

// SearchOptions are what a search works with.
type SearchOptions struct {
	UDP      bool                // UDP too must be open
	Discover Discoverer          // required
	Skip     func(port int) bool // a port not to try: taken here, say; nil: none
	Not      int                 // another one, the port of today; 0: none
	Keep     bool                // leave the rule open, in SearchResult.Held
	Limit    time.Duration       // of the whole search; 0: 12 s. The last rule may take Times.Close more to go
	Log      *slog.Logger
	Times
}

// SearchResult is what a search found.
type SearchResult struct {
	Outcome SearchOutcome
	Port    int   // Found
	Held    *Held // Found, with SearchOptions.Keep: to give to a Keeper, or to close
	Tried   int   // ports asked of a router
}

// Held is a port left open by a search, with what is needed to know its rules
// as ours.
type Held struct {
	Port int
	k    *Keeper
	l    *link
}

// Close removes the rules, within Times.Close.
func (h *Held) Close() { h.k.closeAll(context.Background(), []*link{h.l}) }

// Search asks the routers for a port at random in each block, the blocks in
// random order, until one is open as asked: in TCP, in UDP when it is needed,
// and from outside with the same number. It touches no rule that is there
// (whose), and what it opens and does not keep it closes before it returns. A
// router that does not answer, or authorizes nobody, is asked no more.
func Search(ctx context.Context, o SearchOptions) SearchResult {
	start := time.Now()
	if o.Limit == 0 {
		o.Limit = searchLimit
	}
	o.Times.defaults()
	ctx, cancel := context.WithTimeout(ctx, o.Limit)
	defer cancel()
	res, refused, err := o.search(ctx)
	attrs := []any{"outcome", string(res.Outcome), "tried", res.Tried, "took", time.Since(start).Round(time.Millisecond)}
	if res.Port != 0 {
		attrs = append(attrs, "port", res.Port)
	}
	if len(refused) > 0 {
		attrs = append(attrs, "refused", refused)
	}
	if err != nil {
		attrs = append(attrs, "err", clean(err.Error()))
	}
	level := slog.LevelInfo
	if res.Outcome != Found {
		level = slog.LevelWarn
	}
	o.Log.Log(context.Background(), level, "upnp: search of a port the router opens", attrs...)
	return res
}

// search is Search without its log; refused are the ports refused, with why.
func (o SearchOptions) search(ctx context.Context) (res SearchResult, refused []string, err error) {
	rs, err := o.Discover(ctx)
	if ctx.Err() != nil {
		return SearchResult{Outcome: Interrupted}, nil, ctx.Err()
	}
	if len(rs) == 0 {
		return SearchResult{Outcome: NoAnswer}, nil, err
	}
	denied := false
	for _, block := range rand.Perm(searchBlocks) {
		port := o.draw(block)
		if port == 0 {
			continue
		}
		res.Tried++
		k := &Keeper{o: Options{Port: port, UDP: o.UDP, Log: o.Log, Times: o.Times}, exact: true}
		for i := 0; i < len(rs); {
			l := newLink(rs[i])
			r, rerr := k.accepted(ctx, l)
			if r.opens(port) {
				res.Outcome, res.Port = Found, port
				held := &Held{Port: port, k: k, l: l}
				if o.Keep {
					res.Held = held
				} else {
					held.Close()
				}
				return res, refused, nil
			}
			if ctx.Err() != nil {
				res.Outcome = Interrupted
				return res, refused, ctx.Err()
			}
			refused = append(refused, strconv.Itoa(port)+": "+string(r.Outcome)+" "+strconv.Itoa(r.Code))
			switch {
			case r.Outcome == Silent:
				err = rerr
			case r.Code == CodeNotAuthorized:
				denied = true
			default:
				i++
				continue
			}
			rs = slices.Concat(rs[:i], rs[i+1:]) // it would say the same of any port
		}
		if len(rs) == 0 {
			res.Outcome = NoAnswer
			if denied {
				res.Outcome = NotAuthorized
			}
			return res, refused, err
		}
	}
	res.Outcome = NoneAccepted
	return res, refused, nil
}

// draw is a port of a block that may be tried, 0 when none is found.
func (o SearchOptions) draw(block int) int {
	lo := max(block*blockSize, minPort)
	for range maxDraws {
		port := lo + rand.IntN((block+1)*blockSize-lo)
		if port != o.Not && (o.Skip == nil || !o.Skip(port)) {
			return port
		}
	}
	return 0
}

// opens reports whether r is port opened by us, from outside too.
func (r Result) opens(port int) bool { return r.Outcome == Open && r.External == port }

// accepted opens the port of k on l in every protocol it needs, and returns
// the outcome of the last asked: when it is not opens, what was opened before
// is closed, also with ctx ended.
func (k *Keeper) accepted(ctx context.Context, l *link) (Result, error) {
	protos := []Proto{TCP}
	if k.o.UDP {
		protos = append(protos, UDP)
	}
	var r Result
	var err error
	for _, p := range protos {
		if r, err = k.open(ctx, l, p); !r.opens(k.o.Port) {
			k.closeAll(context.WithoutCancel(ctx), []*link{l})
			break
		}
	}
	return r, err
}
