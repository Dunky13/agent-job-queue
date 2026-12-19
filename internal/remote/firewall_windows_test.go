//go:build windows

package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestWindowsFirewallRealRules adds, reads, repairs drift in, and deletes a real rule through the
// same scripts and PowerShell the product uses. The runner is an elevated administrator, so no
// prompt is shown; a program path with spaces proves the quoting.
func TestWindowsFirewallRealRules(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("the real rule needs an elevated token, as the CI runner has")
	}
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	id := "AgentQueue.Test." + hex.EncodeToString(random[:])
	// The runner's temporary directory has an 8.3 short name (RUNNER~1); the rule needs the long path.
	directory := filepath.Join(t.TempDir(), "Agent Queue test")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(directory, "agent remote.exe")
	if err := os.WriteFile(program, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rules := newWindowsRules(context.Background(), id, 0)
	long, err := rules.longPath(program)
	if err != nil {
		t.Fatal(err)
	}
	program = long
	t.Cleanup(func() { _ = rules.remove(true) })

	if err := rules.ensure(program, 28743, true); err != nil {
		diagnosis, diagnosisErr := powershellOutput(context.Background(), "$ErrorActionPreference='Continue'; 'admin=' + ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole('Administrators'); 'mps=' + (Get-Service MpsSvc).Status; Get-NetFirewallProfile | ForEach-Object { $_.Name + '=' + $_.Enabled }")
		t.Fatalf("add: %.600v\ndiagnosis: %s %v", err, diagnosis, diagnosisErr)
	}
	report, err := rules.list(program)
	if err != nil || len(report.Rules) != 1 || !report.Rules[0].matches(program, 28743) {
		t.Fatalf("read back: %+v %v", report, err)
	}
	if err := rules.ensure(program, 28743, false); err != nil {
		t.Fatalf("a correct rule needed a change: %v", err)
	}

	drift, err := powershellOutput(context.Background(), "Set-NetFirewallRule -Name '"+id+"' -RemoteAddress Any -Enabled False")
	if err != nil {
		t.Fatalf("drift: %v %s", err, drift)
	}
	if err := rules.ensure(program, 28743, false); err != errFirewallNeedsChange {
		t.Fatalf("drift went unnoticed: %v", err)
	}
	if err := rules.ensure(program, 28743, true); err != nil {
		t.Fatalf("repair: %v", err)
	}

	block := "New-NetFirewallRule -Name '" + id + ".Block' -DisplayName 'test block' -Direction Inbound -Action Block -Program '" + strings.ReplaceAll(program, "'", "''") + "' -Profile Any | Out-Null"
	if out, err := powershellOutput(context.Background(), block); err != nil {
		t.Fatalf("block rule: %v %s", err, out)
	}
	err = rules.ensure(program, 28743, true)
	_, cleanup := powershellOutput(context.Background(), "Remove-NetFirewallRule -Name '"+id+".Block'")
	if err == nil || !strings.Contains(err.Error(), "Block rule") || cleanup != nil {
		t.Fatalf("a Block rule was not refused: %v %v", err, cleanup)
	}

	if err := rules.remove(true); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if report, err := rules.list(program); err != nil || len(report.Rules) != 0 {
		t.Fatalf("still there: %+v %v", report, err)
	}
}

func TestWindowsFirewallExitCodesAreExplained(t *testing.T) {
	if got := describeExit(exitCmdlet, true); !strings.Contains(got, "could not be read") {
		t.Errorf("a failed read: %q", got)
	}
	if got := describeExit(exitCmdlet, false); !strings.Contains(got, "refused the change") {
		t.Errorf("a failed change: %q", got)
	}
	if got := describeExit(exitRestricted, true); !strings.Contains(got, "AppLocker") {
		t.Errorf("restricted language: %q", got)
	}
	if describeExit(1, true) != "" {
		t.Error("an exit code of PowerShell's own was explained as ours")
	}
}
