package embedded

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// A torrent removed while «Ricontrolla» checks it (Delete does not wait for
// a check) gets no decision from the check: the check ends as cut, with no
// line of what it found and nothing allowed on a torrent closed (found by
// the fourth review of 21 November, note 1: the log said «torrent checked
// again», or «its data are back», of a torrent gone). Removed before what
// the check found is read, and after.
func TestRecheckOfATorrentRemovedMeanwhile(t *testing.T) {
	for _, afterRead := range []bool{false, true} {
		name := "before the reading"
		if afterRead {
			name = "after the reading"
		}
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			data := makeTorrent(t, cfg.DownloadDir, "Film", 64<<10, map[string]int{"": 16 << 16})
			e := newEngine(t, cfg)
			ctx := context.Background()
			if err := e.Add(ctx, download.AddOptions{Files: []download.TorrentFile{{Data: data}}}); err != nil {
				t.Fatal(err)
			}
			hash := mustHashes(t, data).V1
			en, err := e.findAny(hash)
			if err != nil {
				t.Fatal(err)
			}
			firstCheckOver(t, e, hash, en.t)
			rec := recordLog(t)

			var fired atomic.Bool
			removed := make(chan error, 1)
			hook := func(read bool) {
				if read == afterRead && fired.CompareAndSwap(false, true) {
					removed <- e.Delete(ctx, hash, false)
				}
			}
			testHookVerifySettled.Store(&hook)
			t.Cleanup(func() { testHookVerifySettled.Store(nil) })
			if err := e.Recheck(ctx, hash); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-removed:
				if err != nil {
					t.Fatalf("Delete during the check = %v", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the check never reached the hook")
			}

			const cut = "embedded: check again cut: the torrent was removed"
			ended := func(msgs []string) bool {
				return slices.ContainsFunc(msgs, func(m string) bool {
					return m == cut || strings.HasPrefix(m, "embedded: torrent checked again")
				})
			}
			var msgs []string
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if msgs = rec.messages(); ended(msgs) {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the check never ended; log %q", msgs)
				}
			}
			time.Sleep(100 * time.Millisecond) // a line after the end, if any
			msgs = rec.messages()
			if !slices.Contains(msgs, cut) {
				t.Errorf("no line of the check cut; log %q", msgs)
			}
			for _, m := range msgs {
				if strings.HasPrefix(m, "embedded: torrent checked again") || m == "embedded: checking a torrent again" {
					t.Errorf("a line of what the check found, for a torrent removed: %q", m)
				}
			}
			e.mu.Lock()
			verifying := en.verifying
			e.mu.Unlock()
			if verifying {
				t.Error("still verifying after the end of the check")
			}
		})
	}
}
