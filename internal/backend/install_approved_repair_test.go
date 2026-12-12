package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInstallerAutomaticManagedMigrationBacksUpCustomService(t *testing.T) {
	m := managedTestFixture(t)
	m.older(t)
	servicePath := filepath.Join(m.installer.launch, "io.went.agent-resources.plist")
	definition, err := readBundlePlist(servicePath)
	if err != nil {
		t.Fatal(err)
	}
	obj(definition["EnvironmentVariables"])["CUSTOM_OPTION"] = "retire me"
	if err := m.installer.writePlist(servicePath, definition); err != nil {
		t.Fatal(err)
	}
	serviceOriginal := integrationTestRead(t, servicePath)
	m.installer.automaticSetup = true
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.installer.repairAndExecute(ctx); err != nil {
		t.Fatalf("managed installer still requires a manual repair: %v", err)
	}
	serviceBackups, err := filepath.Glob(filepath.Join(m.installer.config, "legacy-service-io.went.agent-resources-*.plist"))
	if err != nil || len(serviceBackups) != 1 || !bytes.Equal(serviceOriginal, integrationTestRead(t, serviceBackups[0])) {
		t.Fatal("managed migration lost incompatible original service options", err)
	}
}

func TestInstallerAutomaticLegacyServiceBackupRefusesChangedEvidence(t *testing.T) {
	m := managedTestFixture(t)
	m.older(t)
	filename := filepath.Join(m.installer.launch, "io.went.agent-resources.plist")
	original := integrationTestRead(t, filename)
	hash := sha256.Sum256(original)
	backup := filepath.Join(m.installer.config, "legacy-service-io.went.agent-resources-"+hex.EncodeToString(hash[:])+".plist")
	integrationTestWrite(t, backup, []byte("substituted backup"))
	if err := m.installer.repairAndExecute(context.Background()); err == nil {
		t.Fatal("automatic setup overwrote changed legacy backup evidence")
	}
	if !bytes.Equal(original, integrationTestRead(t, filename)) || string(integrationTestRead(t, backup)) != "substituted backup" {
		t.Fatal("failed automatic backup changed original or retained evidence")
	}
	for _, call := range m.calls {
		if len(call) > 2 && ((call[0] == "service" && call[1] == "bootout") || controllerChange(call)) {
			t.Fatal("automatic setup stopped a service before retaining its original definition", call)
		}
	}
}

func TestInstallerAutomaticLegacyOptionsCannotBypassInstallationOwnership(t *testing.T) {
	m := managedTestFixture(t)
	m.older(t)
	filename := filepath.Join(m.installer.launch, "io.went.agent-resources.plist")
	definition, err := readBundlePlist(filename)
	if err != nil {
		t.Fatal(err)
	}
	definition["EnvironmentVariables"] = Object{"CUSTOM_OPTION": "retire me", "AGENT_HEAVY_STATE": filepath.Join(m.installer.home, "unrelated-state")}
	if err := m.installer.writePlist(filename, definition); err != nil {
		t.Fatal(err)
	}
	before := installTreeWitness(t, m.installer.home)
	if err := m.installer.repairAndExecute(context.Background()); err == nil {
		t.Fatal("automatic option retirement accepted an unrelated installation")
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, m.installer.home)) {
		t.Fatal("ownership refusal changed installation files")
	}
}

func TestInstallerAutomaticManagedUpgradeWaitsForActiveJobs(t *testing.T) {
	m := managedOlderRegistration(t)
	m.tasks = Object{"7": Object{"id": 7, "status": Object{"Running": Object{}}}}
	waits := 0
	err := installRunApprovedRepair(context.Background(), m.installer.preflight, m.installer.recover, m.installer.execute,
		func(context.Context) error {
			waits++
			for _, call := range m.calls {
				if controllerChange(call) && call[1] == "unregister" {
					t.Fatal("upgrade interrupted active work before drain")
				}
			}
			m.tasks = Object{}
			return nil
		}, func(string) {})
	if err != nil || waits != 1 {
		t.Fatalf("managed upgrade did not drain automatically: waits=%d err=%v", waits, err)
	}
}

