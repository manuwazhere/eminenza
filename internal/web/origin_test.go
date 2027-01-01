package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// fakeOrigins answers the origins of a grab by its hash.
type fakeOrigins struct {
	names map[string][]string
	err   error
	asked []int64
}

func (f *fakeOrigins) GrabOrigins(_ context.Context, g store.Grab) ([]string, error) {
	f.asked = append(f.asked, g.ID)
	return f.names[g.InfoHash], f.err
}

func newOriginEnv(t *testing.T, o *fakeOrigins) (*env, *cancelClient) {
	t.Helper()
	client := &cancelClient{torrents: map[string]download.Torrent{}}
	e := newEnvWith(t, func(opt *Options) {
		opt.Canceller = &requests.Service{Store: opt.Store, Torrents: client, SavePath: "/downloads", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		opt.Origins = o
	})
	return e, client
}

// handSub is the line under the title of the hand row, as the page writes it.
func handSub(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `<span class="reltitle">`+handTitle)
	if i < 0 {
		t.Fatalf("no hand row:\n%s", page)
	}
	row := page[i:]
	row = row[strings.Index(row, `<span class="sub">`):]
	return row[:strings.Index(row, "</span>")+len("</span>")]
}

// The row of a torrent added by hand says «Origine» with every indexer its
// trackers, comment or source name, even with no search (message 485, A);
// the old grab, not by hand, is not asked.
func TestHandRowSaysItsOrigin(t *testing.T) {
	o := &fakeOrigins{names: map[string][]string{hash40("c"): {"Isola", "Altro"}}}
	e, client := newOriginEnv(t, o)
	rp := e.handReplacing(client, false)
	page := body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))
	if got, want := handSub(t, page), `<span class="sub">torrent importato a mano · Origine: Isola, Altro</span>`; got != want {
		t.Errorf("hand row = %q, want %q", got, want)
	}
	for _, id := range o.asked {
		if id != rp.new.ID {
			t.Errorf("origin asked for grab %d, not by hand", id)
		}
	}
}

// No indexer found, or the origin not read: the row stays as before.
func TestHandRowWithoutOrigin(t *testing.T) {
	for name, o := range map[string]*fakeOrigins{"none": {}, "error": {err: errors.New("database closed")}} {
		t.Run(name, func(t *testing.T) {
			e, client := newOriginEnv(t, o)
			rp := e.handReplacing(client, false)
			page := body(e.get(fmt.Sprintf("/richieste/%d/release", rp.r.ID)))
			if got := handSub(t, page); got != `<span class="sub">torrent importato a mano</span>` {
				t.Errorf("hand row = %q", got)
			}
		})
	}
}
