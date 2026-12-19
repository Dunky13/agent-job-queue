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

// hostFirewallNotice says when an active host firewall will block the phone, with the command to
// open the port. It changes nothing: that firewall is the owner's.
func (c *controller) hostFirewallNotice(settings *Settings) string {
	port := settings.Port
	zone := ""
	firewalld := false
	// Read-only and independent of the service tools, so it does not use c.command.
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "firewall-cmd", "--state").Output(); err == nil {
		firewalld = strings.TrimSpace(string(output)) == "running"
	}
	if firewalld {
		zone = lanZone(ctx, settings.Hosts)
	}
	data, _ := os.ReadFile("/etc/ufw/ufw.conf")
	return linuxFirewallNotice(port, firewalld, zone, strings.Contains("\n"+string(data), "\nENABLED=yes"))
}

func linuxFirewallNotice(port int, firewalld bool, zone string, ufw bool) string {
	var commands []string
	if firewalld {
		// The zone of the LAN interface; without one, firewalld's default zone applies.
		flag := ""
		if zone != "" {
			flag = " --zone=" + zone
		}
		commands = append(commands, fmt.Sprintf("sudo firewall-cmd%s --permanent --add-port=%d/tcp && sudo firewall-cmd --reload", flag, port))
	}
	if ufw {
		commands = append(commands, fmt.Sprintf("sudo ufw allow %d/tcp", port))
	}
	if len(commands) == 0 {
		return ""
	}
	return "A firewall on this computer may block phones from reaching port " + fmt.Sprint(port) + ". To allow it, run: " + strings.Join(commands, " ; ")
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
