package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// firewallRuleID is the one inbound rule phone access owns on Windows (ADR 0015). It is the
// rule's Name, which Windows keeps unique, so a second rule can never appear beside it.
const firewallRuleID = "AgentQueue.PhoneAccess"

const firewallDisplayName = "Agent Queue phone access"

var (
	// errFirewallDeclined is a refused elevation prompt; phone access stays off.
	errFirewallDeclined = errors.New("Windows Firewall access was declined, so phone access stays off. Turn it on again and accept the administrator prompt to allow phone connections")
	// errFirewallRemovalDeclined leaves the rule in place, though nothing listens behind it any more.
	errFirewallRemovalDeclined = errors.New("Phone access is off, but the administrator prompt to remove its Windows Firewall rule was declined, so the rule remains. Run agent-remote disable again to remove it")
	// errFirewallNeedsChange is what an update reports: it never asks for administrator rights.
	errFirewallNeedsChange = errors.New("Phone access is off because its Windows Firewall rule needs a change that requires administrator approval. Run agent-remote enable to allow it")
)

// firewallControl keeps the firewall in line with phone access. It is nil where there is none.
// ensure asks for administrator rights at most once, and never when prompt is false.
type firewallControl interface {
	ensure(program string, port int, prompt bool) error
	remove() error
}

// firewallRule is one rule as the reader reports it. Every value is the text PowerShell prints
// for the NetSecurity enumerations, which does not depend on the display language.
type firewallRule struct {
	Name          string
	Enabled       string
	Direction     string
	Action        string
	Profile       string
	Protocol      string
	LocalPort     string
	Program       string
	RemoteAddress string
	EdgeTraversal string
}

// decodeFirewallRules reads the reader's JSON array strictly: no other keys, and the identifying
// fields present, so a changed shape fails visibly instead of reading as "no rule".
func decodeFirewallRules(data []byte) ([]firewallRule, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var found []firewallRule
	if err := decoder.Decode(&found); err != nil || decoder.More() {
		return nil, errors.New("Windows Firewall reported its rules in an unexpected form")
	}
	for _, rule := range found {
		if rule.Name == "" || rule.Enabled == "" || rule.Direction == "" || rule.Action == "" {
			return nil, errors.New("Windows Firewall reported a rule without its identity")
		}
	}
	return found, nil
}

