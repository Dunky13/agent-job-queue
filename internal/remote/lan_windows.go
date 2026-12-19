//go:build windows

package remote

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ifTypeEthernet = 6
	ifTypeWiFi     = 71
)

// virtualInterface is an adapter that is neither Ethernet nor Wi-Fi: a tunnel, PPP or loopback.
// shortcut: a Hyper-V or WSL virtual Ethernet switch is Ethernet type, so it still qualifies;
// the network category ranks a real Private network ahead of it.
func virtualInterface(entry net.Interface) bool {
	size := uint32(15000)
	for range 3 {
		buffer := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return false
		}
		for adapter := first; adapter != nil; adapter = adapter.Next {
			if int(adapter.IfIndex) == entry.Index {
				return adapter.IfType != ifTypeEthernet && adapter.IfType != ifTypeWiFi
			}
		}
		return false
	}
	return false
}

// interfaceCategories is the network category of each connected interface, from PowerShell's
// connection profiles. Failing to read it only loses the ranking.
func interfaceCategories(ctx context.Context) map[int]networkCategory {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	output, err := powershellOutput(ctx, `$env:PSModulePath = Join-Path $PSHOME 'Modules'
NetConnection\Get-NetConnectionProfile | ForEach-Object { [string]$_.InterfaceIndex + '=' + [string]$_.NetworkCategory }`)
	if err != nil {
		return nil
	}
	categories := map[int]networkCategory{}
	for _, line := range strings.Fields(string(output)) {
		index, category, found := strings.Cut(line, "=")
		number, err := strconv.Atoi(index)
		if !found || err != nil {
			continue
		}
		switch category {
		case "Private":
			categories[number] = categoryPrivate
		case "DomainAuthenticated":
			categories[number] = categoryDomain
		default:
			categories[number] = categoryPublic
		}
	}
	return categories
}

// rejectsDefaultRoute is any adapter that is neither Ethernet nor Wi-Fi: Wintun and WireGuard
// (type 53) carry no point-to-point flag, so a full-tunnel VPN would otherwise pass as the LAN.
func rejectsDefaultRoute(_ net.Interface, virtual bool) bool { return virtual }
