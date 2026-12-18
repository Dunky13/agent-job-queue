package remote

import (
	"errors"
	"net"
	"os"
	"slices"
	"strings"
)

// networkCategory ranks an interface by the network the system says it is on. Windows knows
// which networks are Private, the only ones the firewall rule opens; elsewhere it is unknown.
type networkCategory int

const (
	categoryPrivate networkCategory = iota
	categoryUnknown
	categoryOther
)

// lanInterface is one network interface's addresses, in the order the system lists them.
type lanInterface struct {
	up, running, loopback bool
	pointToPoint          bool // a VPN or tunnel
	virtual               bool // a bridge, container or other adapter with no hardware behind it
	category              networkCategory
	addresses             []net.IP
}

// usable is an interface a phone on the same network could be reached through.
func (i lanInterface) usable() bool {
	return i.up && i.running && !i.loopback && !i.pointToPoint && !i.virtual
}

// privateLAN is an address a phone on the same private network could reach.
func privateLAN(ip net.IP) bool {
	return ip != nil && ip.To4() != nil && ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

// chooseLAN uses the default route's address when it belongs to a real interface. A full-tunnel
// VPN owns the default route, and a container bridge always has a private address, so neither is
// advertised to a phone; those interfaces are never chosen at all.
func chooseLAN(preferred net.IP, interfaces []lanInterface) (string, error) {
	var candidates []lanInterface
	for _, candidate := range interfaces {
		if candidate.usable() {
			candidates = append(candidates, candidate)
		}
	}
	if privateLAN(preferred) {
		for _, candidate := range candidates {
			if slices.ContainsFunc(candidate.addresses, preferred.Equal) {
				return preferred.String(), nil
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b lanInterface) int { return int(a.category) - int(b.category) })
	for _, candidate := range candidates {
		for _, ip := range candidate.addresses {
			if privateLAN(ip) {
				return ip.String(), nil
			}
		}
	}
	return "", errors.New("No private LAN IPv4 address is available")
}

// systemLAN reads the real interfaces. The default-route address comes from a connected UDP
// socket, which selects a route without sending a packet.
func systemLAN() (string, error) {
	var preferred net.IP
	if conn, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		if local, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			preferred = local.IP
		}
		conn.Close()
	}
	system, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	categories := interfaceCategories()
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
