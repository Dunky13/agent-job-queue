//go:build linux

package remote

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

// hostFirewallAdvice says when an active host firewall will probably block the phone, with the commands that open the port. It
// changes nothing: that firewall is the owner's.
func (c *controller) hostFirewallAdvice(settings *Settings) *firewallAdvice {
	if c.p.testing {
		return nil // a test uses c.firewallProbe, never this host's firewall
	}
	port := settings.Port
	zone := ""
	firewalld := false
	// Read-only and independent of the service tools, so it does not use c.command.
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "firewall-cmd", "--state").Output(); err == nil {
		firewalld = strings.TrimSpace(string(output)) == "running"
	}
	open := false
	if firewalld {
		zone = lanZone(ctx, settings.Hosts)
		open = firewalldAllows(ctx, zone, port)
	}
	data, _ := os.ReadFile("/etc/ufw/ufw.conf")
	return linuxFirewallAdvice(port, firewalld, zone, open, strings.Contains("\n"+string(data), "\nENABLED=yes"))
}

// firewalldAllows asks firewalld whether the port is allowed in the zone (read-only: no administrator rights).
func firewalldAllows(ctx context.Context, zone string, port int) bool {
	arguments := []string{fmt.Sprintf("--query-port=%d/tcp", port)}
	if zone != "" {
		arguments = append([]string{"--zone=" + zone}, arguments...)
	}
	output, err := exec.CommandContext(ctx, "firewall-cmd", arguments...).Output()
	return err == nil && strings.TrimSpace(string(output)) == "yes"
}

// lanZone is the firewalld zone of the interface that carries the phone-access address.
func lanZone(ctx context.Context, hosts []string) string {
	if len(hosts) == 0 {
		return ""
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, entry := range interfaces {
		addresses, _ := entry.Addrs()
		for _, address := range addresses {
			if network, ok := address.(*net.IPNet); ok && network.IP.String() == hosts[0] {
				output, err := exec.CommandContext(ctx, "firewall-cmd", "--get-zone-of-interface="+entry.Name).Output()
				if err != nil {
					return ""
				}
				return strings.TrimSpace(string(output))
			}
		}
	}
	return ""
}
