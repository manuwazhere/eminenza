package app

import (
	"errors"
	"net"
	"slices"
	"testing"

	"github.com/manuwazhere/eminenza/internal/view"
)

// The interfaces offered for TORRENT_BIND: those with an IPv4 address,
// with the first of them, whether they are up and loopbacks; one with only
// IPv6, or whose addresses cannot be read, is left out. Given interfaces
// and addresses: nothing of the system is read.
func TestInterfacesFrom(t *testing.T) {
	list := []net.Interface{
		{Name: "lo", Flags: net.FlagUp | net.FlagLoopback},
		{Name: "eth0", Flags: net.FlagUp},
		{Name: "wg0"},
		{Name: "v6only", Flags: net.FlagUp},
		{Name: "broken", Flags: net.FlagUp},
	}
	ipnet := func(s string) net.Addr { return &net.IPNet{IP: net.ParseIP(s), Mask: net.CIDRMask(24, 32)} }
	addrs := map[string][]net.Addr{
		"lo":     {ipnet("127.0.0.1")},
		"eth0":   {ipnet("fe80::1"), ipnet("192.168.50.108"), ipnet("192.168.50.109")},
		"wg0":    {ipnet("10.161.72.9")},
		"v6only": {ipnet("fd00::5")},
	}
	got := interfacesFrom(list, func(i *net.Interface) ([]net.Addr, error) {
		if i.Name == "broken" {
			return nil, errors.New("no addresses")
		}
		return addrs[i.Name], nil
	})
	want := []view.NetInterface{
		{Name: "lo", IPv4: "127.0.0.1", Up: true, Loopback: true},
		{Name: "eth0", IPv4: "192.168.50.108", Up: true},
		{Name: "wg0", IPv4: "10.161.72.9"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("interfaces = %+v, want %+v", got, want)
	}
}
