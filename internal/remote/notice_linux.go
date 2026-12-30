//go:build linux

package remote

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/trustedexec"
)

// hostFirewallFacts finds out what the host firewall is, read-only: whether firewalld runs, the zone of the LAN interface, whether
// firewalld allows the port already, and whether ufw is enabled. It changes nothing: that firewall is the owner's.
func (c *controller) hostFirewallFacts(settings *Settings) firewallFacts {
	facts := firewallFacts{Port: settings.Port}
	if c.p.testing {
		return facts // a test uses c.firewallProbe, never this host's firewall
	}
	if tool := firewallTool(); tool != "" {
		if output, err := firewallCommand(c.ctx, tool, "--state"); err == nil {
			facts.Firewalld = strings.TrimSpace(output) == "running"
		}
		if facts.Firewalld {
			facts.Zone = lanZone(c.ctx, tool, settings.Hosts)
			arguments := []string{fmt.Sprintf("--query-port=%d/tcp", settings.Port)}
			if facts.Zone != "" {
				arguments = append([]string{"--zone=" + facts.Zone}, arguments...)
			}
			output, err := firewallCommand(c.ctx, tool, arguments...)
			facts.FirewalldOpen = err == nil && strings.TrimSpace(output) == "yes"
		}
	}
	data, _ := os.ReadFile("/etc/ufw/ufw.conf")
	facts.UFW = strings.Contains("\n"+string(data), "\nENABLED=yes")
	return facts
}

// firewallTool is firewall-cmd at one of the places a package puts it, when that file is the system's: owned by root and writable
// by no one else. The session's PATH is not searched.
func firewallTool() string {
	for _, directory := range []string{"/usr/bin", "/usr/sbin", "/bin", "/sbin"} {
		path := directory + "/firewall-cmd"
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Uid == 0 {
			return path
		}
	}
	return ""
}

// firewallCommand runs the tool with its own deadline, so one slow call does not use another's time, and with a wait delay so a
// descendant that keeps the pipe open cannot hold it.
func firewallCommand(ctx context.Context, tool string, arguments ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, firewallCallTimeout)
	defer cancel()
	environment, err := controlEnvironment(false)
	if err != nil {
		return "", err
	}
	command := trustedexec.CommandContext(ctx, tool, arguments...)
	command.WaitDelay = time.Second
	// As c.command runs a tool: the minimal environment (firewall-cmd is a Python program, and the session's PYTHONPATH is not
	// ours to run), its own process group and bounded output; the messages are read in the C locale.
	command.Env = append(environment, "LC_ALL=C")
	ownProcessGroup(command)
	output := &boundedBuffer{limit: 1 << 16}
	command.Stdout = output
	command.Stderr = io.Discard
	err = command.Run()
	return output.String(), err
}

const firewallCallTimeout = 3 * time.Second

// lanZone is the firewalld zone of the interface that carries the phone-access address.
func lanZone(ctx context.Context, tool string, hosts []string) string {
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
				output, err := firewallCommand(ctx, tool, "--get-zone-of-interface="+entry.Name)
				if err != nil {
					return ""
				}
				return strings.TrimSpace(output)
			}
		}
	}
	return ""
}
