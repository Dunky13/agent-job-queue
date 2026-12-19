package remote

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
)

// publicNetworkNotice is what a Windows computer on a Public network is told: the firewall rule
// opens private networks only.
const publicNetworkNotice = "Phone access needs a Private network, but this computer's network is Public, so Windows Firewall will not let phones in. In Settings, Network & internet, open the network's properties, set its network profile to Private, then turn phone access on again"

// domainNetworkNotice is for a domain network, whose profile its administrator controls.
const domainNetworkNotice = "Phone access is not available on a domain network: Windows Firewall applies its Domain profile there, which this computer's administrator controls. Connect to a private network, or ask the administrator to allow Agent Queue's inbound connections"

// networkCategory ranks an interface by the network the system says it is on. Windows knows
// which networks are Private, the only ones the firewall rule opens; elsewhere it is unknown.
type networkCategory int

const (
	categoryPrivate networkCategory = iota
	categoryUnknown
	categoryDomain // an authenticated domain network
	categoryPublic
)

// lanInterface is one network interface's addresses, in the order the system lists them.
type lanInterface struct {
	up, running, loopback bool
	pointToPoint          bool // a VPN or tunnel
	rejectsDefault        bool // an adapter that must not be advertised even as the default route (a TAP or Wintun VPN)
	virtual               bool // a bridge, container or other adapter with no hardware behind it
	category              networkCategory
	addresses             []net.IP
}

// reachable is an interface that is up and carries a real network, not a tunnel.
func (i lanInterface) reachable() bool {
	return i.up && i.running && !i.loopback && !i.pointToPoint && !i.rejectsDefault
}

// usable is a reachable interface a phone could be on without being the default route: not a
// bridge, container or other adapter with no hardware behind it.
func (i lanInterface) usable() bool { return i.reachable() && !i.virtual }

// privateLAN is an address a phone on the same private network could reach.
func privateLAN(ip net.IP) bool {
	return ip != nil && ip.To4() != nil && ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

// chooseLAN uses the default route's address when it belongs to a reachable interface, whatever
// that interface is: a bridge, bond or VLAN carrying the default route is the LAN. A full-tunnel
// VPN owns the default route, and a container bridge always has a private address, so neither is
// advertised to a phone: tunnels are never chosen (the platform marks the ones that carry no
// point-to-point flag, TAP and Wintun adapters), and bridges are chosen only as the default route.
// On Windows an address on a network the rule does not cover (Domain or Public) gives way to a
// Private one; the category of the one chosen is returned.
func chooseLAN(preferred net.IP, interfaces []lanInterface) (string, networkCategory, error) {
	var candidates []lanInterface
	for _, candidate := range interfaces {
		if candidate.usable() {
			candidates = append(candidates, candidate)
		}
	}
	privateAvailable := slices.ContainsFunc(candidates, func(i lanInterface) bool { return i.category == categoryPrivate })
	if privateLAN(preferred) {
		for _, candidate := range interfaces {
			if candidate.reachable() && slices.ContainsFunc(candidate.addresses, preferred.Equal) && !(candidate.category >= categoryDomain && privateAvailable) {
				return preferred.String(), candidate.category, nil
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b lanInterface) int { return int(a.category) - int(b.category) })
	for _, candidate := range candidates {
		for _, ip := range candidate.addresses {
			if privateLAN(ip) {
				return ip.String(), candidate.category, nil
			}
		}
	}
	return "", categoryUnknown, errors.New("No private LAN IPv4 address is available")
}

// systemLAN reads the real interfaces. The default-route address comes from a connected UDP
// socket, which selects a route without sending a packet.
func systemLAN(ctx context.Context) (string, networkCategory, error) {
	var preferred net.IP
	if conn, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		if local, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			preferred = local.IP
		}
		conn.Close()
	}
	system, err := net.Interfaces()
	if err != nil {
		return "", categoryUnknown, err
	}
	categories := interfaceCategories(ctx)
	var interfaces []lanInterface
	for _, entry := range system {
		addresses, err := entry.Addrs()
		if err != nil {
			continue
		}
		item := lanInterface{
			up: entry.Flags&net.FlagUp != 0, running: entry.Flags&net.FlagRunning != 0, loopback: entry.Flags&net.FlagLoopback != 0,
			pointToPoint: entry.Flags&net.FlagPointToPoint != 0, virtual: virtualInterface(entry), category: categoryUnknown,
		}
		item.rejectsDefault = rejectsDefaultRoute(entry, item.virtual)
		if category, known := categories[entry.Index]; known {
			item.category = category
		}
		for _, address := range addresses {
			if network, ok := address.(*net.IPNet); ok {
				item.addresses = append(item.addresses, network.IP)
			}
		}
		interfaces = append(interfaces, item)
	}
	return chooseLAN(preferred, interfaces)
}

// systemHostName is the host's mDNS name without its domain, which Windows and Avahi answer for.
func systemHostName() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	label, _, _ := strings.Cut(name, ".")
	return label
}
