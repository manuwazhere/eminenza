package upnp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

const (
	searchFor    = 3 * time.Second // how long the answers are waited for
	maxLocations = 16              // descriptions read in one search
)

var ssdpAddr = &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}

var searchTargets = []string{
	"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
	"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
	serviceIP1, serviceIP2, servicePPP,
}

// errInTest: a test binary never searches the network it runs on.
var errInTest = errors.New("upnp: no search of real routers in a test")

// Discover searches the routers of the network from every IPv4 interface that
// is up and has multicast, for some 3 seconds.
func Discover(ctx context.Context) ([]Router, error) {
	if testing.Testing() {
		return nil, errInTest
	}
	ips, err := localIPs()
	if err != nil {
		return nil, err
	}
	return discover(ctx, ssdpAddr, ips, searchFor, newHTTP(callTimeout))
}

// localIPs are our addresses the search leaves from.
func localIPs() ([]net.IP, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("upnp: the network interfaces: %w", err)
	}
	var out []net.IP
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagMulticast == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue // gone meanwhile
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, n.IP.To4())
			}
		}
	}
	return out, nil
}

// found is an answer to the search: an address, and who gave it.
type found struct {
	location string
	ip       string
}

// discover is Discover with its parts given: where the search goes, the
// addresses it leaves from and how long the answers are waited for.
func discover(ctx context.Context, to *net.UDPAddr, from []net.IP, wait time.Duration, c *http.Client) ([]Router, error) {
	sctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	answers := make(chan found)
	var wg sync.WaitGroup
	for _, ip := range from {
		wg.Add(1)
		go func() {
			defer wg.Done()
			search(sctx, to, ip, answers)
		}()
	}
	go func() { wg.Wait(); close(answers) }()
	seen := map[found]bool{}
	var order []found
	for f := range answers {
		if !seen[f] && len(order) < maxLocations {
			seen[f] = true
			order = append(order, f)
		}
	}
	// One router for each address: it answers once for each thing searched,
	// and may give a description of each version.
	var out []Router
	var errs []error
	at := map[string]int{}
	for _, f := range order {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("upnp: search: %w", ctx.Err())
		}
		g, err := describe(ctx, c, f.location, net.ParseIP(f.ip))
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if i, ok := at[f.ip]; !ok {
			at[f.ip] = len(out)
			out = append(out, g)
		} else if g.CanAny() && !out[i].CanAny() {
			out[i] = g
		}
	}
	if len(out) == 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// search sends the search from ip and gives the answers until ctx ends. The
// system sends a multicast from the interface that has the address of the
// socket.
func search(ctx context.Context, to *net.UDPAddr, ip net.IP, answers chan<- found) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		return // the address went meanwhile
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })()
	send := func() {
		for _, st := range searchTargets {
			// An error is a search with no answer.
			conn.WriteToUDP([]byte("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: "+st+"\r\n\r\n"), to)
		}
	}
	send()
	again := time.AfterFunc(500*time.Millisecond, send) // UDP may lose the first
	defer again.Stop()
	buf := make([]byte, 4096)
	for ctx.Err() == nil {
		n, who, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(10 * time.Millisecond) // an ICMP error of a send
			continue
		}
		resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(buf[:n])), nil)
		if err != nil {
			continue
		}
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if resp.StatusCode != http.StatusOK || loc == "" {
			continue
		}
		select {
		case answers <- found{location: loc, ip: who.IP.String()}:
		case <-ctx.Done():
			return
		}
	}
}