func TestInstallerAutomaticManagedLoginApprovalNeverWaits(t *testing.T) {
	m := managedAppBundleFixture(t)
	notices := managedSetupNotices(m)
	m.approval = "login"
	nativeExit := exec.Command("/bin/sh", "-c", "exit 2").Run()
	if nativeExit == nil {
		t.Fatal("approval fixture did not reproduce native exit 2")
	}
	manage := m.controller.manage
	m.controller.manage = func(ctx context.Context, app, action, service string) ([]byte, error) {
		output, err := manage(ctx, app, action, service)
		if err == nil && action == "register" && m.statuses[service] == "requiresApproval" {
			return output, nativeExit
		}
		return output, err
	}
	progress := []string{}
	err := installRunApprovedRepair(context.Background(), m.installer.preflight, m.installer.recover, m.installer.execute,
		func(context.Context) error {
			t.Fatal("a pending login item made setup wait")
			return nil
		}, func(message string) { progress = append(progress, message) })
	if err != nil {
		t.Fatal("a pending login item blocked automatic setup", err)
	}
	if got := managedServiceCalls(m, "register"); !slices.Equal(got, []string{"login"}) {
		t.Fatalf("registered %v, want only the login item exactly once", got)
	}
	for _, message := range append(progress, *notices...) {
		if strings.Contains(message, "requires-approval") {
			t.Fatalf("setup reported the blocking approval state: %q", message)
		}
	}
	if _, err := os.Stat(filepath.Join(m.installer.root, "install-in-progress.json")); !os.IsNotExist(err) {
		t.Fatal("setup stayed pending behind the login approval", err)
	}
}

func TestInstallerAutomaticApprovalFastReadbackAndNoProgressFence(t *testing.T) {
	for _, succeeds := range []bool{false, true} {
		calls := 0
		err := installRunApprovedRepair(context.Background(), func(context.Context) installPreflightReport { return approvedTestReport() },
			func(context.Context, string, *int) error { t.Fatal("unexpected repair"); return nil },
			func(context.Context) error {
				calls++
				if succeeds && calls == 2 {
					return nil
				}
				return &installApprovalError{service: "queue"}
			}, func(context.Context) error { t.Fatal("already enabled consent should not wait"); return nil }, func(string) {})
		if calls != 2 || succeeds && err != nil || !succeeds && err == nil {
			t.Fatalf("approval readback resumed incorrectly: success=%v calls=%d err=%v", succeeds, calls, err)
		}
	}
}

