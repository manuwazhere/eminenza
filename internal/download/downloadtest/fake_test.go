package downloadtest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

func TestFakeKeepsTheContract(t *testing.T) {
	Run(t, FakeHarness)
}

// The fake says it is qBittorrent, or what its user wants, in its texts and
// in the error of a client that does not answer.
func TestFakeIdentity(t *testing.T) {
	f := &Fake{Down: true}
	if f.Label() != "qBittorrent" || f.Kind() != "qbittorrent" || f.Elsewhere() != "in un'altra categoria di qBittorrent" {
		t.Errorf("by default: %q, %q, %q", f.Label(), f.Kind(), f.Elsewhere())
	}
	f.Is = &Identity{Label: "il client di prova", Kind: "test", Elsewhere: "altrove"}
	if f.Label() != "il client di prova" || f.Kind() != "test" || f.Elsewhere() != "altrove" {
		t.Errorf("as asked: %q, %q, %q", f.Label(), f.Kind(), f.Elsewhere())
	}
	_, err := f.List(context.Background())
	if msg, ok := svcerr.Message(err); !ok || !strings.Contains(msg, "il client di prova") {
		t.Errorf("down: %q, want its name", msg)
	}
}

// Every call that comes is counted, a removal refused too; one of a dead
// service never came: not counted, not seen by During, nothing done.
func TestFakeCountsTheCallsThatCome(t *testing.T) {
	ctx := context.Background()
	h := strings.Repeat("a", 40)
	var seen []string
	dead := false
	f := &Fake{Entries: []Entry{Ours(download.Torrent{Hash: h})}, DeleteErr: errors.New("boom")}
	f.During = func(op string) { seen = append(seen, op) }
	f.Dead = func(string) bool { return dead }
	f.List(ctx)
	f.Get(ctx, h)
	f.Files(ctx, h)
	if err := f.Delete(ctx, h, true); err == nil {
		t.Error("Delete succeeded, want the failure asked")
	}
	if want := []string{"list", "get", "files", "delete"}; !slices.Equal(seen, want) || f.Calls != 4 || f.DeleteTries != 1 {
		t.Errorf("seen %v, %d calls, %d removals asked; want %v", seen, f.Calls, f.DeleteTries, want)
	}
	dead, f.DeleteErr = true, nil
	if err := f.Delete(ctx, h, true); err == nil || errors.Is(err, download.ErrNoTorrent) {
		t.Errorf("Delete of a dead service: %v", err)
	}
	if err := f.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + strings.Repeat("d", 40)}}); err == nil {
		t.Error("Add of a dead service succeeded")
	}
	if len(seen) != 4 || f.Calls != 4 || f.DeleteTries != 1 || len(f.Entries) != 1 || len(f.Added) != 0 {
		t.Errorf("a dead service was heard: seen %v, %d calls, %d removals, %+v", seen, f.Calls, f.DeleteTries, f.Entries)
	}
}

// OnAdd shapes a torrent before anyone can see it.
func TestFakeOnAdd(t *testing.T) {
	ctx := context.Background()
	at := time.Unix(1_700_000_000, 0)
	f := &Fake{OnAdd: func(e *Entry) { e.AddedAt, e.ContentPath = at, "/dl/"+e.Hash }}
	h := strings.Repeat("d", 40)
	if err := f.Add(ctx, download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + h}}); err != nil {
		t.Fatal(err)
	}
	got, err := f.Get(ctx, h)
	if err != nil || !got.AddedAt.Equal(at) || got.ContentPath != "/dl/"+h {
		t.Errorf("Get = %+v, %v; want the torrent as OnAdd made it", got, err)
	}
}

// A context over before the call: nothing is done. One that ends during it:
// the thing is done, and the caller has no answer, as over the network.
func TestFakeKeepsToTheContext(t *testing.T) {
	h := strings.Repeat("d", 40)
	add := download.AddOptions{URLs: []string{"magnet:?xt=urn:btih:" + h}}
	first, endFirst := context.WithCancel(context.Background())
	defer endFirst()
	second, endSecond := context.WithCancel(context.Background())
	defer endSecond()
	f := &Fake{During: func(string) { endFirst() }}
	if err := f.Add(first, add); !errors.Is(err, context.Canceled) || len(f.Entries) != 1 {
		t.Errorf("ended during the send: %v, %d torrents; want no answer and the torrent there", err, len(f.Entries))
	}
	if err := f.Delete(first, h, true); !errors.Is(err, context.Canceled) || len(f.Entries) != 1 || f.DeleteTries != 0 {
		t.Errorf("over before the removal: %v, %d torrents, asked %d times; want nothing done", err, len(f.Entries), f.DeleteTries)
	}
	f.During = func(string) { endSecond() }
	if err := f.Delete(second, h, true); !errors.Is(err, context.Canceled) || len(f.Entries) != 0 {
		t.Errorf("ended during the removal: %v, %d torrents; want no answer and the torrent gone", err, len(f.Entries))
	}
}
