package remote

import (
	"fmt"
	"slices"
	"strings"
)

// firewallAdvice says that a host firewall will probably block the phone, and what its owner can run to open the port. Go changes
// nothing: that firewall is the owner's. Only Linux has such a firewall to advise on (notice_linux.go); Windows has its own rule.
type firewallAdvice struct {
	Message  string   `json:"message"`
	Commands []string `json:"commands"`
}

// text is the advice as one line, for the terminal that ran enable.
func (a *firewallAdvice) text() string { return a.Message + " " + strings.Join(a.Commands, " ; ") }

// firewalldOpen is firewalld's own answer that the port is allowed already, which leaves its command out. ufw keeps its command
// whenever it is enabled: its rules can be read only by root, so the advice stays advisory there ("may block").
func linuxFirewallAdvice(port int, firewalld bool, zone string, firewalldOpen, ufw bool) *firewallAdvice {
	var commands []string
	if firewalld && !firewalldOpen {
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
		return nil
	}
	return &firewallAdvice{Message: fmt.Sprintf("A firewall on this computer may block phones from reaching port %d. To allow it, run:", port), Commands: commands}
}

// firewallRecord is the advice as it was found for one port: what a status read shows, with no tool run.
type firewallRecord struct {
	Port   int             `json:"port"`
	Advice *firewallAdvice `json:"advice"`
}

// recordFirewallAdvice asks the host firewall (once, when access is enabled or when the person asks again) and keeps the answer.
func (c *controller) recordFirewallAdvice(settings *Settings) *firewallAdvice {
	advice := c.firewallProbe(settings)
	if advice == nil {
		_ = removeIfExists(c.p.firewallFile) // best effort: a status read that cannot read it shows no advice
	} else {
		_ = writePrivate(c.p.firewallFile, firewallRecord{Port: settings.Port, Advice: advice})
	}
	return advice
}

// storedFirewallAdvice is what was kept, if it is about the port in use now.
func (c *controller) storedFirewallAdvice(settings *Settings) *firewallAdvice {
	var record firewallRecord
	if readPrivate(c.p.firewallFile, &record) != nil || record.Port != settings.Port {
		return nil
	}
	return record.Advice
}

// checkFirewall asks again when the person opens the page or presses Refresh, after the owner may have opened the port.
func (c *controller) checkFirewall() {
	if settings, err := loadSettings(c.p); err == nil && settings != nil && settings.Enabled {
		c.recordFirewallAdvice(settings)
	}
}

// statusArguments accepts `status` with each of --json and --check-firewall at most once.
func statusArguments(arguments []string) bool {
	for index, argument := range arguments {
		if argument != "--json" && argument != "--check-firewall" || slices.Contains(arguments[:index], argument) {
			return false
		}
	}
	return true
}
