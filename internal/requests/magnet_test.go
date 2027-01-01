package requests

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// GrabMagnet: btih only from a full 40-digit hash taken as v1, btmh only
// from a full v2 in ExtraHashes, nothing from a hash cut short.
func TestGrabMagnet(t *testing.T) {
	t.Parallel()
	v1 := strings.Repeat("ab", 20)
	v2 := strings.Repeat("cd", 32)
	for _, c := range []struct {
		name string
		g    store.Grab
		want string
		err  bool
	}{
		{"v1", store.Grab{InfoHash: strings.ToUpper(v1), Title: "Il Nome.Della Rosa&1986"},
			"magnet:?xt=urn:btih:" + v1 + "&dn=Il+Nome.Della+Rosa%261986", false},
		{"hybrid", store.Grab{InfoHash: v1, ExtraHashes: []string{v2, v2[:40]}, Title: "Rosa"},
			"magnet:?xt=urn:btih:" + v1 + "&xt=urn:btmh:1220" + v2 + "&dn=Rosa", false},
		{"v2 only", store.Grab{InfoHash: v2[:40], ExtraHashes: []string{v2}, Title: "Rosa"},
			"magnet:?xt=urn:btmh:1220" + v2 + "&dn=Rosa", false},
		// The limit: a v2 cut to 40 digits with no full v2 saved looks like a v1.
		{"v2 cut, no full v2", store.Grab{InfoHash: v2[:40], Title: "Rosa"},
			"magnet:?xt=urn:btih:" + v2[:40] + "&dn=Rosa", false},
		{"cut short", store.Grab{InfoHash: v1[:32], ExtraHashes: []string{v2[:40]}, Title: "Rosa"}, "", true},
		{"not hex", store.Grab{InfoHash: strings.Repeat("z", 40), Title: "Rosa"}, "", true},
		{"none", store.Grab{Title: "Rosa"}, "", true},
	} {
		got, err := GrabMagnet(c.g)
		if c.err {
			if !errors.Is(err, ErrNoMagnet) || got != "" {
				t.Errorf("%s: %q, %v: want ErrNoMagnet", c.name, got, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v\nwant %q", c.name, got, err, c.want)
		}
		if h, err := indexer.MagnetHashes(got); err != nil || h.Primary() != strings.ToLower(c.g.InfoHash) {
			t.Errorf("%s: hashes of %q = %+v, %v: want the grab's", c.name, got, h, err)
		}
	}
}

// addRecorder records the magnet links a downloader is asked to add.
type addRecorder struct {
	Torrents
	mu   *sync.Mutex
	urls *[]string
}

func (a addRecorder) Add(ctx context.Context, opts download.AddOptions) error {
	a.mu.Lock()
	*a.urls = append(*a.urls, opts.URLs...)
	a.mu.Unlock()
	return a.Torrents.Add(ctx, opts)
}

// handOldEnv is a movie whose torrent added by hand (old, gone from the
// client, nothing imported) was replaced by another torrent, now in the
// library (n).
func handOldEnv(t *testing.T) (*adoptEnv, store.Grab, store.Grab, *[]string) {
	t.Helper()
	ctx := context.Background()
	e := newAdoptEnv(t)
	h := strings.Repeat("ab", 20)
	old, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: "adopted:" + h, InfoHash: h, Title: "Il.Nome.Della.Rosa.1986.1080p.ITA", Method: MethodAdopted})
	if err != nil {
		t.Fatal(err)
	}
	old.State, old.Note = store.GrabReplaced, "sostituito a mano"
	if err := e.st.UpdateGrab(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err := discardGrab(ctx, e.st, old, "test"); err != nil {
		t.Fatal(err)
	}
	nh := strings.Repeat("cd", 20)
	n, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: "nuova", InfoHash: nh, Title: newerName, Method: MethodManual})
	if err != nil {
		t.Fatal(err)
	}
	n.State = store.GrabImported
	if err := e.st.UpdateGrab(ctx, n); err != nil {
		t.Fatal(err)
	}
	e.svc.Library = &library.Importer{MoviesDir: "/lib/movies"}
	if err := e.st.AddImport(ctx, store.Import{RequestID: e.movie.ID, GrabID: n.ID, Source: "/downloads/x", Dest: "/lib/movies/Rosa.mkv", Method: "hardlink", Size: 1}); err != nil {
		t.Fatal(err)
	}
	e.st.SetItem(ctx, e.movie.ID, 0, 0, store.StateSent, "")
	var urls []string
	e.svc.Torrents = addRecorder{Torrents: e.svc.Torrents, mu: &sync.Mutex{}, urls: &urls}
	return e, old, n, &urls
}

