//go:build linux

package remote

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// hostFirewallNotice says when an active host firewall will block the phone, with the command to
// open the port. It changes nothing: that firewall is the owner's.
func (c *controller) hostFirewallNotice(port int) string {
	firewalld := false
	// Read-only and independent of the service tools, so it does not use c.command.
	ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "firewall-cmd", "--state").Output(); err == nil {
		firewalld = strings.TrimSpace(string(output)) == "running"
	}
	data, _ := os.ReadFile("/etc/ufw/ufw.conf")
	return linuxFirewallNotice(port, firewalld, strings.Contains("\n"+string(data), "\nENABLED=yes"))
}

func linuxFirewallNotice(port int, firewalld, ufw bool) string {
	var commands []string
	if firewalld {
		commands = append(commands, fmt.Sprintf("sudo firewall-cmd --permanent --add-port=%d/tcp && sudo firewall-cmd --reload", port))
	}
	if ufw {
		commands = append(commands, fmt.Sprintf("sudo ufw allow %d/tcp", port))
	}
	if len(commands) == 0 {
		return ""
	}
	return "A firewall on this computer may block phones from reaching port " + fmt.Sprint(port) + ". To allow it, run: " + strings.Join(commands, " ; ")
}
