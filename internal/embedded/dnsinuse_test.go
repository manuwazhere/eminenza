package embedded

import (
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
)

// The DNS of the system is read from its resolver, with nothing sent: the
// servers are those of resolv.conf, in its order.
func TestTheDNSOfTheSystem(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		t.Skip("no resolv.conf:", err)
	}
	var want []string
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "nameserver" && len(want) < 3 && !slices.Contains(want, net.JoinHostPort(f[1], "53")) {
			want = append(want, net.JoinHostPort(f[1], "53"))
		}
	}
	if len(want) == 0 {
		t.Skip("no server in resolv.conf")
	}
	if got := systemDNS(t.Context()); !slices.Equal(got, want) {
		t.Errorf("servers = %v, want %v", got, want)
	}
	// and the engine says them, or its own, only while it runs
	e := &Engine{resolving: newBound(nil, "")}
	if got, system := e.DNS(t.Context()); !system || !slices.Equal(got, want) {
		t.Errorf("the engine says %v (system %v), want %v", got, system, want)
	}
	e.down = errors.New("down")
	if got, _ := e.DNS(t.Context()); got != nil {
		t.Errorf("the engine is down and says %v", got)
	}
	e = &Engine{resolving: newBound(net.IPv4(127, 0, 0, 1), "192.0.2.1:53")}
	if got, system := e.DNS(t.Context()); system || !slices.Equal(got, []string{"192.0.2.1:53"}) {
		t.Errorf("the engine says %v (system %v), want its own", got, system)
	}
}
