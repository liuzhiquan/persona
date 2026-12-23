package netaddr

import (
	"net"
	"net/netip"
	"strings"
)

// DefaultLANIPv4 is this machine's private IPv4 address on the interface of the default route (several interfaces:
// the one traffic goes out of), else the first private one on an interface that is up and not virtual (pickLANIPv4).
func DefaultLANIPv4() string {
	var route netip.Addr
	// A UDP "connect" only picks the route: nothing is sent (192.0.2.1 is TEST-NET-1).
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		route = c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
		c.Close()
	}
	addrs, err := setupInterfaceAddresses()
	if err != nil {
		return ""
	}
	return PickLANIPv4(route, addrs)
}

// PickLANIPv4 is route when it is a private IPv4 address on an interface that is up and not virtual, else the first
// such address in addrs, else "". A full-tunnel VPN takes the default route, and its tunnel's address is no LAN address
// (#11125): many VPN clients give the tunnel a new one on every reconnect, and a public_url and a TLS listener bound to
// the old one reach nothing, not even from the LAN.
func PickLANIPv4(route netip.Addr, addrs []Addr) string {
	var first netip.Addr
	for _, a := range addrs {
		ip := a.IP.Unmap()
		if !ip.Is4() || !ip.IsPrivate() || a.InterfaceFlags&net.FlagUp == 0 || a.InterfaceFlags&net.FlagLoopback != 0 || setupVirtualInterfaceName(a.Interface) {
			continue
		}
		if ip == route {
			return ip.String()
		}
		if !first.IsValid() {
			first = ip
		}
	}
	if !first.IsValid() {
		return ""
	}
	return first.String()
}

// setupInterfaceAddresses lists the addresses of every interface, virtual ones included, in the system's order.
func setupInterfaceAddresses() ([]Addr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []Addr
	for _, ifc := range ifaces {
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(n.IP); ok {
					out = append(out, Addr{IP: ip.Unmap(), Interface: ifc.Name, InterfaceFlags: ifc.Flags})
				}
			}
		}
	}
	return out, nil
}

func setupVirtualInterfaceName(name string) bool {
	name = strings.ToLower(name)
	for _, p := range []string{"docker", "br-", "veth", "virbr", "vmnet", "vboxnet", "bridge", "cni", "flannel", "podman"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	for _, prefix := range []string{"tailscale", "utun", "wg", "tun", "tap", "ppp", "ipsec"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
