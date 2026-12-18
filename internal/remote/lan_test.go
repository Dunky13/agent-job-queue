package remote

import (
	"net"
	"testing"
)

func TestChooseLANAddress(t *testing.T) {
	ips := func(values ...string) []net.IP {
		var out []net.IP
		for _, value := range values {
			out = append(out, net.ParseIP(value))
		}
		return out
	}
	vpn := lanInterface{up: true, addresses: ips("100.64.1.2", "fe80::1")}
	docker := lanInterface{up: true, addresses: ips("172.17.0.1")}
	wifi := lanInterface{up: true, addresses: ips("192.168.1.20")}
	for _, test := range []struct {
		name      string
		preferred net.IP
		list      []lanInterface
		want      string
		fails     bool
	}{
		{"default route wins over listing order", net.ParseIP("192.168.1.20"), []lanInterface{docker, wifi}, "192.168.1.20", false},
		{"first private address when no route", nil, []lanInterface{vpn, docker, wifi}, "172.17.0.1", false},
		{"public default route is not a LAN", net.ParseIP("203.0.113.5"), []lanInterface{wifi}, "192.168.1.20", false},
		{"loopback and link-local are skipped", nil, []lanInterface{{up: true, loopback: true, addresses: ips("127.0.0.1")}, {up: true, addresses: ips("169.254.3.4")}}, "", true},
		{"a down interface is skipped", nil, []lanInterface{{addresses: ips("192.168.9.9")}}, "", true},
		{"IPv6 alone is not an address", nil, []lanInterface{{up: true, addresses: ips("fd00::1")}}, "", true},
	} {
		got, err := chooseLAN(test.preferred, test.list)
		if (err != nil) != test.fails || got != test.want {
			t.Errorf("%s: got %q, %v", test.name, got, err)
		}
	}
}
