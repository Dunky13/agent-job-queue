package remote

import (
	"fmt"
	"os"
	"regexp"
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

// firewallFacts is what the host firewall was found to be for one port. Only these facts are kept; the advice, with its commands, is
// built again from them by `linuxFirewallAdvice` whenever it is shown, so no command text is ever read back from a file.
type firewallFacts struct {
	Port          int    `json:"port"`
	Firewalld     bool   `json:"firewalld"`
	Zone          string `json:"zone"`
	FirewalldOpen bool   `json:"firewalldOpen"`
	UFW           bool   `json:"ufw"`
}

// zoneName is what a firewalld zone is called; anything else is never put in a command to copy.
var zoneName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// advice is the advice these facts call for, or nil when there is none or the port is not believable. A zone that is not a plain
// name leaves out firewalld's command only: ufw's is about another firewall and stays.
func (f firewallFacts) advice() *firewallAdvice {
	if f.Port < 1024 || f.Port > 65535 {
		return nil
	}
	firewalld := f.Firewalld && (f.Zone == "" || zoneName.MatchString(f.Zone))
	return linuxFirewallAdvice(f.Port, firewalld, f.Zone, f.FirewalldOpen, f.UFW)
}

// recordFirewallAdvice asks the host firewall (once, when access is enabled, under the lock enable holds) and keeps what it found.
func (c *controller) recordFirewallAdvice(settings *Settings) *firewallAdvice {
	return c.keepFirewallFacts(settings, c.firewallProbe(settings))
}

// keepFirewallFacts keeps what the host firewall was found to be for the port in use, and says what advice that gives.
func (c *controller) keepFirewallFacts(settings *Settings, facts firewallFacts) *firewallAdvice {
	facts.Port = settings.Port
	advice := facts.advice()
	if advice == nil {
		_ = removeIfExists(c.p.firewallFile) // best effort: a status read that cannot read it shows no advice
	} else {
		_ = writePrivate(c.p.firewallFile, facts)
	}
	return advice
}

// storedFirewallAdvice is the advice for what was kept, if it is about the port in use now. A file that does not read as exactly
// these facts shows nothing.
func (c *controller) storedFirewallAdvice(settings *Settings) *firewallAdvice {
	var facts firewallFacts
	if readPrivate(c.p.firewallFile, &facts) != nil || facts.Port != settings.Port {
		return nil
	}
	return facts.advice()
}

// checkFirewall asks again when the person opens the page or presses Refresh, after the owner may have opened the port.
func (c *controller) checkFirewall() {
	// Status writes nothing in the installer's test mode, and keeping the answer is a write.
	if c.p.installTesting {
		return
	}
	if c.firewall != nil {
		c.checkRule()
		return
	}
	settings, err := loadSettings(c.p)
	if err != nil || settings == nil || !settings.Enabled {
		return
	}
	stamp := stampOf(c.p.firewallFile)
	facts := c.firewallProbe(settings)
	c.recordUnlessRaced(settings, stamp, func() { c.keepFirewallFacts(settings, facts) })
}

// fileStamp is what can be seen of a file without reading it: that it is there, which file it is, when it was written and how large it is.
// Every writer of firewall.json replaces it (a new file) and every remover removes it, so two stamps that are alike mean nothing wrote it between.
type fileStamp struct{ info os.FileInfo }

func stampOf(path string) fileStamp {
	info, err := os.Lstat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{info}
}

func (s fileStamp) like(other fileStamp) bool {
	if s.info == nil || other.info == nil {
		return s.info == nil && other.info == nil
	}
	return os.SameFile(s.info, other.info) && s.info.ModTime().Equal(other.info.ModTime()) && s.info.Size() == other.info.Size()
}

// recordUnlessRaced keeps what a check found only if no change ran while it looked. A look can take a minute and enable and disable hold
// the lock for their whole command, so it is taken after the look, without waiting: if it is held a change is on its way, and if it is
// free the settings the look was about (access on or off, the port) and the kept facts (their stamp, which a change that finished and
// left the settings as they were has still rewritten) must be what they were. Otherwise what the change recorded stands.
func (c *controller) recordUnlessRaced(before *Settings, stamp fileStamp, record func()) {
	unlock, err := c.lock("control.lock", true)
	if err != nil {
		return
	}
	defer unlock()
	if after, err := loadSettings(c.p); err != nil || after == nil || after.Port != before.Port || after.Enabled != before.Enabled || !stampOf(c.p.firewallFile).like(stamp) {
		return
	}
	record()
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
