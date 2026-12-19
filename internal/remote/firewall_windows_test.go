//go:build windows

package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	// GitHub's Windows images leave the Windows Firewall service stopped, and the NetSecurity
	// provider fails to load until it runs.
	if out, err := powershellOutput(context.Background(), "$ErrorActionPreference='Stop'; Set-Service MpsSvc -StartupType Manual; Start-Service MpsSvc"); err != nil {
		t.Fatalf("cannot start the Windows Firewall service: %v %s", err, out)
	}
	var random [6]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	id := "AgentQueue.Test." + hex.EncodeToString(random[:])
	program := filepath.Join(t.TempDir(), "Agent Queue test", "agent remote.exe")
	rules := newWindowsRules(context.Background(), id, 0)
	t.Cleanup(func() { _ = rules.remove() })

	if err := rules.ensure(program, 28743, true); err != nil {
		diagnosis, diagnosisErr := powershellOutput(context.Background(), "$ErrorActionPreference='Continue'; 'admin=' + ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole('Administrators'); 'mps=' + (Get-Service MpsSvc).Status; Get-NetFirewallProfile | ForEach-Object { $_.Name + '=' + $_.Enabled }")
		t.Fatalf("add: %.600v\ndiagnosis: %s %v", err, diagnosis, diagnosisErr)
	}
	found, err := rules.list(program)
	if err != nil || len(found) != 1 || !found[0].matches(program, 28743) {
		t.Fatalf("read back: %+v %v", found, err)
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

	if err := rules.remove(); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if found, err := rules.list(program); err != nil || len(found) != 0 {
		t.Fatalf("still there: %+v %v", found, err)
	}
}
