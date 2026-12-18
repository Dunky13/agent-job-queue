//go:build unix

package backend

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var preGoTraces = map[string]func(t *testing.T, install *installer){
	"python": func(t *testing.T, install *installer) {
		integrationTestWrite(t, filepath.Join(install.root, "agent_heavy.py"), []byte("raise RuntimeError('must not execute')\n"))
	},
	"pueue state": func(t *testing.T, install *installer) {
		integrationTestWrite(t, filepath.Join(install.state, "pueue/state.json"), []byte(`{"tasks":{}}`))
	},
	"compressed pueue state": func(t *testing.T, install *installer) {
		integrationTestWrite(t, filepath.Join(install.state, "pueue/state.json.gz"), []byte("never decompressed"))
	},
	"pueued service": func(t *testing.T, install *installer) {
		if err := installDirectory(install.launch); err != nil {
			t.Fatal(err)
		}
		raw := Object{"Label": "io.went.agent-heavy", "ProgramArguments": []string{"/opt/homebrew/bin/pueued", "--config", filepath.Join(install.config, "pueue.yml")}}
		if err := install.writePlist(filepath.Join(install.launch, "io.went.agent-heavy.plist"), raw); err != nil {
			t.Fatal(err)
		}
	},
}

func TestInstallerRefusesPreGoInstallWithoutChanges(t *testing.T) {
	for name, leave := range preGoTraces {
		t.Run(name, func(t *testing.T) {
			f := installTestFixture(t)
			leave(t, f.installer)
			before := installTreeWitness(t, f.installer.home)
			ctx := context.Background()
			report := f.installer.preflight(ctx)
			if len(report.Issues) != 1 || report.Issues[0].ID != "pre-go-install" || !strings.Contains(report.Issues[0].Detail, "reinstall Agent Queue from the DMG") || !strings.Contains(report.Issues[0].Detail, "#remove-a-pre-go-install") {
				t.Fatalf("pre-Go install was not explained: %+v", report)
			}
			var preGo *installPreGoError
			var review *installReviewError
			if err := f.run(t); !errors.As(err, &preGo) {
				t.Fatalf("setup accepted a pre-Go install: %v", err)
			}
			if err := f.installer.recover(ctx, "repair-service", nil); !errors.As(err, &preGo) {
				t.Fatalf("recovery accepted a pre-Go install: %v", err)
			}
			if err := f.installer.repairAndExecute(ctx); !errors.As(err, &review) || !strings.Contains(err.Error(), "from the DMG") {
				t.Fatalf("automatic setup did not stop for review: %v", err)
			}
			if !reflect.DeepEqual(before, installTreeWitness(t, f.installer.home)) || len(f.calls) != 0 {
				t.Fatal("refusal changed the old install", f.calls)
			}
		})
	}
}

func TestInstallerReportsUnreadablePreGoEvidence(t *testing.T) {
	f := installTestFixture(t)
	integrationTestWrite(t, filepath.Join(f.installer.launch, "io.went.agent-heavy.plist"), []byte("not a property list"))
	report := f.installer.preflight(context.Background())
	if len(report.Issues) != 1 || report.Issues[0].ID != "configuration-invalid" {
		t.Fatalf("unreadable launch agent was ignored: %+v", report)
	}
}

// Older Go builds kept these files after moving a queue off Pueue.
func TestInstallerIgnoresPueueLeftoversOfGoInstalls(t *testing.T) {
	for _, current := range []string{"queue store", "installation record"} {
		t.Run(current, func(t *testing.T) {
			f := installTestFixture(t)
			install := f.installer
			if current == "installation record" {
				if err := f.run(t); err != nil {
					t.Fatal(err)
				}
			} else {
				installOlderEmbedded(t, install)
				store, err := openQueueStore(install.state, true)
				if err != nil {
					t.Fatal(err)
				}
				store.close()
			}
			preGoTraces["pueue state"](t, install)
			preGoTraces["python"](t, install)
			config := filepath.Join(install.config, "pueue.yml")
			integrationTestWrite(t, config, []byte("retained: [never parsed"))
			if err := f.run(t); err != nil {
				t.Fatal(err)
			}
			if string(integrationTestRead(t, config)) != "retained: [never parsed" {
				t.Fatal("setup rewrote a retained configuration")
			}
		})
	}
}
