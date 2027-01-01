package tmdb

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/dnscache"
)

// When the DNS refuses, TMDB is reached at the last address it had, with the
// host of before and its certificate still checked.
func TestTheLastAddressWhenTheDNSRefuses(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "example.com" {
			t.Errorf("SNI %q", r.TLS.ServerName)
		}
		w.Write([]byte(`{"genres":[]}`))
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	var refuse bool // the calls are one after the other
	asked := 0
	tr := transport(func(context.Context, string, string) ([]net.IP, error) {
		asked++
		if refuse {
			return nil, &net.DNSError{Err: "server misbehaving", IsTemporary: true}
		}
		return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
	}, dnscache.Times{Keep: time.Nanosecond})
	tr.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tr.DisableKeepAlives = true
	hc := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	get := func() error {
		resp, err := hc.Get("https://example.com:" + port + "/3/genre")
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	if err := get(); err != nil {
		t.Fatal(err)
	}
	refuse = true
	if err := get(); err != nil {
		t.Errorf("with the DNS refusing: %v", err)
	}
	if asked != 2 {
		t.Errorf("the name was asked %d times, want 2", asked)
	}
	if c, err := New(Options{Token: "x"}); err != nil || c.http.Transport == nil {
		t.Errorf("the client of the app does not use it: %v", err)
	}
	// Another name at the same address does not pass for it.
	refuse = false
	_, err := hc.Get("https://altro.test:" + port + "/")
	if bad := (x509.HostnameError{}); !errors.As(err, &bad) {
		t.Errorf("a name the certificate has not: %v", err)
	}
}
