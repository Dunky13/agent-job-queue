package remote

import (
	"fmt"
	"os"
)

// ruleState is what Windows Firewall was found to be for phone access, as a fact. Only the facts are kept (firewall.json), never a
// sentence: the words are built again from them whenever they are shown.
type ruleState string

const (
	ruleAllowed    ruleState = "allowed"    // exactly our rule, nothing defeats it
	ruleMissing    ruleState = "missing"    // no rule, or one that drifted
	ruleShieldsUp  ruleState = "shieldsUp"  // the Private profile blocks all incoming connections
	rulePolicy     ruleState = "policy"     // Group Policy ignores locally created rules
	ruleBlockRule  ruleState = "blockRule"  // an enabled Block rule overrides ours
	ruleUnreadable ruleState = "unreadable" // Windows Firewall could not be read
)

func (s ruleState) known() bool {
	switch s {
	case ruleAllowed, ruleMissing, ruleShieldsUp, rulePolicy, ruleBlockRule, ruleUnreadable:
		return true
	}
	return false
}

// public is the state the shells read: the three ways a rule is defeated are one, "blocked", and its sentence says which.
func (s ruleState) public() string {
	switch s {
	case ruleShieldsUp, rulePolicy, ruleBlockRule:
		return "blocked"
	}
	return string(s)
}

type ruleFacts struct {
	Port  int       `json:"port"`
	State ruleState `json:"state"`
}

// firewallRuleStatus is `firewallRule` in `agent-remote status --json` on Windows: the state of the rule and Go's sentence about it. It
// is null until the rule has been looked at for the port in use (enabling and `status --check-firewall` look), and absent elsewhere.
type firewallRuleStatus struct {
	State   string `json:"state"`
	Message string `json:"message"`
}

// ruleStatusFor is what is true of the rule given whether phone access is on, in the words Windows' firewall has for it.
func ruleStatusFor(enabled bool, port int, state ruleState) *firewallRuleStatus {
	var message string
	switch {
	case state == ruleAllowed && enabled:
		message = fmt.Sprintf("Windows Firewall lets phones on your private network reach port %d.", port)
	case state == ruleAllowed:
		message = "A Windows Firewall rule for phone access is still in place. Turn phone access on and off again to remove it."
	case state == ruleMissing && enabled:
		message = "Windows Firewall has no rule for phone access, so phones cannot connect. Turn phone access off and on again to add it."
	case state == ruleMissing:
		message = "Phone access is off, so Windows Firewall needs no rule."
	case state == ruleShieldsUp:
		message = "Windows Firewall blocks all incoming connections on private networks, so phones cannot connect. Turn off \"Block all incoming connections\" for the Private profile in Windows Security."
	case state == rulePolicy:
		message = "Group Policy makes Windows Firewall ignore locally created rules on private networks, so a phone cannot be allowed in. Ask the administrator of this computer to allow it."
	case state == ruleBlockRule:
		message = "A Windows Firewall Block rule overrides the rule for phone access. Remove it in Windows Defender Firewall with Advanced Security (Inbound Rules)."
	default:
		message = "Windows Firewall could not be read, so whether phones can connect is not known."
	}
	return &firewallRuleStatus{State: state.public(), Message: message}
}

// withFirewallRule adds `firewallRule` to a status where Windows Firewall is Go's to manage; elsewhere the key does not exist.
func withFirewallRule(document map[string]any, rule *firewallRuleStatus) map[string]any {
	document["firewallRule"] = rule
	return document
}

// recordRule keeps what the firewall was found to be for the port. A write that fails shows nothing later, never something untrue.
func (c *controller) recordRule(port int, state ruleState) {
	_ = writePrivate(c.p.firewallFile, ruleFacts{Port: port, State: state})
}

// storedRule is the status of the rule as last found, if that was for the port in use now; a file that is not exactly these facts is
// nothing.
func (c *controller) storedRule(settings *Settings) *firewallRuleStatus {
	var facts ruleFacts
	if settings == nil || readPrivate(c.p.firewallFile, &facts) != nil || facts.Port != settings.Port || !facts.State.known() {
		return nil
	}
	return ruleStatusFor(settings.Enabled, settings.Port, facts.State)
}

// checkRule looks at the firewall again, as the page does when it opens and on Refresh, after the person may have changed it by hand. It
// asks for nothing: reading needs no administrator rights.
func (c *controller) checkRule() {
	settings, err := loadSettings(c.p)
	if err != nil || settings == nil {
		return
	}
	program, err := os.Executable()
	if err != nil {
		return
	}
	c.recordRule(settings.Port, c.firewall.check(program, settings.Port))
}
