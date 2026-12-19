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
		{"a bridge, bond or VLAN carrying the default route is the LAN", net.ParseIP("192.168.1.30"), []lanInterface{docker, {up: true, running: true, virtual: true, addresses: ips("192.168.1.30")}}, "192.168.1.30", false},
		{"a VPN with the default route still loses to the real network", net.ParseIP("10.8.0.2"), []lanInterface{{up: true, running: true, pointToPoint: true, virtual: true, addresses: ips("10.8.0.2")}, wifi}, "192.168.1.20", false},
		{"a Wintun or TAP VPN with the default route is never chosen", net.ParseIP("10.9.0.2"), []lanInterface{{up: true, running: true, rejectsDefault: true, addresses: ips("10.9.0.2")}, wifi}, "192.168.1.20", false},
		{"a TAP VPN alone is no LAN", net.ParseIP("10.9.0.2"), []lanInterface{{up: true, running: true, rejectsDefault: true, addresses: ips("10.9.0.2")}}, "", true},
		{"a Domain default route gives way to a Private network", net.ParseIP("10.2.2.2"), []lanInterface{real(categoryDomain, "10.2.2.2"), real(categoryPrivate, "192.168.50.7")}, "192.168.50.7", false},
		{"a Domain network ranks before a Public one", nil, []lanInterface{real(categoryPublic, "10.1.1.1"), real(categoryDomain, "10.2.2.2")}, "10.2.2.2", false},
		{"a bridge alone is no LAN", nil, []lanInterface{docker}, "", true},
		{"a Private network ranks before an unknown one", nil, []lanInterface{wifi, real(categoryPrivate, "192.168.50.7")}, "192.168.50.7", false},
		{"a Public default-route address gives way to a Private network", net.ParseIP("10.1.1.1"), []lanInterface{real(categoryPublic, "10.1.1.1"), real(categoryPrivate, "192.168.50.7")}, "192.168.50.7", false},
		{"a Public network is the last resort", nil, []lanInterface{real(categoryPublic, "10.1.1.1"), wifi}, "192.168.1.20", false},
		{"public default route is not a LAN", net.ParseIP("203.0.113.5"), []lanInterface{wifi}, "192.168.1.20", false},
		{"loopback and link-local are skipped", nil, []lanInterface{{up: true, running: true, loopback: true, addresses: ips("127.0.0.1")}, real(categoryUnknown, "169.254.3.4")}, "", true},
		{"an interface that is down or not running is skipped", nil, []lanInterface{{up: true, addresses: ips("192.168.9.9")}, {running: true, addresses: ips("192.168.9.8")}}, "", true},
		{"IPv6 alone is not an address", nil, []lanInterface{real(categoryUnknown, "fd00::1")}, "", true},
	} {
		got, _, err := chooseLAN(test.preferred, test.list)
		if (err != nil) != test.fails || got != test.want {
			t.Errorf("%s: got %q, %v", test.name, got, err)
		}
	}
}

func TestChooseLANReportsThePublicNetworkItChose(t *testing.T) {
	public := lanInterface{up: true, running: true, category: categoryPublic, addresses: []net.IP{net.ParseIP("10.1.1.1")}}
	if ip, category, err := chooseLAN(net.ParseIP("10.1.1.1"), []lanInterface{public}); err != nil || ip != "10.1.1.1" || category != categoryPublic {
		t.Fatal(ip, category, err)
	}
}

func TestChooseLANReportsADomainNetworkSeparately(t *testing.T) {
	domain := lanInterface{up: true, running: true, category: categoryDomain, addresses: []net.IP{net.ParseIP("10.2.2.2")}}
	if _, category, err := chooseLAN(net.ParseIP("10.2.2.2"), []lanInterface{domain}); err != nil || category != categoryDomain {
		t.Fatal(category, err)
	}
}
