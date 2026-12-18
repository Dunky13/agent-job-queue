//go:build unix

package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func preflightIDs(report installPreflightReport) map[string]bool {
	ids := map[string]bool{}
	for _, issue := range report.Issues {
		ids[issue.ID] = true
	}
	return ids
}

func installTreeWitness(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		value := info.Mode().String() + info.ModTime().String()
		if info.Mode().IsRegular() {
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(raw)
			value += hex.EncodeToString(sum[:])
		}
		result[path] = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestInstallerPreflightCollectsIndependentBlockersWithoutMutation(t *testing.T) {
	f := installTestFixture(t)
	installOlderEmbeddedBlocked(t, f.installer)
	integrationTestWrite(t, filepath.Join(f.installer.config, "remote.json"), []byte(`{"enabled":true}`))
	holdInstallLock(t, f.installer.state, "install.lock")
	before := installTreeWitness(t, f.installer.home)
	report := f.installer.preflight(context.Background())
	ids := preflightIDs(report)
	for _, id := range []string{"installer-busy", "service-not-ready"} {
		if !ids[id] {
			t.Errorf("missing independent blocker %s: %+v", id, report)
		}
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, f.installer.home)) {
		t.Fatal("read-only preflight changed installation files, modes or timestamps")
	}
	for _, args := range f.calls {
		if len(args) > 1 && (args[1] == "bootout" || args[1] == "bootstrap" || args[1] == "disable") {
			t.Fatalf("preflight mutated service: %v", args)
		}
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"schemaVersion":1`)) || len(raw) > 32*1024 {
		t.Fatalf("unexpected wire report: %s", raw)
	}
}

func TestInstallerPreflightFreshInstallationCreatesNothing(t *testing.T) {
	f := installTestFixture(t)
	before := installTreeWitness(t, f.installer.home)
	report := f.installer.preflight(context.Background())
	if len(report.Issues) != 0 {
		t.Fatalf("fresh installation blocked: %+v", report)
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, f.installer.home)) {
		t.Fatal("fresh preflight created installation state")
	}
}

func TestInstallerPreflightInspectsLocksWithoutCreatingOrRemoving(t *testing.T) {
	f := installTestFixture(t)
	f.older(t)
	filename := filepath.Join(f.installer.state, "install.lock")
	integrationTestWrite(t, filename, []byte("retained lock bytes"))
	fd, err := unix.Open(filename, unix.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	before := installTreeWitness(t, f.installer.home)
	report := f.installer.preflight(context.Background())
	if !preflightIDs(report)["installer-busy"] {
		t.Fatalf("held lock not reported: %+v", report)
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, f.installer.home)) {
		t.Fatal("lock inspection changed private files")
	}
}

func TestInstallerPreflightPrivateSymlinkAndInspectionErrorsFailClosed(t *testing.T) {
	for _, kind := range []string{"symlink", "query-error"} {
		t.Run(kind, func(t *testing.T) {
			f := installTestFixture(t)
			f.older(t)
			if kind == "symlink" {
				target := filepath.Join(f.installer.home, "other")
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(f.installer.state, f.installer.state+".retained"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, f.installer.state); err != nil {
					t.Fatal(err)
				}
			} else {
				f.services.print = func(string) ([]byte, error) { return nil, errors.New("inspection timeout") }
			}
			report := f.installer.preflight(context.Background())
			ids := preflightIDs(report)
			if kind == "symlink" && !ids["private-path-unsafe"] || kind == "query-error" && !ids["managed-setup-blocked"] {
				t.Fatalf("unsafe preflight passed: %+v", report)
			}
		})
	}
}

func TestInstallerPreflightOffersStoppedServiceStart(t *testing.T) {
	f := installTestFixture(t)
	installOlderEmbeddedBlocked(t, f.installer)
	report := f.installer.preflight(context.Background())
	if !preflightIDs(report)["service-not-ready"] {
		t.Fatalf("stopped service not diagnosed: %+v", report)
	}
	if err := f.installer.recover(context.Background(), "repair-service", nil); err != nil {
		t.Fatal(err)
	}
	if !f.loaded["io.went.agent-heavy"] {
		t.Fatal("verified stopped service was not started")
	}
	if want := []string{"service", "bootstrap", filepath.Join(f.installer.launch, "io.went.agent-heavy.plist")}; !slices.ContainsFunc(f.calls, func(call []string) bool { return slices.Equal(call, want) }) {
		t.Fatalf("service started from the wrong definition: %v", f.calls)
	}
}

func TestInstallerRecoveryArgumentParserRejectsAmbiguity(t *testing.T) {
	for _, suffix := range [][]string{{"--preflight"}, {"--json"}, {"--recover", ""}, {"--recover", "unknown"}, {"--recover", "wait"}, {"--recover", "cleanup-job"}, {"--recover", "repair-service", "--job-id", "1"}, {"--recover", "cancel-job", "--job-id", "1"}, {"--recover", "reset-callback"}, {"--disable-phone-access"}, {"--recover", "disable-phone-access"}, {"--keep-custom-callback"}, {"--recover", "cleanup-job", "--job-id", "1", "--job-id", "2"}} {
		if _, err := installParseOptions(append([]string{"--app-bundle", "/Applications/Agent Queue.app"}, suffix...)); err == nil {
			t.Fatalf("ambiguous recovery accepted: %v", suffix)
		}
	}
	for _, suffix := range [][]string{{"--preflight", "--json"}, {"--recover", "cleanup-job", "--job-id", "7"}, {"--recover", "repair-service"}} {
		if _, err := installParseOptions(append([]string{"--app-bundle", "/Applications/Agent Queue.app"}, suffix...)); err != nil {
			t.Fatalf("valid recovery rejected: %v", err)
		}
	}
}

func TestInstallerPreflightReportKeepsUniqueIDsAndBoundedUnicode(t *testing.T) {
	report := installPreflightReport{SchemaVersion: 1, Issues: []installPreflightIssue{}}
	for i := 0; i < 24; i++ {
		path := "/" + strings.Repeat("long-private-directory/", 40) + strconv.Itoa(i)
		index := report.add("private-path-unsafe", "Review ownership", strings.Repeat("例\x00", 1200), path, "reveal")
		if index < 0 {
			t.Fatal("blocker unexpectedly omitted")
		}
		report.Issues[index].Jobs = []installRecoveryJob{{ID: i, Label: strings.Repeat("例", 120), Status: "Paused"}}
	}
	report.compact()
	seen := map[string]bool{}
	for _, issue := range report.Issues {
		if seen[issue.ID] {
			t.Fatal("duplicate issue identity")
		}
		seen[issue.ID] = true
		if !utf8.ValidString(issue.Detail) || strings.ContainsRune(issue.Detail, 0) {
			t.Fatal("invalid display text")
		}
	}
	raw, err := json.Marshal(report)
	if err != nil || len(raw) > 32*1024 || len(report.Issues) != 24 {
		t.Fatalf("report not bounded without dropping blockers: %d %v", len(raw), err)
	}
	if index := report.add("extra", "Jobs", "Detail", ""); index != -1 {
		t.Fatal("full report produced an invalid writable index")
	}
}

func TestInstallerModernUpgradeRejectsMismatchedLoadedServicesBeforeMutation(t *testing.T) {
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources", "io.went.agent-remote"} {
		t.Run(label, func(t *testing.T) {
			f := installTestFixture(t)
			if err := f.run(t); err != nil {
				t.Fatal(err)
			}
			if label == "io.went.agent-remote" {
				f.loaded[label] = true
				integrationTestWrite(t, filepath.Join(f.installer.config, "remote.json"), []byte(`{"enabled":true}`))
			}
			before := installTreeWitness(t, f.installer.root)
			answer := f.services.print
			f.services.print = func(asked string) ([]byte, error) {
				if asked == label {
					return []byte("program = /usr/bin/unrelated\narguments = {\n/usr/bin/unrelated\nserve\n}\n"), nil
				}
				return answer(asked)
			}
			f.services.bootout = func(stopped string) { t.Fatalf("unverified service mutation: bootout %s", stopped) }
			if err := f.run(t); err == nil {
				t.Fatal("mismatched loaded service accepted")
			}
			if !reflect.DeepEqual(before, installTreeWitness(t, f.installer.root)) {
				t.Fatal("unverified service changed installed support")
			}
		})
	}
}

func TestInstallerPreflightSharedNativeWireFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "native", "tests", "fixtures", "bootstrap-preflight.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report installPreflightReport
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != 1 || len(report.Issues) != 2 || len(report.Issues[0].Jobs) != 1 || report.Issues[0].Jobs[0].ID != 8 {
		t.Fatalf("shared fixture shape changed: %+v", report)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var expected, actual any
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &actual); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(expected, actual) {
		t.Fatalf("Go encoding changed the native contract:\n%s\n%s", raw, encoded)
	}
}
