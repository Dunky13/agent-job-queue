package remote

import (
	"errors"
	"net"
	"os"
	"strings"
)

// lanInterface is one network interface's IPv4 addresses, in the order the system lists them.
type lanInterface struct {
	up        bool
	loopback  bool
	addresses []net.IP
}

// privateLAN is an address a phone on the same private network could reach.
func privateLAN(ip net.IP) bool {
	return ip != nil && ip.To4() != nil && ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

// chooseLAN prefers the address the default route would use, so a machine with a VPN or container
// bridge advertises the network the phone is on, and otherwise takes the first private address of
// a running interface.
func chooseLAN(preferred net.IP, interfaces []lanInterface) (string, error) {
	if privateLAN(preferred) {
		return preferred.String(), nil
	}
	for _, candidate := range interfaces {
		if !candidate.up || candidate.loopback {
			continue
		}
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
	var interfaces []lanInterface
	for _, entry := range system {
		addresses, err := entry.Addrs()
		if err != nil {
			continue
		}
		item := lanInterface{up: entry.Flags&net.FlagUp != 0, loopback: entry.Flags&net.FlagLoopback != 0}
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
