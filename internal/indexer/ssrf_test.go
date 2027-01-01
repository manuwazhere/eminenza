package indexer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// An address typed in the interface is fetched by the server: one on the
// machine itself (loopback) must not be reachable through it.
func TestFetchSourceRefusesLoopback(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(singleFile))
	}))
	defer srv.Close()
	if _, err := FetchSource(context.Background(), SourceOptions{}, srv.URL+"/a.torrent"); err == nil {
		t.Error("a loopback address was fetched")
	}
	if hits.Load() != 0 {
		t.Errorf("the server on loopback got %d requests", hits.Load())
	}
}

// Prowlarr may be on the machine itself: its address, host and port, is the
// one exception. Another port of the same machine is not.
func TestFetchSourceAllowsOnlyProwlarrOnLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(singleFile)) }))
	defer srv.Close()
	if pl, err := FetchSource(context.Background(), SourceOptions{Prowlarr: srv.URL + "/"}, srv.URL+"/1/download?apikey=k"); err != nil || string(pl.Torrent) != singleFile {
		t.Errorf("Prowlarr's address: %+v, %v", pl, err)
	}
	u, _ := url.Parse(srv.URL)
	other := "http://" + net.JoinHostPort(u.Hostname(), "1") // same machine, another port
	if _, err := FetchSource(context.Background(), SourceOptions{Prowlarr: srv.URL}, other+"/a.torrent"); err == nil {
		t.Error("another port of Prowlarr's machine was fetched")
	}
}

// Link-local addresses (the metadata services of the clouds among them) are
// refused before connecting: at once, not after a timeout.
func TestFetchSourceRefusesLinkLocal(t *testing.T) {
	start := time.Now()
	for _, addr := range []string{"http://169.254.169.254/latest/meta-data", "http://[fe80::1]/a.torrent", "http://0.0.0.0:8787/"} {
		if _, err := FetchSource(context.Background(), SourceOptions{}, addr); err == nil {
			t.Errorf("%s was fetched", addr)
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("refusing took %s", d)
	}
}

func TestLocalAddress(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "127.1.2.3": true, "::1": true, "::ffff:127.0.0.1": true, "169.254.169.254": true, "fe80::1": true,
		"0.0.0.0": true, "::": true, "224.0.0.1": true,
		"10.0.0.5": false, "192.168.50.20": false, "172.16.0.9": false, "fd00::5": false, "93.184.216.34": false,
	} {
		if got := localAddress(net.ParseIP(addr)); got != want {
			t.Errorf("localAddress(%s) = %v, want %v", addr, got, want)
		}
	}
}

// Whatever went wrong, the page says the same thing: it does not tell a
// closed port from a page that is not a .torrent (no scanning of the network
// through the form), and never shows the address.
func TestFetchSourceErrorsAreAllTheSame(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/html", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) })
	mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/denied", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusForbidden) })
	srv := httptest.NewServer(mux)
	opts := SourceOptions{Prowlarr: srv.URL}
	var msgs []string
	for _, p := range []string{"/html", "/gone", "/denied"} {
		_, err := FetchSource(context.Background(), opts, srv.URL+p+"?passkey=SECRET")
		msgs = append(msgs, err.Error())
	}
	srv.Close()
	_, err := FetchSource(context.Background(), opts, srv.URL+"/a?passkey=SECRET") // refused
	msgs = append(msgs, err.Error())
	_, err = FetchSource(context.Background(), SourceOptions{}, "http://127.0.0.1:1/a?passkey=SECRET") // not allowed
	msgs = append(msgs, err.Error())
	for _, m := range msgs {
		if m != msgs[0] || strings.Contains(m, "SECRET") || strings.Contains(m, "127.0.0.1") || strings.ContainsAny(m, "0123456789") {
			t.Errorf("errors differ or tell too much: %q", msgs)
			break
		}
	}
}

// The addresses of the machine's own interfaces (its LAN address, the bridge
// of the containers) are the machine itself as much as loopback: refused, but
// Prowlarr's. The rest of the LAN is allowed. Before, only loopback and
// link-local were refused.
func TestFetchSourceRefusesTheMachinesOwnAddresses(t *testing.T) {
	opts := SourceOptions{Interfaces: func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("192.168.50.10"), Mask: net.CIDRMask(24, 32)},
			&net.IPNet{IP: net.ParseIP("172.17.0.1"), Mask: net.CIDRMask(16, 32)},
			&net.IPAddr{IP: net.ParseIP("fd00::7")},
		}, nil
	}}
	own, err := opts.ownAddresses()
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]bool{
		"192.168.50.10": true, "::ffff:192.168.50.10": true, "172.17.0.1": true, "fd00::7": true, "127.0.0.1": true,
		"192.168.50.11": false, "172.17.0.2": false, "fd00::8": false, "10.0.0.5": false,
	} {
		if got := refused(net.ParseIP(addr), own, false); got != want {
			t.Errorf("refused(%s) = %v, want %v", addr, got, want)
		}
	}
	if refused(net.ParseIP("192.168.50.10"), own, true) {
		t.Error("Prowlarr's address on the machine was refused")
	}
}

// When the addresses of the machine cannot be read, nothing but Prowlarr is
// fetched: the error is the same as for any refusal.
func TestFetchSourceWithoutTheMachinesAddressesFetchesOnlyProwlarr(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(singleFile)) }))
	defer srv.Close()
	broken := func() ([]net.Addr, error) { return nil, errors.New("no interfaces") }
	if pl, err := FetchSource(context.Background(), SourceOptions{Prowlarr: srv.URL, Interfaces: broken}, srv.URL+"/a.torrent"); err != nil || string(pl.Torrent) != singleFile {
		t.Errorf("Prowlarr's address: %+v, %v", pl, err)
	}
	if _, err := FetchSource(context.Background(), SourceOptions{Interfaces: broken}, "http://192.0.2.10:1/a.torrent"); !errors.Is(err, errNotFetched) {
		t.Errorf("err = %v, want the one error of a refusal", err)
	}
}