func samePath(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

// matches is the exact rule: inbound TCP to the phone-access port, for the program only, on
// private networks only, from the local subnet only, with no edge traversal. Anything looser,
// tighter or disabled is drift.
func (r firewallRule) matches(program string, port int) bool {
	return strings.EqualFold(r.Enabled, "True") && strings.EqualFold(r.Direction, "Inbound") && strings.EqualFold(r.Action, "Allow") &&
		strings.EqualFold(r.Protocol, "TCP") && r.LocalPort == strconv.Itoa(port) && samePath(r.Program, program) &&
		strings.EqualFold(r.Profile, "Private") && strings.EqualFold(r.RemoteAddress, "LocalSubnet") && strings.EqualFold(r.EdgeTraversal, "Block")
}

// blocks is an enabled inbound Block rule for the program that applies on private networks.
// Block beats Allow, and Windows makes one when a user cancels its "blocked some features" dialog.
func (r firewallRule) blocks(program string) bool {
	profile := strings.ToLower(r.Profile)
	return strings.EqualFold(r.Enabled, "True") && strings.EqualFold(r.Direction, "Inbound") && strings.EqualFold(r.Action, "Block") &&
		samePath(r.Program, program) && (strings.Contains(profile, "private") || profile == "any" || profile == "all")
}

// psQuote is a PowerShell single-quoted literal. PowerShell reads the typographic single quotes
// as quotes too, so each is doubled like the ASCII one.
func psQuote(value string) (string, error) {
	for _, r := range value {
		if r < 0x20 {
			return "", errors.New("A control character cannot be part of a firewall rule")
		}
	}
	var quoted strings.Builder
	quoted.WriteByte('\'')
	for _, r := range value {
		quoted.WriteRune(r)
		if r == '\'' || r >= 0x2018 && r <= 0x201b {
			quoted.WriteRune(r)
		}
	}
	quoted.WriteByte('\'')
	return quoted.String(), nil
}

// readScript lists the named rule and every enabled inbound Block rule for the program, as one
// JSON array. Only the Block rules can defeat ours, and listing every rule's filters is slow and
// fails with "Provider load failure" on machines with many rules.
func readScript(id, program string) (string, error) {
	quotedID, err := psQuote(id)
	if err != nil {
		return "", err
	}
	quotedProgram, err := psQuote(program)
	if err != nil {
		return "", err
	}
	return `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$program = ` + quotedProgram + `
$found = @{}
foreach ($rule in @(Get-NetFirewallRule -Name ` + quotedID + ` -ErrorAction SilentlyContinue)) { $found[$rule.Name] = $rule }
if ($program -ne '') {
  foreach ($rule in @(Get-NetFirewallRule -Direction Inbound -Action Block -Enabled True -ErrorAction SilentlyContinue)) {
    if (($rule | Get-NetFirewallApplicationFilter).Program -ieq $program) { $found[$rule.Name] = $rule }
  }
}
$rules = @(foreach ($rule in $found.Values) {
  $app = $rule | Get-NetFirewallApplicationFilter
  $port = $rule | Get-NetFirewallPortFilter
  $address = $rule | Get-NetFirewallAddressFilter
  [pscustomobject]@{
    Name = [string]$rule.Name; Enabled = [string]$rule.Enabled; Direction = [string]$rule.Direction
    Action = [string]$rule.Action; Profile = [string]$rule.Profile; Protocol = [string]$port.Protocol
    LocalPort = (@($port.LocalPort) -join ','); Program = [string]$app.Program
    RemoteAddress = (@($address.RemoteAddress) -join ','); EdgeTraversal = [string]$rule.EdgeTraversalPolicy
  }
})
ConvertTo-Json -InputObject $rules -Compress`, nil
}

// installScript replaces the rule in one elevated run. The fixed Name means a second run
// rewrites it rather than adding another.
func installScript(id, program string, port int) (string, error) {
	quotedID, err := psQuote(id)
	if err != nil {
		return "", err
	}
	quotedProgram, err := psQuote(program)
	if err != nil {
		return "", err
	}
	display, err := psQuote(firewallDisplayName)
	if err != nil {
		return "", err
	}
	return `$ErrorActionPreference = 'Stop'
Remove-NetFirewallRule -Name ` + quotedID + ` -ErrorAction SilentlyContinue
New-NetFirewallRule -Name ` + quotedID + ` -DisplayName ` + display + ` -Direction Inbound -Action Allow -Protocol TCP -LocalPort ` + strconv.Itoa(port) + ` -Program ` + quotedProgram + ` -Profile Private -RemoteAddress LocalSubnet -EdgeTraversalPolicy Block -Enabled True | Out-Null`, nil
}

func removeScript(id string) (string, error) {
	quotedID, err := psQuote(id)
	if err != nil {
		return "", err
	}
	return "$ErrorActionPreference = 'Stop'\nRemove-NetFirewallRule -Name " + quotedID + " -ErrorAction SilentlyContinue", nil
}

// rules is the firewall behind its two seams: read runs PowerShell without elevation, and write
// runs one script with elevation, which is one prompt.
type rules struct {
	id    string
	read  func(script string) ([]byte, error)
	write func(script string) error
	// longPath turns an 8.3 short name into the long path, which the firewall requires; nil keeps the path.
	longPath func(string) (string, error)
}

func (r *rules) list(program string) ([]firewallRule, error) {
	script, err := readScript(r.id, program)
	if err != nil {
		return nil, err
	}
	output, err := r.read(script)
	if err != nil {
		return nil, err
	}
	return decodeFirewallRules(output)
}

// state is whether our rule is exactly right, and an error when a Block rule would defeat it.
func (r *rules) state(program string, port int) (ok bool, err error) {
	found, err := r.list(program)
	if err != nil {
		return false, err
	}
	var ours []firewallRule
	for _, rule := range found {
		if rule.Name == r.id {
			ours = append(ours, rule)
		} else if rule.blocks(program) {
			return false, fmt.Errorf("Windows Firewall has a Block rule named %q for %s, which overrides any allow rule. Remove it in Windows Defender Firewall with Advanced Security (Inbound Rules), or run Remove-NetFirewallRule -Name %s as an administrator, then enable phone access again", rule.Name, program, rule.Name)
		}
	}
	return len(ours) == 1 && ours[0].matches(program, port), nil
}

func (r *rules) ensure(program string, port int, prompt bool) error {
	if r.longPath != nil {
		long, err := r.longPath(program)
		if err != nil {
			return err
		}
		program = long
	}
	if ok, err := r.state(program, port); err != nil || ok {
		return err
	}
	if !prompt {
		return errFirewallNeedsChange
	}
	script, err := installScript(r.id, program, port)
	if err != nil {
		return err
	}
	if err := r.write(script); err != nil {
		return err
	}
	if ok, err := r.state(program, port); err != nil || !ok {
		return errors.Join(errors.New("The Windows Firewall rule for phone access is not as intended after the change"), err)
	}
	return nil
}

func (r *rules) remove() error {
	found, err := r.list("")
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return nil
	}
	script, err := removeScript(r.id)
	if err != nil {
		return err
	}
	if err := r.write(script); err != nil {
		if errors.Is(err, errFirewallDeclined) {
			return errFirewallRemovalDeclined
		}
		return err
	}
	if found, err = r.list(""); err != nil || len(found) != 0 {
		return errors.Join(errors.New("The Windows Firewall rule for phone access was not removed"), err)
	}
	return nil
}