func TestInstallerAutomaticManagedCleanupUsesBundleOwnership(t *testing.T) {
	m := managedOlderRegistration(t)
	m.tasks = Object{"7": Object{"id": 7, "status": Object{"Done": Object{"result": "Success"}}}}
	path := filepath.Join(m.installer.state, "receipts/7.json")
	integrationTestWrite(t, path, []byte(`{"task_id":7,"token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`))
	if err := m.installer.repairAndExecute(context.Background()); err != nil {
		t.Fatal("managed cleanup required legacy ownership", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("managed completed receipt was not cleaned", err)
	}
}

func TestInstallerAutomaticRepairWaitsBeforeChangingPhoneAccess(t *testing.T) {
	for _, action := range []string{"disable-phone-access"} {
		t.Run(action, func(t *testing.T) {
			stage, waits, repairs, installs := 0, 0, 0, 0
			err := installRunApprovedRepair(context.Background(), func(context.Context) installPreflightReport {
				report := approvedTestReport()
				if stage < 2 {
					report.Issues = append(report.Issues, approvedTestIssue("remote-migration", action))
				}
				if stage == 0 {
					report.Issues = append(report.Issues, approvedTestIssue("managed-jobs", "wait", installRecoveryJob{ID: 7, Status: "Running"}))
				}
				return report
			}, func(_ context.Context, got string, _ *int) error {
				if stage != 1 || got != action {
					t.Fatal("automatic repair changed state before drain")
				}
				repairs++
				stage++
				return nil
			}, func(context.Context) error { installs++; return nil }, func(context.Context) error { waits++; stage++; return nil }, func(string) {})
			if err != nil || waits != 1 || repairs != 1 || installs != 1 {
				t.Fatalf("automatic repair failed: waits=%d repairs=%d installs=%d err=%v", waits, repairs, installs, err)
			}
		})
	}
}

func TestInstallerApprovedRepairOptions(t *testing.T) {
	args := []string{"--app-bundle", "/Applications/Agent Queue.app", "--repair-and-continue"}
	if _, err := installParseOptions(args); err != nil {
		t.Fatalf("approved automatic installation is unavailable: %v", err)
	}
	for _, extra := range [][]string{{"--preflight", "--json"}, {"--recover", "repair-service"}, {"--unregister-services"}, {"--repair-and-continue"}, {"--job-id", "1"}, {"--json"}} {
		if _, err := installParseOptions(append(append([]string{}, args...), extra...)); err == nil {
			t.Fatalf("ambiguous approval accepted: %v", extra)
		}
	}
}

func TestInstallerReportFailureMarksReviewStops(t *testing.T) {
	_, err := installApprovedNext(approvedTestReport(approvedTestIssue("unknown-ownership", "reveal")))
	var out bytes.Buffer
	installReportFailure(&out, err)
	if !strings.HasPrefix(out.String(), "AGENT_QUEUE_SETUP_STATE:requires-review\nAgent Queue setup: Automatic setup requires review: ") {
		t.Fatalf("review stop not marked: %q", out.String())
	}
	out.Reset()
	installReportFailure(&out, errors.New("disk full"))
	if strings.Contains(out.String(), "requires-review") {
		t.Fatalf("ordinary failure marked for review: %q", out.String())
	}
}

func approvedTestIssue(id, action string, jobs ...installRecoveryJob) installPreflightIssue {
	return installPreflightIssue{ID: id, Title: id, Actions: []installRecoveryAction{{ID: action}}, Jobs: jobs}
}

func approvedTestReport(issues ...installPreflightIssue) installPreflightReport {
	return installPreflightReport{SchemaVersion: 1, Issues: issues}
}

func TestInstallerApprovedRepairKnownIssueContract(t *testing.T) {
	for _, test := range []struct {
		name  string
		issue installPreflightIssue
		want  bool
	}{
		{"restore", approvedTestIssue("service-definitions-missing", installRestoreServices), true},
		{"pending", approvedTestIssue("pending-installation", installFinishPending), true},
		{"pending-unavailable", approvedTestIssue("pending-installation", "reveal"), false},
		{"pending-foreign-action", approvedTestIssue("service-definitions-missing", installFinishPending), false},
		{"running app", installPreflightIssue{ID: "app-running", Title: "Agent Queue is running"}, false},
		{"remote-migration", approvedTestIssue("remote-migration", "disable-phone-access"), true},
		{"start", approvedTestIssue("service-not-ready", "repair-service"), true},
		{"service-wait", approvedTestIssue("service-not-ready", "wait"), true},
		{"cleanup", approvedTestIssue("pending-cleanup", "cleanup-job", installRecoveryJob{ID: 7, Status: "Cleanup pending"}), true},
		{"cleanup-wait", approvedTestIssue("pending-cleanup", "wait"), true},
		{"running", approvedTestIssue("managed-jobs", "wait", installRecoveryJob{ID: 7, Status: "Running"}), true},
		{"queued", approvedTestIssue("managed-jobs", "wait", installRecoveryJob{ID: 7, Status: "Queued"}), true},
		{"paused", approvedTestIssue("managed-jobs", "wait", installRecoveryJob{ID: 7, Status: "Paused"}), false},
		{"stashed", approvedTestIssue("managed-jobs", "wait", installRecoveryJob{ID: 7, Status: "Stashed"}), false},
		{"no-jobs", approvedTestIssue("managed-jobs", "wait"), false},
		{"unknown", approvedTestIssue("unknown", "wait"), false},
		{"cancel", approvedTestIssue("managed-jobs", "cancel-job", installRecoveryJob{ID: 7, Status: "Running"}), false},
		{"negative-job", approvedTestIssue("pending-cleanup", "cleanup-job", installRecoveryJob{ID: -1, Status: "Done"}), false},
		{"cleanup-without-jobs", approvedTestIssue("pending-cleanup", "cleanup-job"), false},
		{"foreign-action", approvedTestIssue("service-definitions-missing", "repair-service"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, ok := installApprovedIssue(test.issue); ok != test.want {
				t.Fatalf("approval eligibility %v; want %v", ok, test.want)
			}
		})
	}
}

func TestInstallerApprovedRepairUnknownIssueAfterRepairStopsForReview(t *testing.T) {
	stage, repairs, installs := 0, 0, 0
	err := installRunApprovedRepair(context.Background(), func(context.Context) installPreflightReport {
		if stage == 0 {
			return approvedTestReport(approvedTestIssue("service-definitions-missing", installRestoreServices))
		}
		return approvedTestReport(approvedTestIssue("unknown-ownership", "wait"))
	}, func(context.Context, string, *int) error {
		repairs++
		stage++
		return nil
	}, func(context.Context) error {
		installs++
		return nil
	}, func(context.Context) error { return nil }, func(string) {})
	var review *installReviewError
	if !errors.As(err, &review) || repairs != 1 || installs != 0 {
		t.Fatalf("unknown requirement after a repair did not stop for review: repairs=%d installs=%d error=%v", repairs, installs, err)
	}
}

func TestInstallerApprovedRepairSequencesThenInstalls(t *testing.T) {
	reports := []installPreflightReport{
		approvedTestReport(approvedTestIssue("service-definitions-missing", installRestoreServices)),
		approvedTestReport(approvedTestIssue("pending-cleanup", "cleanup-job", installRecoveryJob{ID: 7, Status: "Done"})),
		approvedTestReport(approvedTestIssue("remote-migration", "disable-phone-access")),
		approvedTestReport(approvedTestIssue("managed-jobs", "wait", installRecoveryJob{ID: 8, Status: "Running"})),
		approvedTestReport(),
	}
	stage, waits, installs := 0, 0, 0
	var actions []string
	err := installRunApprovedRepair(context.Background(), func(context.Context) installPreflightReport {
		return reports[stage]
	}, func(_ context.Context, action string, jobID *int) error {
		if (action == "cleanup-job") != (jobID != nil) || jobID != nil && *jobID != 7 {
			t.Fatal("repair changed its approved identity")
		}
		actions = append(actions, action)
		stage++
		return nil
	}, func(context.Context) error {
		installs++
		return nil
	}, func(context.Context) error {
		waits++
		if waits == 3 {
			stage++
		}
		return nil
	}, func(string) {})
	if err != nil || installs != 1 || waits != 3 || !reflect.DeepEqual(actions, []string{installRestoreServices, "cleanup-job", "disable-phone-access"}) {
		t.Fatalf("unexpected automatic setup actions=%v waits=%d installs=%d error=%v", actions, waits, installs, err)
	}
}

func TestInstallerApprovedRepairCoordinationWaitsBeforeMutation(t *testing.T) {
	for _, busy := range []string{"installer-busy", "scheduling-busy", "remote-busy", "controller-stopping"} {
		t.Run(busy, func(t *testing.T) {
			stage, waits := 0, 0
			err := installRunApprovedRepair(context.Background(), func(context.Context) installPreflightReport {
				if stage == 0 {
					return approvedTestReport(approvedTestIssue("service-definitions-missing", installRestoreServices), approvedTestIssue(busy, "wait"))
				}
				if stage == 1 {
					return approvedTestReport(approvedTestIssue("service-definitions-missing", installRestoreServices))
				}
				return approvedTestReport()
			}, func(context.Context, string, *int) error {
				if waits != 1 || stage != 1 {
					t.Fatal("mutated while coordination was busy")
				}
				stage++
				return nil
			}, func(context.Context) error { return nil }, func(context.Context) error {
				waits++
				stage++
				return nil
			}, func(string) {})
			if err != nil || stage != 2 {
				t.Fatalf("busy recovery failed safely: %v", err)
			}
		})
	}
}

func TestInstallerApprovedRepairStopsOnFailureUnknownOrNoProgress(t *testing.T) {
	for _, kind := range []string{"recovery-error", "unknown-next", "no-progress", "cancelled-wait", "malformed-schema"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			mutations, installs := 0, 0
			wanted := errors.New("verified recovery failure")
			err := installRunApprovedRepair(ctx, func(context.Context) installPreflightReport {
				if kind == "malformed-schema" {
					return installPreflightReport{SchemaVersion: 2}
				}
				if kind == "cancelled-wait" {
					return approvedTestReport(approvedTestIssue("installer-busy", "wait"))
				}
				if kind == "unknown-next" && mutations > 0 {
					return approvedTestReport(approvedTestIssue("unknown-ownership", "reveal"))
				}
				return approvedTestReport(approvedTestIssue("service-definitions-missing", installRestoreServices))
			}, func(context.Context, string, *int) error {
				mutations++
				if kind == "recovery-error" {
					return wanted
				}
				return nil
			}, func(context.Context) error { installs++; return nil }, func(context.Context) error {
				cancel()
				return ctx.Err()
			}, func(string) {})
			if err == nil || mutations > 1 || installs != 0 {
				t.Fatalf("unsafe continuation mutations=%d installs=%d error=%v", mutations, installs, err)
			}
			if kind == "recovery-error" && !errors.Is(err, wanted) || kind == "cancelled-wait" && !errors.Is(err, context.Canceled) || kind == "no-progress" && !strings.Contains(err.Error(), "No repair was repeated") {
				t.Fatalf("original failure was not retained: %v", err)
			}
		})
	}
}

