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
	real := func(category networkCategory, values ...string) lanInterface {
		return lanInterface{up: true, running: true, category: category, addresses: ips(values...)}
	}
	vpn := lanInterface{up: true, running: true, pointToPoint: true, addresses: ips("10.8.0.2")}
	docker := lanInterface{up: true, running: true, virtual: true, addresses: ips("172.17.0.1")}
	wifi := real(categoryUnknown, "192.168.1.20")
	for _, test := range []struct {
		name      string
		preferred net.IP
		list      []lanInterface
		want      string
		fails     bool
	}{
		{"default route wins when it is a real interface", net.ParseIP("192.168.1.20"), []lanInterface{real(categoryUnknown, "10.0.0.5"), wifi}, "192.168.1.20", false},
		{"a full-tunnel VPN owning the default route is not advertised", net.ParseIP("10.8.0.2"), []lanInterface{vpn, wifi}, "192.168.1.20", false},
		{"a container bridge is never chosen over Wi-Fi", nil, []lanInterface{docker, wifi}, "192.168.1.20", false},
		{"a bridge alone is no LAN", nil, []lanInterface{docker}, "", true},
		{"a Private network ranks before an unknown one", nil, []lanInterface{wifi, real(categoryPrivate, "192.168.50.7")}, "192.168.50.7", false},
		{"a Public network is the last resort", nil, []lanInterface{real(categoryOther, "10.1.1.1"), wifi}, "192.168.1.20", false},
		{"public default route is not a LAN", net.ParseIP("203.0.113.5"), []lanInterface{wifi}, "192.168.1.20", false},
		{"loopback and link-local are skipped", nil, []lanInterface{{up: true, running: true, loopback: true, addresses: ips("127.0.0.1")}, real(categoryUnknown, "169.254.3.4")}, "", true},
		{"an interface that is down or not running is skipped", nil, []lanInterface{{up: true, addresses: ips("192.168.9.9")}, {running: true, addresses: ips("192.168.9.8")}}, "", true},
		{"IPv6 alone is not an address", nil, []lanInterface{real(categoryUnknown, "fd00::1")}, "", true},
	} {
		got, err := chooseLAN(test.preferred, test.list)
		if (err != nil) != test.fails || got != test.want {
			t.Errorf("%s: got %q, %v", test.name, got, err)
		}
	}
}
