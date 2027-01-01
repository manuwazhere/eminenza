package app

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/store"
)

// A magnet sent for a request while the DNS of the bind does not answer:
// the lock of the request is free at once, with the names of the trackers
// still being asked (review 509, 6).
func TestTheRequestIsFreeWhileTheDNSIsMute(t *testing.T) {
	t.Parallel()
	mute, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer mute.Close()
	a := &adoptEnv{cfg: embeddedConfig(t), st: openStore(t)}
	a.cfg.MoviesDir, a.cfg.SeedRatioMin, a.cfg.TorrentDNS = t.TempDir(), 1, mute.LocalAddr().String()
	a.open(t)
	ctx := context.Background()
	if a.req, _, err = a.st.AddRequest(ctx, store.Request{Kind: "movie", TMDBID: 192, Title: "Il nome della rosa", Year: 1986, Runtime: 131}, []store.Item{{}}); err != nil {
		t.Fatal(err)
	}
	magnet := "magnet:?xt=urn:btih:" + strings.Repeat("e", 40) + "&dn=" + filmName
	for i := range 5 {
		magnet += fmt.Sprintf("&tr=udp://t%d.test:80", i)
	}
	plan, err := a.svc.PlanAdopt(ctx, requests.AdoptRequest{RequestID: a.req.ID, Payload: &indexer.Payload{Magnet: magnet}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := a.svc.Adopt(ctx, plan)
		done <- err
	}()
	// A name of a tracker is being asked, and nobody answers.
	mute.SetReadDeadline(time.Now().Add(10 * time.Second))
	for buf := make([]byte, 512); ; {
		n, _, err := mute.ReadFrom(buf)
		if err != nil {
			t.Fatal("no name of a tracker asked: ", err)
		}
		if strings.Contains(string(buf[:n]), "\x04test\x00") {
			break
		}
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the send still waits")
	}
	unlock, ok := a.st.RequestLocks().TryLock(a.req.ID)
	if !ok {
		t.Fatal("the lock of the request is held while the DNS is mute")
	}
	unlock()
}
