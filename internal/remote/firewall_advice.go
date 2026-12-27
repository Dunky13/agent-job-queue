package remote

import (
	"fmt"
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

func linuxFirewallAdvice(port int, firewalld bool, zone string, ufw bool) *firewallAdvice {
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
		return nil
	}
	return &firewallAdvice{Message: fmt.Sprintf("A firewall on this computer may block phones from reaching port %d. To allow it, run:", port), Commands: commands}
}