// The old torrent added by hand, gone, is sent again with the magnet made
// from its hash, on its own row, through the revival of D40 (Revive): the
// rules of the adoption as they are (its own hash is not a link), no
// ErrAdoptLinked. The string sent to the client is the one of GrabMagnet.
func TestHandOldOneSentAgainByItsMagnet(t *testing.T) {
	t.Parallel()
	e, old, n, urls := handOldEnv(t)
	ctx := context.Background()
	m, err := GrabMagnet(old)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.svc.PlanAdopt(ctx, AdoptRequest{RequestID: e.movie.ID, Payload: &indexer.Payload{Magnet: m}, Revive: old.ID,
		Target: &AdoptTarget{Season: old.Season, Episodes: GrabEpisodes(old)}, Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Revive == nil || plan.Revive.How != ReviveResend || len(plan.Replaces) != 1 || plan.Replaces[0].Grab.ID != n.ID || !plan.Replaces[0].Imported {
		t.Fatalf("plan = %+v", plan)
	}
	res, err := e.svc.Adopt(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*urls, []string{"magnet:?xt=urn:btih:" + strings.Repeat("ab", 20) + "&dn=Il.Nome.Della.Rosa.1986.1080p.ITA"}) {
		t.Errorf("sent %q", *urls)
	}
	if res.Grab.ID != old.ID {
		t.Errorf("res = %+v, want the same row", res)
	}
	gs, _ := e.st.Grabs(ctx, e.movie.ID)
	if len(gs) != 2 {
		t.Fatalf("grabs = %+v, want no new row", gs)
	}
	for _, g := range gs {
		if g.ID == old.ID && (g.State != store.GrabDownloading || g.ReleaseID != old.ReleaseID || g.Method != MethodAdopted) {
			t.Errorf("old = %+v, want it downloading again, still added by hand", g)
		}
		if g.ID == n.ID && g.State != store.GrabReplaced {
			t.Errorf("new = %+v, want it replaced (by a swap)", g)
		}
	}
}

// Adding again by hand («Aggiungi torrent») the same torrent, replaced, is
// refused today: the request has it (ErrAdoptLinked). The texts of the list
// of the releases do not suggest it.
func TestHandOldOneAddedAgainByHandIsRefused(t *testing.T) {
	t.Parallel()
	e, old, _, urls := handOldEnv(t)
	m, err := GrabMagnet(old)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.PlanAdopt(context.Background(), AdoptRequest{RequestID: e.movie.ID, Payload: &indexer.Payload{Magnet: m}, Replace: true})
	if !errors.Is(err, ErrAdoptLinked) {
		t.Errorf("err = %v, want ErrAdoptLinked", err)
	}
	if len(*urls) != 0 {
		t.Errorf("sent %q", *urls)
	}
}

// LinkedOlds: the old grabs a choice is still linked to (the mark of removal
// waiting for it), none for a grab replaced itself or for a historical one.
func TestLinkedOlds(t *testing.T) {
	t.Parallel()
	e := newAdoptEnv(t)
	ctx := context.Background()
	add := func(rel string, state store.GrabState, pending bool) store.Grab {
		g, err := e.st.AddGrab(ctx, store.Grab{RequestID: e.movie.ID, ReleaseID: rel, InfoHash: strings.Repeat(rel[:1], 40), Title: rel, Method: MethodManual})
		if err != nil {
			t.Fatal(err)
		}
		g.State = state
		if err := e.st.UpdateGrab(ctx, g); err != nil {
			t.Fatal(err)
		}
		if err := e.st.SetRemovePending(ctx, g.ID, pending); err != nil {
			t.Fatal(err)
		}
		return g
	}
	add("a-history", store.GrabReplaced, false)
	old := add("b-old", store.GrabReplaced, true)
	n := add("c-new", store.GrabDownloading, false)
	got, err := e.svc.LinkedOlds(ctx, e.movie.ID, n.ID)
	if err != nil || len(got) != 1 || got[0].ID != old.ID {
		t.Errorf("olds of the new one = %+v, %v: want only the one waiting", got, err)
	}
	if got, err := e.svc.LinkedOlds(ctx, e.movie.ID, old.ID); err != nil || len(got) != 0 {
		t.Errorf("olds of a replaced one = %+v, %v", got, err)
	}
}