func TestInstallerApprovedRepairCancellationBeforeMutation(t *testing.T) {
	for _, kind := range []string{"inspect-install", "inspect-repair", "progress-install", "progress-repair"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			mutations := 0
			err := installRunApprovedRepair(ctx, func(context.Context) installPreflightReport {
				if strings.HasPrefix(kind, "inspect-") {
					cancel()
				}
				if strings.HasSuffix(kind, "repair") {
					return approvedTestReport(approvedTestIssue("service-definitions-missing", installRestoreServices))
				}
				return approvedTestReport()
			}, func(context.Context, string, *int) error {
				mutations++
				return nil
			}, func(context.Context) error {
				mutations++
				return nil
			}, func(context.Context) error { return ctx.Err() }, func(string) {
				if strings.HasPrefix(kind, "progress-") {
					cancel()
				}
			})
			if !errors.Is(err, context.Canceled) || mutations != 0 {
				t.Fatalf("cancelled approval started a mutation: count=%d error=%v", mutations, err)
			}
		})
	}
}

func TestInstallerApprovedRepairRealMissingFilesAndDefaultConsent(t *testing.T) {
	f, _ := missingServiceFixture(t)
	if err := f.run(t); err == nil {
		t.Fatal("unapproved default installation repaired missing ownership")
	}
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		if _, err := os.Lstat(filepath.Join(f.installer.launch, label+".plist")); !os.IsNotExist(err) {
			t.Fatal("default install created a service definition", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.installer.repairAndExecute(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(f.installer.root, "install-in-progress.json")); !os.IsNotExist(err) {
		t.Fatal("approved install did not finish", err)
	}
}

func TestInstallerApprovedRepairPriorityAndLimit(t *testing.T) {
	issues := []installPreflightIssue{
		approvedTestIssue("remote-migration", "disable-phone-access"),
		approvedTestIssue("pending-cleanup", "cleanup-job", installRecoveryJob{ID: 7, Status: "Done"}),
		approvedTestIssue("service-not-ready", "repair-service"),
		approvedTestIssue("service-definitions-missing", installRestoreServices),
	}
	for _, expected := range []string{installRestoreServices, "repair-service", "cleanup-job", "disable-phone-access"} {
		step, err := installApprovedNext(approvedTestReport(issues...))
		if err != nil || step.action != expected {
			t.Fatalf("priority=%s, want=%s, error=%v", step.action, expected, err)
		}
		issues = issues[:len(issues)-1]
	}
	mutations := 0
	err := installRunApprovedRepair(context.Background(), func(context.Context) installPreflightReport {
		return approvedTestReport(approvedTestIssue("pending-cleanup", "cleanup-job", installRecoveryJob{ID: mutations, Status: "Done"}))
	}, func(context.Context, string, *int) error { mutations++; return nil }, func(context.Context) error {
		t.Fatal("unbounded repairs authorized installation")
		return nil
	}, func(context.Context) error { t.Fatal("unexpected wait"); return nil }, func(string) {})
	if err == nil || mutations != 128 || !strings.Contains(err.Error(), "repair limit") {
		t.Fatalf("unbounded repair work: mutations=%d error=%v", mutations, err)
	}
}

func TestInstallerAutomaticSetupStopsForCustomizedLegacyServiceOptions(t *testing.T) {
	m := managedTestFixture(t)
	m.older(t)
	filename := filepath.Join(m.installer.launch, "io.went.agent-resources.plist")
	definition, err := readBundlePlist(filename)
	if err != nil {
		t.Fatal(err)
	}
	definition["ThrottleInterval"] = 30
	if err := m.installer.writePlist(filename, definition); err != nil {
		t.Fatal(err)
	}
	before := installTreeWitness(t, m.installer.home)
	var review *installReviewError
	if err := m.installer.repairAndExecute(context.Background()); !errors.As(err, &review) {
		t.Fatalf("customized legacy service options were retired without review: %v", err)
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, m.installer.home)) {
		t.Fatal("review stop changed installation files")
	}
}

func TestInstallerAutomaticSetupReviewsCustomizedServiceBesideMissingDefinition(t *testing.T) {
	m := managedTestFixture(t)
	m.older(t)
	filename := filepath.Join(m.installer.launch, "io.went.agent-resources.plist")
	definition, err := readBundlePlist(filename)
	if err != nil {
		t.Fatal(err)
	}
	definition["ThrottleInterval"] = 30
	if err := m.installer.writePlist(filename, definition); err != nil {
		t.Fatal(err)
	}
	// The plain report then lists only the missing definition, which Go restores.
	if err := os.Remove(filepath.Join(m.installer.launch, "io.went.agent-heavy.plist")); err != nil {
		t.Fatal(err)
	}
	before := installTreeWitness(t, m.installer.home)
	var review *installReviewError
	if err := m.installer.repairAndExecute(context.Background()); !errors.As(err, &review) {
		t.Fatalf("a customized service beside a missing definition was retired without review: %v", err)
	}
	if !reflect.DeepEqual(before, installTreeWitness(t, m.installer.home)) {
		t.Fatal("review stop changed installation files")
	}
}
