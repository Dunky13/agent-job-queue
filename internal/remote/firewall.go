package remote

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// firewallRuleName is the one inbound rule phone access owns on Windows (ADR 0015).
const firewallRuleName = "Agent Queue phone access"

// errFirewallDeclined is a refused elevation prompt; phone access stays off.
var errFirewallDeclined = errors.New("Windows Firewall access was declined, so phone access stays off. Turn it on again and accept the administrator prompt to allow phone connections")

// firewallControl keeps the firewall in line with phone access. It is nil where there is none.
type firewallControl interface {
	ensure(program string, port int) error
	remove() error
}

// appliedRule is what the rule was last made to say. netsh's exit status says whether the rule
// exists, but its text is localized, so the program and port are remembered here instead.
type appliedRule struct {
	Program string `json:"program"`
	Port    int    `json:"port"`
}

// The rule is the narrowest that works: inbound TCP to the phone-access port, only for the
// program, only on private networks.
func ruleScope(program string, port int) []string {
	return []string{"program=" + program, "protocol=TCP", "localport=" + strconv.Itoa(port), "profile=private", "enable=yes"}
}

func ruleArguments(verb string, rest ...string) []string {
	return append([]string{"advfirewall", "firewall", verb, "rule", "name=" + firewallRuleName, "dir=in"}, rest...)
}

func firewallAddArguments(program string, port int) []string {
	return ruleArguments("add", append([]string{"action=allow"}, ruleScope(program, port)...)...)
}

// firewallSetArguments rewrites the existing rule in place, so a changed port or program is one command.
func firewallSetArguments(program string, port int) []string {
	return ruleArguments("set", append([]string{"new"}, ruleScope(program, port)...)...)
}

func firewallDeleteArguments() []string { return ruleArguments("delete") }
func firewallShowArguments() []string   { return ruleArguments("show") }

// rules is the firewall behind its seams: query runs netsh without elevation and reports whether
// it succeeded, elevated runs netsh once with elevation, and load, save and clear keep appliedRule.
type rules struct {
	query    func([]string) (bool, error)
	elevated func([]string) error
	load     func() (*appliedRule, error)
	save     func(appliedRule) error
	clear    func() error
}

func (r *rules) ensure(program string, port int) error {
	want := appliedRule{Program: program, Port: port}
	exists, err := r.query(firewallShowArguments())
	if err != nil {
		return err
	}
	applied, err := r.load()
	if err != nil {
		return err
	}
	if exists && applied != nil && *applied == want {
		return nil
	}
	arguments := firewallAddArguments(program, port)
	if exists {
		arguments = firewallSetArguments(program, port)
	}
	if err := r.elevated(arguments); err != nil {
		return err
	}
	if exists, err = r.query(firewallShowArguments()); err != nil || !exists {
		return errors.New("The Windows Firewall rule for phone access was not created")
	}
	return r.save(want)
}

func (r *rules) remove() error {
	exists, err := r.query(firewallShowArguments())
	if err != nil {
		return err
	}
	if exists {
		if err := r.elevated(firewallDeleteArguments()); err != nil {
			return err
		}
		if exists, err = r.query(firewallShowArguments()); err != nil || exists {
			return errors.New("The Windows Firewall rule for phone access was not removed")
		}
	}
	return r.clear()
}

// recordedRules keeps appliedRule in the remote state directory.
func recordedRules(p remotePaths, r *rules) *rules {
	path := filepath.Join(p.state, "firewall.json")
	r.load = func() (*appliedRule, error) {
		var applied appliedRule
		if err := readPrivate(path, &applied); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, fmt.Errorf("Cannot read the firewall record: %w", err)
		}
		return &applied, nil
	}
	r.save = func(applied appliedRule) error { return writePrivate(path, applied) }
	r.clear = func() error { return removeIfExists(path) }
	return r
}
