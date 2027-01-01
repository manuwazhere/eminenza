package app

import (
	"net"

	"github.com/manuwazhere/eminenza/internal/view"
)

// Interfaces lists the network interfaces of the system with an IPv4
// address, the choices of TORRENT_BIND on the Settings page; nil when the
// system does not say.
func Interfaces() []view.NetInterface {
	list, err := net.Interfaces()
	if err != nil {
		return nil
	}
	return interfacesFrom(list, (*net.Interface).Addrs)
}

// interfacesFrom keeps, of list, the interfaces with an IPv4 address (the
// first one, as the engine takes it for a bind) with their state; addrs
// gives the addresses of one (a test gives its own).
func interfacesFrom(list []net.Interface, addrs func(*net.Interface) ([]net.Addr, error)) []view.NetInterface {
	var out []view.NetInterface
	for i := range list {
		ifi := &list[i]
		as, err := addrs(ifi)
		if err != nil {
			continue
		}
		for _, a := range as {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			out = append(out, view.NetInterface{Name: ifi.Name, IPv4: n.IP.To4().String(),
				Up: ifi.Flags&net.FlagUp != 0, Loopback: ifi.Flags&net.FlagLoopback != 0})
			break
		}
	}
	return out
}
