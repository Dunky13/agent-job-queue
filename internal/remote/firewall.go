package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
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
	// errFirewallLeftover is what an update reports for a rule it may not remove without a prompt.
	errFirewallLeftover = errors.New("Phone access is off, but its Windows Firewall rule remains. Run agent-remote disable to remove it")
)

// firewallControl keeps the firewall in line with phone access. It is nil where there is none.
// ensure and remove ask for administrator rights at most once, and never when prompt is false.
type firewallControl interface {
	ensure(program string, port int, prompt bool) error
	remove(prompt bool) error
	// check reads the rule and what could defeat it, never asks for administrator rights, and says what it found as a fact: what it
	// could not read is ruleUnreadable, not a failure.
	check(program string, port int) ruleState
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

// firewallProfile is the Private profile as the system enforces it (Group Policy included).
type firewallProfile struct {
	Enabled                 string
	AllowInboundRules       string
	AllowLocalFirewallRules string
}

type firewallReport struct {
	Rules   []firewallRule
	Private firewallProfile
}

// decodeFirewallReport reads the reader's JSON strictly: no other keys, and the identifying
// fields present, so a changed shape fails visibly instead of reading as "no rule".
func decodeFirewallReport(data []byte) (firewallReport, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var report firewallReport
	if err := decoder.Decode(&report); err != nil || decoder.More() || report.Rules == nil {
		return firewallReport{}, errors.New("Windows Firewall reported its rules in an unexpected form")
	}
	for _, rule := range report.Rules {
		if rule.Name == "" || rule.Enabled == "" || rule.Direction == "" || rule.Action == "" {
			return firewallReport{}, errors.New("Windows Firewall reported a rule without its identity")
		}
	}
	if report.Private.Enabled == "" {
		return firewallReport{}, errors.New("Windows Firewall reported no Private profile")
	}
	return report, nil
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

// portCovers is whether a rule's local port list ("Any", "80", "8000-9000", "80,443") names the port.
func portCovers(list string, port int) bool {
	if list == "" || strings.EqualFold(list, "Any") {
		return true
	}
	for _, item := range strings.Split(list, ",") {
		low, high, isRange := strings.Cut(strings.TrimSpace(item), "-")
		first, err := strconv.Atoi(low)
		if err != nil {
			continue
		}
		last := first
		if isRange {
			if last, err = strconv.Atoi(high); err != nil {
				continue
			}
		}
		if first <= port && port <= last {
			return true
		}
	}
	return false
}

// blocks is an enabled inbound Block rule, for the program or for any program, that applies to TCP
// on the port on private networks. Block beats Allow, and Windows makes one when a user cancels its "blocked some
// features" dialog.
func (r firewallRule) blocks(program string, port int) bool {
	profile, protocol := strings.ToLower(r.Profile), strings.ToLower(r.Protocol)
	anyProgram := r.Program == "" || strings.EqualFold(r.Program, "Any")
	return strings.EqualFold(r.Enabled, "True") && strings.EqualFold(r.Direction, "Inbound") && strings.EqualFold(r.Action, "Block") &&
		(anyProgram || samePath(r.Program, program)) && (strings.Contains(profile, "private") || profile == "any" || profile == "all") &&
		(protocol == "tcp" || protocol == "any" || protocol == "") && portCovers(r.LocalPort, port)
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

// The exit codes of an elevated script, which cannot report its error text: it runs in a window
// of its own.
const (
	exitModuleLoad = 2
	exitCmdlet     = 3
	exitRestricted = 4
)

// scriptPrelude runs before anything of the module's. An elevated PowerShell otherwise autoloads
// the cmdlets through PSModulePath, whose first entry is the user's own writable module
// directory, so the search path is pinned to the system's and the module imported from there, and
// every cmdlet is then called module-qualified. Nothing before the pin is a command at all: even
// Join-Path would be found through the user's PATH and PSModulePath.
const scriptPrelude = `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
if ($ExecutionContext.SessionState.LanguageMode -ne 'FullLanguage') { exit 4 }
try {
  $env:PSModulePath = "$PSHOME\Modules"
  Import-Module "$PSHOME\Modules\NetSecurity\NetSecurity.psd1"
} catch { exit 2 }
function Ignore-Missing($failures) { foreach ($failure in $failures) { if ($failure.CategoryInfo.Category -ne 'ObjectNotFound') { throw $failure } } }
`

// script is a prelude and a body whose failure ends in exit 3. Reads see the same exit codes.
func script(body string) string {
	return scriptPrelude + "try {\n" + body + "\n} catch { [Console]::Error.WriteLine($_.Exception.Message); exit 3 }"
}

// readScript lists our rule (as stored) and every enabled inbound Block rule in effect for the
// program (Group Policy included), with the Private profile's own settings, as one JSON object.
// A failure that is not "nothing found" is an error, never an empty result. Only Block rules can
// defeat ours, so no other rule is listed.
func readScript(id, program string) (string, error) {
	quotedID, err := psQuote(id)
	if err != nil {
		return "", err
	}
	quotedProgram, err := psQuote(program)
	if err != nil {
		return "", err
	}
	return script(`[Console]::OutputEncoding = [Text.Encoding]::UTF8
$program = ` + quotedProgram + `
$found = @{}
foreach ($rule in @(NetSecurity\Get-NetFirewallRule -Name (` + quotedID + ` + '*') -PolicyStore PersistentStore -ErrorAction SilentlyContinue -ErrorVariable stored)) { if ($rule.Name -eq ` + quotedID + `) { $found['stored|' + $rule.Name] = $rule } }
Ignore-Missing $stored
if ($program -ne '') {
  foreach ($rule in @(NetSecurity\Get-NetFirewallRule -PolicyStore ActiveStore -Direction Inbound -Action Block -Enabled True -ErrorAction SilentlyContinue -ErrorVariable blocking)) {
    $app = $rule | NetSecurity\Get-NetFirewallApplicationFilter
    $named = [Environment]::ExpandEnvironmentVariables([string]$app.Program)
    if ($named -ieq $program -or $named -ieq 'Any' -or $named -eq '') { $found['active|' + $rule.Name] = $rule }
  }
  Ignore-Missing $blocking
}
$rules = @(foreach ($rule in $found.Values) {
  $app = $rule | NetSecurity\Get-NetFirewallApplicationFilter
  $port = $rule | NetSecurity\Get-NetFirewallPortFilter
  $address = $rule | NetSecurity\Get-NetFirewallAddressFilter
  [pscustomobject]@{
    Name = [string]$rule.Name; Enabled = [string]$rule.Enabled; Direction = [string]$rule.Direction
    Action = [string]$rule.Action; Profile = [string]$rule.Profile; Protocol = [string]$port.Protocol
    LocalPort = (@($port.LocalPort) -join ','); Program = [Environment]::ExpandEnvironmentVariables([string]$app.Program)
    RemoteAddress = (@($address.RemoteAddress) -join ','); EdgeTraversal = [string]$rule.EdgeTraversalPolicy
  }
})
$private = NetSecurity\Get-NetFirewallProfile -PolicyStore ActiveStore -Name Private
ConvertTo-Json -Compress -Depth 4 -InputObject ([pscustomobject]@{
  Rules = @($rules)
  Private = [pscustomobject]@{ Enabled = [string]$private.Enabled; AllowInboundRules = [string]$private.AllowInboundRules; AllowLocalFirewallRules = [string]$private.AllowLocalFirewallRules }
})`), nil
}

// drivePath is a full path that starts at a drive letter, which is what the firewall takes for a program (the long path of this process).
var drivePath = regexp.MustCompile(`^[A-Za-z]:\\[^\x00-\x1f]+$`)

// installScript replaces the rule in one elevated run. The fixed Name means a second run
// rewrites it rather than adding another.
func installScript(id, program string, port int) (string, error) {
	// Nothing user-controlled reaches an elevated script unchecked: the port is one the service may bind and the program a drive path.
	if port < 1024 || port > 65535 {
		return "", errors.New("The phone-access port for the firewall rule is not from 1024 to 65535")
	}
	if !drivePath.MatchString(program) {
		return "", errors.New("The program for the firewall rule is not a full path on a drive")
	}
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
	return script(`NetSecurity\Remove-NetFirewallRule -Name ` + quotedID + ` -ErrorAction SilentlyContinue -ErrorVariable removed
Ignore-Missing $removed
NetSecurity\New-NetFirewallRule -Name ` + quotedID + ` -DisplayName ` + display + ` -Direction Inbound -Action Allow -Protocol TCP -LocalPort ` + strconv.Itoa(port) + ` -Program ` + quotedProgram + ` -Profile Private -RemoteAddress LocalSubnet -EdgeTraversalPolicy Block -Enabled True | Out-Null`), nil
}

func removeScript(id string) (string, error) {
	quotedID, err := psQuote(id)
	if err != nil {
		return "", err
	}
	return script(`NetSecurity\Remove-NetFirewallRule -Name ` + quotedID + ` -ErrorAction SilentlyContinue -ErrorVariable removed
Ignore-Missing $removed`), nil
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

func (r *rules) list(program string) (firewallReport, error) {
	script, err := readScript(r.id, program)
	if err != nil {
		return firewallReport{}, err
	}
	output, err := r.read(script)
	if err != nil {
		return firewallReport{}, err
	}
	return decodeFirewallReport(output)
}

// state is what our rule is (allowed when exactly right, changed when it is ours by name but not as made), and an error when something would defeat it: a Block
// rule, "block all incoming connections" on the Private profile, or Group Policy ignoring local rules.
func (r *rules) state(program string, port int) (found ruleState, err error) {
	report, err := r.list(program)
	if err != nil {
		return ruleUnreadable, err
	}
	if strings.EqualFold(report.Private.AllowInboundRules, "False") {
		return ruleShieldsUp, &firewallBlocked{ruleShieldsUp, "Windows Firewall blocks all incoming connections on private networks (shields up). Turn off \"Block all incoming connections\" for the Private profile in Windows Security, then enable phone access again"}
	}
	if strings.EqualFold(report.Private.AllowLocalFirewallRules, "False") {
		return rulePolicy, &firewallBlocked{rulePolicy, "Group Policy makes Windows Firewall ignore locally created rules on private networks, so a phone cannot be allowed in. Ask the administrator of this computer to allow it"}
	}
	var ours []firewallRule
	for _, rule := range report.Rules {
		// A rule of our name that is not a Block is ours; one that blocks is something that defeats ours, wherever it came from (a Group
		// Policy Block rule can carry our name, and the script keeps it apart from our stored rule for that).
		if rule.Name == r.id && !strings.EqualFold(rule.Action, "Block") {
			ours = append(ours, rule)
		} else if rule.blocks(program, port) {
			return ruleBlockRule, &firewallBlocked{ruleBlockRule, fmt.Sprintf("Windows Firewall has a Block rule named %q for %s, which overrides any allow rule. Remove it in Windows Defender Firewall with Advanced Security (Inbound Rules), or run Remove-NetFirewallRule -Name %s as an administrator, then enable phone access again", rule.Name, program, rule.Name)}
		}
	}
	switch {
	case len(ours) == 0:
		return ruleMissing, nil
	case len(ours) == 1 && ours[0].matches(program, port):
		return ruleAllowed, nil
	}
	// Ours by name, but edited, widened or disabled: not the rule that was made, and never reported as it. (More than one cannot be read
	// from the stored rules, whose names are unique; if a report ever had two, it is not the rule that was made either.)
	return ruleChanged, nil
}

// firewallBlocked is a state in which no rule of ours could let a phone in. It reads as the sentence that says why, and carries which
// of the three it is, so the answer can be kept as a fact.
type firewallBlocked struct {
	reason  ruleState
	message string
}

func (e *firewallBlocked) Error() string { return e.message }

func (r *rules) check(program string, port int) ruleState {
	if r.longPath != nil {
		long, err := r.longPath(program)
		if err != nil {
			return ruleUnreadable
		}
		program = long
	}
	found, err := r.state(program, port)
	var blocked *firewallBlocked
	switch {
	case errors.As(err, &blocked):
		return blocked.reason
	case err != nil:
		return ruleUnreadable
	}
	return found
}

func (r *rules) ensure(program string, port int, prompt bool) error {
	if r.longPath != nil {
		long, err := r.longPath(program)
		if err != nil {
			return err
		}
		program = long
	}
	if found, err := r.state(program, port); err != nil || found == ruleAllowed {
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
	if found, err := r.state(program, port); err != nil || found != ruleAllowed {
		return errors.Join(errors.New("The Windows Firewall rule for phone access is not as intended after the change"), err)
	}
	return nil
}

func (r *rules) remove(prompt bool) error {
	report, err := r.list("")
	if err != nil {
		return err
	}
	if len(report.Rules) == 0 {
		return nil
	}
	if !prompt {
		return errFirewallLeftover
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
	if report, err = r.list(""); err != nil || len(report.Rules) != 0 {
		return errors.Join(errors.New("The Windows Firewall rule for phone access was not removed"), err)
	}
	return nil
}
