//go:build unix

package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"howett.net/plist"
)

type installFixture struct {
	installer *installer
	tasks     Object
	groups    Object
	loaded    map[string]bool
	services  *memoryServices
	host      *memoryHost
	// controller is the app executable: service management and replacement.
	controller *memoryController
	calls      [][]string
	fail       string
	// seededPending marks a pending marker the fixture wrote itself, not setup.
	seededPending bool
}

func installTestFixture(t *testing.T) *installFixture {
	t.Helper()
	return managedTestFixture(t).installFixture
}

// installBaseFixture puts a marked bundle where the user dropped it, with its
// services, host and commands in memory.
func installBaseFixture(t *testing.T) *installFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "User With Spaces")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for _, key := range overrides {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	tools := filepath.Join(base, "tools")
	if err := os.Mkdir(tools, 0700); err != nil {
		t.Fatal(err)
	}
	install := &installer{home: home, root: filepath.Join(home, ".local/share/agent-heavy"), state: filepath.Join(home, ".local/state/agent-heavy"), config: filepath.Join(home, ".config/agent-heavy"), launch: filepath.Join(home, "Library/LaunchAgents"), app: filepath.Join(home, "Applications/Agent Queue.app"), path: tools, testing: true}
	info := metadataTestInfo(t, "123")
	updateTestBundle(t, install.app, "io.went.agent-queue", info, plist.BinaryFormat)
	integrationTestWrite(t, filepath.Join(install.app, "Contents/MacOS/AgentQueue"), []byte("prebuilt app"))
	if err := os.Chmod(filepath.Join(install.app, "Contents/MacOS/AgentQueue"), 0700); err != nil {
		t.Fatal(err)
	}
	support := filepath.Join(install.app, "Contents/Resources/payload/source")
	integrationTestWrite(t, filepath.Join(support, "build-info.json"), mustMetadataJSON(t, info))
	integrationTestWrite(t, filepath.Join(support, "VERSION"), []byte("0.1.0\n"))
	f := &installFixture{installer: install, tasks: Object{}, groups: Object{"default": Object{"parallel_tasks": 1, "status": "Running"}}, loaded: map[string]bool{}}
	record := func(call []string) error {
		f.calls = append(f.calls, call)
		if f.fail != "" && strings.Contains(strings.Join(call, " "), f.fail) {
			return errors.New("simulated installer failure")
		}
		return nil
	}
	f.services = newMemoryServices(&f.loaded, record)
	f.services.output = func(label string) []byte {
		definition, err := readBundlePlist(filepath.Join(install.launch, label+".plist"))
		if err != nil {
			return []byte("unowned service")
		}
		arguments, err := stringsFrom(definition["ProgramArguments"])
		if err != nil || len(arguments) == 0 {
			t.Fatal("invalid fixture service")
		}
		program := arguments[0]
		if explicit, present := definition["Program"]; present {
			program = text(explicit)
		}
		return []byte("program = " + program + "\narguments = {\n" + strings.Join(arguments, "\n") + "\n}\n")
	}
	install.services = f.services
	f.host = newMemoryHost(record)
	install.host = f.host
	f.controller = newMemoryController(record)
	install.controller = f.controller
	install.command = func(_ context.Context, args []string) ([]byte, error) {
		if args[0] == "launchctl" {
			t.Errorf("launchctl bypassed the service port: %v", args)
		}
		if tool := filepath.Base(args[0]); tool == "ps" || tool == "lsof" || tool == "codesign" {
			t.Errorf("%s bypassed the host port: %v", tool, args)
		}
		if len(args) > 1 && (args[1] == "--service-management" || args[1] == "--prepare-app-replacement") {
			t.Errorf("app executable bypassed the controller port: %v", args)
		}
		if err := record(append([]string{}, args...)); err != nil {
			return nil, err
		}
		return nil, nil
	}
	return f
}

// writePlist writes what older releases' service definitions and the bundle hold.
func (install *installer) writePlist(filename string, value Object) error {
	raw, err := plist.MarshalIndent(value, plist.XMLFormat, "  ")
	if err != nil {
		return err
	}
	return installAtomic(filename, raw, 0600)
}

func installCopyTree(source, destination string) error {
	if err := installDirectory(destination); err != nil {
		return err
	}
	return filepath.WalkDir(source, func(filename string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, filename)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return installDirectory(target)
		}
		if !entry.Type().IsRegular() {
			return errors.New("Application payload contains a symlink or special file")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		raw, err := installReadPayload(source, filename, maxArchiveBytes)
		if err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if info.Mode().Perm()&0111 != 0 {
			mode = 0700
		}
		return installAtomic(target, raw, mode)
	})
}

// installOlderServiceDefinitions writes the launchd definitions older releases
// left. This build only retires them.
func installOlderServiceDefinitions(t *testing.T, install *installer) {
	t.Helper()
	for _, directory := range []string{install.launch, install.root, install.state} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	slot, err := install.validateServices()
	if err != nil {
		t.Fatal(err)
	}
	install.serviceSlot = slot
	environment := install.serviceEnvironment(Object{"PATH": ToolPath})
	definitions := map[string]Object{
		"io.went.agent-heavy":     {"Label": "io.went.agent-heavy", "ProgramArguments": []string{filepath.Join(install.root, "bin/agent-heavy"), "daemon"}, "EnvironmentVariables": environment, "KeepAlive": Object{"SuccessfulExit": false}, "RunAtLoad": true, "StandardErrorPath": filepath.Join(install.state, "daemon.log"), "StandardOutPath": filepath.Join(install.state, "daemon.log"), "ThrottleInterval": 10, "Umask": 077, "WorkingDirectory": install.state},
		"io.went.agent-resources": {"Label": "io.went.agent-resources", "ProgramArguments": []string{filepath.Join(install.root, "bin/agent-heavy"), "scheduler"}, "EnvironmentVariables": environment, "KeepAlive": true, "RunAtLoad": true, "ThrottleInterval": 10, "Umask": 077, "StandardErrorPath": filepath.Join(install.state, "resources.log"), "StandardOutPath": filepath.Join(install.state, "resources.log"), "WorkingDirectory": install.state},
		"io.went.agent-queue":     {"Label": "io.went.agent-queue", "ProgramArguments": []string{"/usr/bin/open", "-a", install.app}, "RunAtLoad": true, "KeepAlive": false},
	}
	for label, definition := range definitions {
		if err := install.writePlist(filepath.Join(install.launch, label+".plist"), definition); err != nil {
			t.Fatal(err)
		}
	}
}

// installOlderEmbedded leaves an installation from before the location record
// whose queue runs from a copied executable.
func installOlderEmbedded(t *testing.T, install *installer) {
	t.Helper()
	installOlderUnmarkedState(t, install)
	for _, name := range []string{"agent-heavy", "agent-remote"} {
		filename := filepath.Join(install.root, "bin", name)
		integrationTestWrite(t, filename, []byte("#!/bin/sh\nexit 0\n"))
		if err := os.Chmod(filename, 0700); err != nil {
			t.Fatal(err)
		}
	}
}

// installOlderEmbeddedBlocked also leaves a stopped store and unfinished cleanup,
// which is what sends preflight to its detailed review of an older installation.
func installOlderEmbeddedBlocked(t *testing.T, install *installer) {
	t.Helper()
	installOlderEmbedded(t, install)
	store, err := openQueueStore(install.state, true)
	if err != nil {
		t.Fatal(err)
	}
	store.close()
	integrationTestWrite(t, filepath.Join(install.state, "receipts/9.json"), []byte(`{"task_id":9,"token":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`))
}

// installOlderUnmarkedState leaves a completed installation from before the
// location record: its app is known only from its login launch agent.
func installOlderUnmarkedState(t *testing.T, install *installer) {
	t.Helper()
	installOlderServiceDefinitions(t, install)
	integrationTestWrite(t, filepath.Join(install.root, "build-info.json"), integrationTestRead(t, filepath.Join(install.app, "Contents/Resources/build-info.json")))
}

// installMoveBundle moves the fixture's bundle to app, as Finder would.
func installMoveBundle(t *testing.T, install *installer, app string) {
	t.Helper()
	if err := os.Rename(install.app, app); err != nil {
		t.Fatal(err)
	}
	install.app = app
}

func (f *installFixture) snapshot() Object {
	return Object{"tasks": f.tasks, "groups": f.groups}
}

func (f *installFixture) run(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return f.installer.execute(ctx)
}

// older leaves a Go install from before the app bundle, with its services loaded.
func (f *installFixture) older(t *testing.T) {
	t.Helper()
	installOlderEmbedded(t, f.installer)
	f.loaded["io.went.agent-heavy"] = true
	f.loaded["io.went.agent-resources"] = true
}

func TestInstallerFreshPythonFreeAndPrivate(t *testing.T) {
	f := installTestFixture(t)
	install := f.installer
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	installed, err := installedVersionReport(install.root, install.app)
	if err != nil || installed["build"] != 123 {
		t.Fatalf("installed identity %v %v", installed, err)
	}
	if _, err := os.Stat(filepath.Join(install.config, "pueue.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fresh embedded install generated legacy queue configuration")
	}
	for _, filename := range []string{filepath.Join(install.root, "build-info.json"), filepath.Join(install.root, "installation.json")} {
		info, err := os.Stat(filename)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("private file %s: %v %v", filename, info, err)
		}
	}
	for _, filename := range []string{filepath.Join(install.root, ".venv"), filepath.Join(install.config, "remote.json"), filepath.Join(install.root, "install-in-progress.json")} {
		if _, err := os.Stat(filename); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected file %s", filename)
		}
	}
	for _, args := range f.calls {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "uv") || strings.Contains(joined, "python") || filepath.Base(args[0]) == "caddy" || (filepath.Base(args[0]) == "brew" && len(args) > 1 && args[1] == "install") {
			t.Fatalf("unexpected prerequisite %v", args)
		}
	}
	output, err := exec.Command(filepath.Join(install.home, ".local/bin/agent-heavy"), "argument with spaces", "literal;$HOME").Output()
	if err != nil || string(output) != "argument with spaces\nliteral;$HOME\n" {
		t.Fatalf("wrapper preserved argv: %q %v", output, err)
	}
}

func TestInstallerNeedsNoExternalRuntimeTools(t *testing.T) {
	f := installTestFixture(t)
	install := f.installer
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	f.tasks = Object{"17": Object{"status": Object{"Running": Object{}}, "command": "embedded fixture work"}}
	if err := f.run(t); err != nil {
		t.Fatalf("embedded upgrade requires an external runtime: %v", err)
	}
	for _, args := range f.calls {
		if slices.Contains([]string{"brew", "pueue", "pueued", "caddy"}, filepath.Base(args[0])) {
			t.Fatalf("unexpected runtime prerequisite: %v", args)
		}
	}
	if _, err := os.Lstat(install.launch); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("setup created launchd definitions: %v", err)
	}
}

func TestInstallerEnabledRemoteMigratesBeforeCompletionAndRetainsFailureMarker(t *testing.T) {
	f := installTestFixture(t)
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	install := f.installer
	credentials := []byte(`{"enabled":true,"password_hash":"preserved password hash","secret_key":"preserved secret"}`)
	configPath := filepath.Join(install.config, "remote.json")
	integrationTestWrite(t, configPath, credentials)
	certificate := filepath.Join(install.state, "remote/caddy/pki/authorities/local/root.crt")
	integrationTestWrite(t, certificate, []byte("preserved private CA fixture"))
	previous := integrationTestRead(t, filepath.Join(install.root, "build-info.json"))
	managedBundleBuild(t, install, install.app, "124")
	// Active Go queue work stays with its existing daemon during remote migration.
	f.tasks = Object{"3": Object{"status": Object{"Running": Object{}}, "command": "existing Go job"}}
	command := install.command
	migrations := 0
	failMigration := true
	install.command = func(ctx context.Context, args []string) ([]byte, error) {
		if args[0] == filepath.Join(install.app, "Contents/MacOS/agent-remote") {
			if len(args) != 2 || args[1] != "migrate" {
				t.Fatalf("unexpected remote migration: %v", args)
			}
			migrations++
			if _, err := os.Stat(filepath.Join(install.root, "install-in-progress.json")); err != nil {
				t.Fatal("remote migration must complete before installation marker")
			}
			if !bytes.Equal(integrationTestRead(t, configPath), credentials) || string(integrationTestRead(t, certificate)) != "preserved private CA fixture" {
				t.Fatal("remote credentials or CA changed before lifecycle reconciliation")
			}
			if failMigration {
				return nil, errors.New("fixture ownership reconciliation failure")
			}
		}
		return command(ctx, args)
	}
	if err := f.run(t); err == nil || !strings.Contains(err.Error(), "Managed phone access migration is incomplete") {
		t.Fatalf("failed migration reported complete: %v", err)
	}
	if !bytes.Equal(previous, integrationTestRead(t, filepath.Join(install.root, "build-info.json"))) {
		t.Fatal("failed migration advanced completed identity")
	}
	if _, err := installedVersionReport(install.root, install.app); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("failed migration lost retry marker: %v", err)
	}
	failMigration = false
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	if migrations != 2 {
		t.Fatalf("migration was not retried: %d", migrations)
	}
	installed, err := installedVersionReport(install.root, install.app)
	if err != nil || installed["build"] != 124 {
		t.Fatalf("migration retry did not complete: %v %v", installed, err)
	}
	for _, args := range f.calls {
		if len(args) > 1 && args[0] == "service" && args[1] == "bootout" {
			t.Fatalf("Go migration stopped queue work: %v", args)
		}
	}
	if !bytes.Equal(integrationTestRead(t, configPath), credentials) || string(integrationTestRead(t, certificate)) != "preserved private CA fixture" {
		t.Fatal("remote migration changed credentials or CA")
	}
}

func TestInstallerDisabledRemoteStaysDisabled(t *testing.T) {
	f := installTestFixture(t)
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	install := f.installer
	credentials := []byte(`{"enabled":false,"password_hash":"preserved password hash","secret_key":"preserved secret"}`)
	path := filepath.Join(install.config, "remote.json")
	integrationTestWrite(t, path, credentials)
	f.calls = nil
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	for _, args := range f.calls {
		if filepath.Base(args[0]) == "agent-remote" {
			t.Fatalf("disabled access was activated during upgrade: %v", args)
		}
	}
	if !bytes.Equal(integrationTestRead(t, path), credentials) {
		t.Fatal("disabled access credentials changed")
	}
}

func TestInstallerDisabledRemoteReconcilesStaleOwnedServicesBeforeCompletion(t *testing.T) {
	for _, state := range []string{"loaded", "active-generation", "legacy-child"} {
		t.Run(state, func(t *testing.T) {
			f := installTestFixture(t)
			if err := f.run(t); err != nil {
				t.Fatal(err)
			}
			install := f.installer
			credentials := []byte(`{"enabled":false,"password_hash":"preserved password hash","secret_key":"preserved secret"}`)
			configPath := filepath.Join(install.config, "remote.json")
			integrationTestWrite(t, configPath, credentials)
			certificate := filepath.Join(install.state, "remote/caddy/pki/authorities/local/root.crt")
			integrationTestWrite(t, certificate, []byte("preserved private CA fixture"))
			switch state {
			case "loaded":
				f.loaded["io.went.agent-remote"] = true
				definition, err := plist.Marshal(Object{"Label": "io.went.agent-remote", "ProgramArguments": []string{filepath.Join(install.root, "bin/agent-remote"), "serve"}}, plist.XMLFormat)
				if err != nil {
					t.Fatal(err)
				}
				integrationTestWrite(t, filepath.Join(install.launch, "io.went.agent-remote.plist"), definition)
			case "active-generation":
				integrationTestWrite(t, filepath.Join(install.state, "remote/processes.json"), []byte(`{"active":true}`))
			case "legacy-child":
				integrationTestWrite(t, filepath.Join(install.state, "remote/children", strings.Repeat("a", 32)+"-caddy.json"), []byte(`{"role":"caddy","pid":123,"birth":"fixture"}`))
			}
			command := install.command
			cleanups := 0
			failCleanup := true
			install.command = func(ctx context.Context, args []string) ([]byte, error) {
				if args[0] == filepath.Join(install.app, "Contents/MacOS/agent-remote") {
					if len(args) != 2 || args[1] != "migrate" {
						t.Fatalf("disabled service was reactivated: %v", args)
					}
					cleanups++
					if _, err := os.Stat(filepath.Join(install.root, "install-in-progress.json")); err != nil {
						t.Fatal("stale service cleanup must precede completion marker")
					}
					if failCleanup {
						return nil, errors.New("fixture unverified process ownership")
					}
				}
				return command(ctx, args)
			}
			if err := f.run(t); err == nil || !strings.Contains(err.Error(), "Managed phone access migration is incomplete") {
				t.Fatalf("stale service was reported retired: %v", err)
			}
			if _, err := installedVersionReport(install.root, install.app); err == nil || !strings.Contains(err.Error(), "incomplete") {
				t.Fatalf("failed stale cleanup lost retry marker: %v", err)
			}
			failCleanup = false
			if err := f.run(t); err != nil {
				t.Fatal(err)
			}
			// The failed attempt already retired the loaded service's definition.
			if expected := map[string]int{"loaded": 1}[state]; expected != 0 && cleanups != expected || expected == 0 && cleanups != 2 {
				t.Fatalf("stale ownership cleanup was not retried: %d", cleanups)
			}
			if !bytes.Equal(credentials, integrationTestRead(t, configPath)) || string(integrationTestRead(t, certificate)) != "preserved private CA fixture" {
				t.Fatal("stale cleanup changed credentials or CA")
			}
		})
	}
}

func TestInstallerRemoteControlLockSerializesSetup(t *testing.T) {
	f := installTestFixture(t)
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	install := f.installer
	config := filepath.Join(install.config, "remote.json")
	enabled := []byte(`{"enabled":true,"secret_key":"preserved fixture"}`)
	integrationTestWrite(t, config, enabled)
	remoteState := filepath.Join(install.state, "remote")
	lock, err := installLock(remoteState, "control.lock")
	if err != nil {
		t.Fatal(err)
	}
	err = f.run(t)
	lock.Close()
	if err == nil || !strings.Contains(err.Error(), "Another installer or queue change is running") {
		t.Fatalf("installer did not serialize with remote control: %v", err)
	}
	if _, err := os.Stat(filepath.Join(install.root, "install-in-progress.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("remote lock contention changed installation")
	}
}

func TestInstallerUpgradePreservesPrivateDataAndExistingDaemon(t *testing.T) {
	f := installTestFixture(t)
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	install := f.installer
	privateFiles := map[string][]byte{filepath.Join(install.state, "learning.sqlite"): []byte("private database"), filepath.Join(install.config, "pueue.yml"): []byte("retained: [not even parsed"), filepath.Join(install.state, "jobs/private-job.json"): []byte("private job"), filepath.Join(install.config, "remote.json"): []byte(`{"enabled":true,"secret_key":"fixture-secret"}`)}
	for name, data := range privateFiles {
		integrationTestWrite(t, name, data)
	}
	f.tasks = Object{"3": Object{"status": Object{"Running": Object{}}, "command": "new Go queue"}}
	f.calls = nil
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	for name, data := range privateFiles {
		if !bytes.Equal(integrationTestRead(t, name), data) {
			t.Fatal("private data changed")
		}
	}
	for _, args := range f.calls {
		if len(args) > 1 && args[0] == "service" && (args[1] == "bootout" || (args[1] == "kickstart" && strings.HasSuffix(args[len(args)-1], "/io.went.agent-heavy"))) {
			t.Fatalf("upgrade stopped working queue: %v", args)
		}
	}
}

func TestInstallerOlderExplicitProgramRetiresServices(t *testing.T) {
	f := installTestFixture(t)
	f.older(t)
	install := f.installer
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		filename := filepath.Join(install.launch, label+".plist")
		definition, err := readBundlePlist(filename)
		if err != nil {
			t.Fatal(err)
		}
		args, err := stringsFrom(definition["ProgramArguments"])
		if err != nil {
			t.Fatal(err)
		}
		definition["Program"] = args[0]
		if err := install.writePlist(filename, definition); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		if _, err := os.Lstat(filepath.Join(install.launch, label+".plist")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s definition with an explicit Program was not retired: %v", label, err)
		}
		if f.loaded[label] {
			t.Fatalf("%s is still loaded", label)
		}
	}
}

func TestInstallerOlderMismatchedProgramRejectsBeforeShutdown(t *testing.T) {
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		t.Run(label, func(t *testing.T) {
			f := installTestFixture(t)
			f.older(t)
			install := f.installer
			source := filepath.Join(install.root, "bin/agent-heavy")
			original := integrationTestRead(t, source)
			filename := filepath.Join(install.launch, label+".plist")
			definition, err := readBundlePlist(filename)
			if err != nil {
				t.Fatal(err)
			}
			definition["Program"] = filepath.Join(install.home, "different-runtime")
			if err := install.writePlist(filename, definition); err != nil {
				t.Fatal(err)
			}
			before := integrationTestRead(t, filename)
			if err := f.run(t); err == nil || !strings.Contains(err.Error(), "Program differs") {
				t.Fatalf("mismatched explicit executable accepted: %v", err)
			}
			if !bytes.Equal(original, integrationTestRead(t, source)) || !bytes.Equal(before, integrationTestRead(t, filename)) {
				t.Fatal("Program preflight changed existing source or service")
			}
			for _, args := range f.calls {
				if len(args) > 1 && args[0] == "service" && (args[1] == "bootout" || args[1] == "bootstrap" || args[1] == "kickstart") {
					t.Fatal("Program preflight modified a running service")
				}
			}
			for _, path := range []string{filepath.Join(install.root, "install-in-progress.json")} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("Program preflight published migration state")
				}
			}
		})
	}
}

func TestInstallerReservedServiceEnvironmentMismatchRejectsBeforeMutation(t *testing.T) {
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		for _, key := range []string{"HOME", "AGENT_HEAVY_STATE", "AGENT_HEAVY_CONFIG"} {
			t.Run(label+"/"+key, func(t *testing.T) {
				f := installTestFixture(t)
				install := f.installer
				installOlderEmbedded(t, install)
				filename := filepath.Join(install.launch, label+".plist")
				definition, err := readBundlePlist(filename)
				if err != nil {
					t.Fatal(err)
				}
				environment := obj(definition["EnvironmentVariables"])
				if environment == nil {
					environment = Object{}
				}
				environment[key] = filepath.Join(install.home, "different-target")
				definition["EnvironmentVariables"] = environment
				if err := install.writePlist(filename, definition); err != nil {
					t.Fatal(err)
				}
				source := filepath.Join(install.root, "bin/agent-heavy")
				original := integrationTestRead(t, source)
				before := integrationTestRead(t, filename)
				f.calls = nil
				if err := f.run(t); err == nil || !strings.Contains(err.Error(), key+" differs") {
					t.Fatalf("reserved environment mismatch accepted: %v", err)
				}
				if !bytes.Equal(original, integrationTestRead(t, source)) || !bytes.Equal(before, integrationTestRead(t, filename)) {
					t.Fatal("environment preflight changed source or service")
				}
				for _, args := range f.calls {
					if len(args) > 1 && args[0] == "service" && (args[1] == "bootout" || args[1] == "bootstrap" || args[1] == "kickstart") {
						t.Fatal("environment preflight changed a running service")
					}
				}
				if _, err := os.Stat(filepath.Join(install.root, "install-in-progress.json")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("environment preflight published an installation marker")
				}
			})
		}
	}
}

func TestInstallerConfiguredServiceSlotRemainsAuthoritative(t *testing.T) {
	f := installTestFixture(t)
	install := f.installer
	installOlderEmbedded(t, install)
	slot := filepath.Join(install.home, "Configured Queue Slot")
	expected := Object{"HOME": install.home, "AGENT_HEAVY_STATE": install.state, "AGENT_HEAVY_CONFIG": filepath.Join(install.config, "pueue.yml"), "AGENT_HEAVY_LEGACY_SLOT": slot}
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		filename := filepath.Join(install.launch, label+".plist")
		definition, err := readBundlePlist(filename)
		if err != nil {
			t.Fatal(err)
		}
		definition["EnvironmentVariables"] = expected
		if err := install.writePlist(filename, definition); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AGENT_HEAVY_LEGACY_SLOT", filepath.Join(t.TempDir(), "unrelated-ambient-slot"))
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	if install.serviceSlot != slot {
		t.Fatal("validated service slot was not retained")
	}
	setting, err := ReadPrivate(filepath.Join(install.state, "legacy-slot.json"))
	if err != nil || setting["slot"] != slot {
		t.Fatal("configured service slot was not recorded for the helpers", setting, err)
	}
	foundSlot := false
	for _, entry := range install.commandEnvironment([]string{filepath.Join(install.root, "bin/agent-heavy"), "status", "--json"}) {
		if strings.HasPrefix(entry, "AGENT_HEAVY_LEGACY_SLOT=") {
			foundSlot = true
			if entry != "AGENT_HEAVY_LEGACY_SLOT="+slot {
				t.Fatal("health probe did not honor the configured service slot")
			}
		}
	}
	if !foundSlot {
		t.Fatal("health probe omitted the configured service slot")
	}
	integrationTestWrite(t, filepath.Join(slot, "agent-heavy.json"), []byte(`{"task_id":7,"pgid":123456}`))
	if err := install.requireLegacyCleanup(); !errors.Is(err, errInstallPendingCleanup) {
		t.Fatalf("cleanup inspection ignored configured service slot: %v", err)
	}
}

func TestInstallerConflictingServiceSlotsRejectBeforeShutdown(t *testing.T) {
	f := installTestFixture(t)
	f.older(t)
	filename := filepath.Join(f.installer.launch, "io.went.agent-resources.plist")
	definition, err := readBundlePlist(filename)
	if err != nil {
		t.Fatal(err)
	}
	obj(definition["EnvironmentVariables"])["AGENT_HEAVY_LEGACY_SLOT"] = filepath.Join(f.installer.home, "Different Slot")
	if err := f.installer.writePlist(filename, definition); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t); err == nil || !strings.Contains(err.Error(), "different legacy slots") {
		t.Fatalf("conflicting service slots accepted: %v", err)
	}
	for _, args := range f.calls {
		if len(args) > 1 && args[0] == "service" && args[1] == "bootout" {
			t.Fatal("conflicting service slots stopped an older service")
		}
	}
}

func TestInstallerOlderLoadedOwnershipMismatchRefusesShutdown(t *testing.T) {
	f := installTestFixture(t)
	f.older(t)
	answer := f.services.print
	f.services.print = func(label string) ([]byte, error) {
		if label == "io.went.agent-heavy" {
			return []byte("program = /different/daemon\narguments = {\n/different/daemon\n}\n"), nil
		}
		return answer(label)
	}
	if err := f.run(t); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Fatalf("unowned loaded daemon accepted: %v", err)
	}
	if !f.loaded["io.went.agent-heavy"] {
		t.Fatal("unowned daemon was stopped")
	}
}

func TestInstallerOwnershipParsesRealPrivateLaunchctlService(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS launchctl ownership integration")
	}
	label := "io.went.agent-queue-installer-test-" + token()
	domain := "gui/" + strconv.Itoa(os.Getuid())
	args := []string{"/usr/bin/true", "--config", filepath.Join(t.TempDir(), "Path With Spaces", "pueue.yml")}
	filename := filepath.Join(t.TempDir(), "private-service.plist")
	raw, err := plist.Marshal(Object{"Label": label, "ProgramArguments": args, "RunAtLoad": false}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("/bin/launchctl", "bootstrap", domain, filename).CombinedOutput(); err != nil {
		t.Skipf("private GUI launch agent unavailable: %v: %s", err, output)
	}
	t.Cleanup(func() {
		if output, err := exec.Command("/bin/launchctl", "bootout", domain+"/"+label).CombinedOutput(); err != nil {
			t.Errorf("private launch agent cleanup: %v: %s", err, output)
		}
	})
	output, err := exec.Command("/bin/launchctl", "print", domain+"/"+label).Output()
	if err != nil {
		t.Fatal(err)
	}
	if !installLoadedServiceMatches(output, args) {
		t.Fatal("real launchctl executable/arguments were not recognized")
	}
	wrong := slices.Clone(args)
	wrong[2] += ".different"
	if installLoadedServiceMatches(output, wrong) {
		t.Fatal("different private configuration was accepted")
	}
	if installLoadedServiceMatches(append(output, []byte("\nprogram = /different/program\n")...), args) {
		t.Fatal("ambiguous loaded executable was accepted")
	}
}

func TestInstallerOlderDoneJobsRequireCompletedCleanup(t *testing.T) {
	for _, kind := range []string{"unstarted-receipt", "pgid-receipt-and-marker", "orphan-marker", "shared-marker"} {
		t.Run(kind, func(t *testing.T) {
			f := installTestFixture(t)
			f.older(t)
			install := f.installer
			f.tasks = Object{"41": Object{"id": 41, "status": Object{"Done": Object{"result": "Success"}}}}
			source := integrationTestRead(t, filepath.Join(install.root, "bin/agent-heavy"))
			marker := Object{"task_id": 41, "token": "retained-token", "pgid": 123456}
			var filename string
			switch kind {
			case "unstarted-receipt":
				filename = filepath.Join(install.state, "receipts/41.json")
				integrationTestWrite(t, filename, []byte(`{"task_id":41,"token":"unstarted"}`))
			case "pgid-receipt-and-marker":
				integrationTestWrite(t, filepath.Join(install.state, "receipts/41.json"), mustMetadataJSON(t, marker))
				filename = filepath.Join(install.state, "execution.slot/agent-heavy.json")
				integrationTestWrite(t, filename, mustMetadataJSON(t, marker))
			case "orphan-marker":
				filename = filepath.Join(install.state, "execution.slot/agent-heavy.json")
				integrationTestWrite(t, filename, mustMetadataJSON(t, marker))
			case "shared-marker":
				filename = filepath.Join(install.state, "execution.slot/agent-heavy-jobs/41-retained-token.json")
				integrationTestWrite(t, filename, mustMetadataJSON(t, marker))
			}
			retained := integrationTestRead(t, filename)
			if err := f.run(t); !errors.Is(err, errInstallPendingCleanup) {
				t.Fatalf("unfinished cleanup accepted: %v", err)
			}
			if !bytes.Equal(source, integrationTestRead(t, filepath.Join(install.root, "bin/agent-heavy"))) || !bytes.Equal(retained, integrationTestRead(t, filename)) {
				t.Fatal("cleanup preflight changed existing source or ownership records")
			}
			for _, args := range f.calls {
				if len(args) > 1 && args[0] == "service" && args[1] == "bootout" {
					t.Fatal("unfinished cleanup preflight stopped an older service")
				}
			}
		})
	}
}

func TestInstallerOlderLateReceiptPreventsPublication(t *testing.T) {
	f := installTestFixture(t)
	f.older(t)
	install := f.installer
	old := []byte("retained old Go executable")
	integrationTestWrite(t, filepath.Join(install.root, "bin/agent-heavy"), old)
	store, err := openQueueStore(f.installer.state, true)
	if err != nil {
		t.Fatal(err)
	}
	store.close()
	f.services.bootout = func(label string) {
		if label == "io.went.agent-heavy" {
			integrationTestWrite(t, filepath.Join(install.state, "receipts/42.json"), []byte(`{"task_id":42,"token":"late"}`))
		}
	}
	if err := f.run(t); !errors.Is(err, errInstallPendingCleanup) {
		t.Fatalf("late receipt was accepted: %v", err)
	}
	if !bytes.Equal(old, integrationTestRead(t, filepath.Join(install.root, "bin/agent-heavy"))) {
		t.Fatal("late receipt replaced old executable")
	}
}

func TestInstallerOlderUnrelatedSlotOwnerMayRemain(t *testing.T) {
	f := installTestFixture(t)
	f.older(t)
	owner := filepath.Join(f.installer.state, "execution.slot/owner")
	integrationTestWrite(t, owner, []byte("unrelated external validator"))
	if err := f.run(t); err != nil {
		t.Fatalf("unrelated slot occupancy blocked migration: %v", err)
	}
	if string(integrationTestRead(t, owner)) != "unrelated external validator" {
		t.Fatal("migration changed unrelated external ownership")
	}
}

func TestInstallerPhoneAccessRecoveryRejectsUnownedServices(t *testing.T) {
	for _, kind := range []string{"missing", "unsafe", "symlink", "arguments", "label", "program", "loaded-mismatch", "query-failed", "home", "test-mode"} {
		t.Run(kind, func(t *testing.T) {
			f := installTestFixture(t)
			f.older(t)
			install := f.installer
			f.loaded["io.went.agent-remote"] = true
			config := filepath.Join(install.config, "remote.json")
			original := []byte(`{"enabled":true,"password_hash":"retained hash","secret_key":"retained secret"}`)
			integrationTestWrite(t, config, original)
			filename := filepath.Join(install.launch, "io.went.agent-remote.plist")
			definition := Object{"Label": "io.went.agent-remote", "ProgramArguments": []string{filepath.Join(install.root, "bin/agent-remote"), "serve"}}
			switch kind {
			case "arguments":
				definition["ProgramArguments"] = []string{"/usr/bin/unrelated", "serve"}
			case "label":
				definition["Label"] = "unrelated"
			case "program":
				definition["Program"] = "/usr/bin/unrelated"
			case "home":
				definition["EnvironmentVariables"] = Object{"HOME": filepath.Join(install.home, "unrelated")}
			case "test-mode":
				definition["EnvironmentVariables"] = Object{"AGENT_REMOTE_TEST_MODE": "1"}
			}
			if kind != "missing" {
				raw, err := plist.Marshal(definition, plist.XMLFormat)
				if err != nil {
					t.Fatal(err)
				}
				integrationTestWrite(t, filename, raw)
			}
			if kind == "unsafe" {
				if err := os.Chmod(filename, 0666); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "symlink" {
				if err := os.Rename(filename, filename+".target"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filename+".target", filename); err != nil {
					t.Fatal(err)
				}
			}
			f.services.bootout = func(label string) { t.Fatalf("unowned service permitted a shutdown: bootout %s", label) }
			answer := f.services.print
			f.services.print = func(label string) ([]byte, error) {
				if kind == "loaded-mismatch" && label == "io.went.agent-remote" {
					return []byte("program = /usr/bin/unrelated\narguments = {\n/usr/bin/unrelated\nserve\n}\n"), nil
				}
				if kind == "query-failed" && label == "io.went.agent-remote" {
					return nil, errors.New("fixture service inspection failed")
				}
				return answer(label)
			}
			command := install.command
			install.command = func(ctx context.Context, args []string) ([]byte, error) {
				if args[0] == filepath.Join(install.app, "Contents/MacOS/agent-remote") {
					t.Fatalf("unowned service permitted a shutdown command: %v", args)
				}
				return command(ctx, args)
			}
			if err := f.run(t); err == nil {
				t.Fatal("unowned phone service accepted")
			}
			if !bytes.Equal(original, integrationTestRead(t, config)) {
				t.Fatal("unowned service changed remote settings")
			}
		})
	}
}

func TestInstallerRemoteServiceAbsenceRequiresExactEvidence(t *testing.T) {
	missing := fmt.Sprintf("Bad request.\nCould not find service \"io.went.agent-remote\" in domain for user gui: %d\n", os.Getuid())
	for _, test := range []struct {
		output string
		code   int
		absent bool
	}{
		{missing, 113, true},
		{missing, 1, false},
		{missing, 0, false},
		{"inspection timed out", 113, false},
		{strings.ReplaceAll(missing, "io.went.agent-remote", "unrelated"), 113, false},
		{missing + "unexpected diagnostic", 113, false},
	} {
		if got := installServiceAbsent([]byte(test.output), test.code, "io.went.agent-remote"); got != test.absent {
			t.Fatalf("exit %d diagnostic %q: absence=%v", test.code, test.output, got)
		}
	}
}

// installMainOutput runs InstallMain and returns its exit code and stderr.
func installMainOutput(t *testing.T, args []string) (int, string) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "installer-stderr")
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = output
	code := InstallMain(args)
	os.Stderr = original
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	return code, string(integrationTestRead(t, output.Name()))
}

func TestInstallerPhoneAccessRecoveryEnvironment(t *testing.T) {
	f := installTestFixture(t)
	for _, key := range []string{"AGENT_REMOTE_TEST_MODE", "AGENT_REMOTE_STATE", "AGENT_REMOTE_CONFIG", "AGENT_HEAVY_STATE"} {
		t.Setenv(key, "unrelated-fixture")
	}
	t.Setenv("HOME", filepath.Join(t.TempDir(), "unrelated-home"))
	environment := f.installer.commandEnvironment([]string{filepath.Join(f.installer.app, "Contents/MacOS/agent-remote"), "disable"})
	if !slices.Contains(environment, "HOME="+f.installer.home) {
		t.Fatal("recovery escaped the installed user home")
	}
	for _, entry := range environment {
		if strings.HasPrefix(entry, "AGENT_REMOTE_") || strings.HasPrefix(entry, "AGENT_HEAVY_") {
			t.Fatalf("recovery inherited an unrelated override: %s", strings.SplitN(entry, "=", 2)[0])
		}
	}
}

func TestInstallerUpgradeDoesNotDisablePhoneAccess(t *testing.T) {
	f := installTestFixture(t)
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	settings := []byte(`{"enabled":true,"password_hash":"retained hash","secret_key":"retained secret"}`)
	config := filepath.Join(f.installer.config, "remote.json")
	integrationTestWrite(t, config, settings)
	f.calls = nil
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	for _, args := range f.calls {
		if len(args) > 1 && args[1] == "disable" {
			t.Fatalf("upgrade disabled phone access: %v", args)
		}
	}
	if !bytes.Equal(integrationTestRead(t, config), settings) {
		t.Fatal("upgrade changed phone access")
	}
}

func TestInstallerCommandDeadlinesBoundServiceProbes(t *testing.T) {
	outer, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	for _, args := range [][]string{{"launchctl", "bootstrap", "fixture"}, {"ps", "-axo", "pid=,command="}} {
		bounded, release := installCommandContext(outer, args)
		actual, ok := bounded.Deadline()
		release()
		if !ok || time.Until(actual) > 30*time.Second {
			t.Fatalf("probe lacks short deadline: %v", args)
		}
	}
	short, cancelShort := context.WithTimeout(context.Background(), time.Second)
	defer cancelShort()
	bounded, release := installCommandContext(short, []string{"launchctl", "print", "fixture"})
	defer release()
	shortDeadline, _ := short.Deadline()
	actual, _ := bounded.Deadline()
	if !actual.Equal(shortDeadline) {
		t.Fatal("probe exceeded remaining operation deadline")
	}
}

func TestInstallerReadinessEnvironmentTargetsInstalledQueue(t *testing.T) {
	f := installTestFixture(t)
	install := f.installer
	ambiguous := map[string]string{
		"HOME":                     filepath.Join(t.TempDir(), "unrelated-user"),
		"AGENT_HEAVY_STATE":        filepath.Join(t.TempDir(), "unrelated-state"),
		"AGENT_HEAVY_CONFIG":       filepath.Join(t.TempDir(), "unrelated-config.yml"),
		"AGENT_HEAVY_LEGACY_SLOT":  filepath.Join(t.TempDir(), "unrelated-slot"),
		"AGENT_HEAVY_ACTIVE":       "unrelated-active-job",
		"INSTALLER_OPERATOR_VALUE": "preserved-operator-value",
	}
	for key, value := range ambiguous {
		t.Setenv(key, value)
	}
	toMap := func(environment []string) map[string]string {
		result := map[string]string{}
		for _, entry := range environment {
			key, value, ok := strings.Cut(entry, "=")
			if !ok {
				t.Fatal("invalid command environment")
			}
			result[key] = value
		}
		return result
	}
	readiness := toMap(install.commandEnvironment([]string{filepath.Join(install.root, "bin/agent-heavy"), "status", "--json"}))
	for key, expected := range map[string]string{"HOME": install.home, "AGENT_HEAVY_STATE": install.state, "AGENT_HEAVY_CONFIG": filepath.Join(install.config, "pueue.yml"), "INSTALLER_OPERATOR_VALUE": ambiguous["INSTALLER_OPERATOR_VALUE"]} {
		if readiness[key] != expected {
			t.Fatalf("readiness %s escaped the installed target", key)
		}
	}
	for _, key := range []string{"AGENT_HEAVY_LEGACY_SLOT", "AGENT_HEAVY_ACTIVE"} {
		if _, present := readiness[key]; present {
			t.Fatalf("unrelated readiness override survived: %s", key)
		}
	}
	general := toMap(install.commandEnvironment([]string{filepath.Join(install.root, "bin/agent-remote"), "migrate"}))
	for key, expected := range ambiguous {
		if general[key] != expected {
			t.Fatalf("unrelated command inheritance changed: %s", key)
		}
	}
}

func TestInstallerIdentitiesPreventDowngradeAndConflicts(t *testing.T) {
	for _, marker := range []string{"build-info.json", "install-in-progress.json", "app"} {
		for _, kind := range []string{"newer", "conflict", "corrupt", "symlink"} {
			t.Run(marker+"/"+kind, func(t *testing.T) {
				f := installTestFixture(t)
				install := f.installer
				info := metadataTestInfo(t, "124")
				if kind == "conflict" {
					info = metadataTestInfo(t, "123")
					commit := strings.Repeat("c", 40)
					info.Commit = &commit
				}
				filename := filepath.Join(install.root, marker)
				if marker == "app" {
					filename = filepath.Join(install.app, "Contents/Resources/build-info.json")
				}
				raw := mustMetadataJSON(t, info)
				if kind == "corrupt" {
					raw = []byte("invalid")
				}
				integrationTestWrite(t, filename, raw)
				if kind == "symlink" {
					if err := os.Rename(filename, filename+".target"); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(filename+".target", filename); err != nil {
						t.Fatal(err)
					}
				}
				if err := f.run(t); err == nil {
					t.Fatal("unsafe identity accepted")
				}
				if _, err := os.Stat(filepath.Join(install.root, "installation.json")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("preflight failure recorded an installation")
				}
			})
		}
	}
}

func TestInstallerFailureLeavesIncompleteTransactionAndRetryRecovers(t *testing.T) {
	m := managedTestFixture(t)
	f := m.installFixture
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	install := f.installer
	previous := integrationTestRead(t, filepath.Join(install.root, "build-info.json"))
	managedBundleBuild(t, install, install.app, "124")
	m.nativeFailure = "register login"
	m.statuses["login"] = "notRegistered"
	if err := f.run(t); err == nil {
		t.Fatal("simulated registration succeeded")
	}
	if !bytes.Equal(integrationTestRead(t, filepath.Join(install.root, "build-info.json")), previous) {
		t.Fatal("failed upgrade advanced marker")
	}
	if _, err := installedVersionReport(install.root, install.app); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("failed upgrade reported complete: %v", err)
	}
	m.nativeFailure = ""
	if err := f.run(t); err != nil {
		t.Fatal(err)
	}
	installed, err := installedVersionReport(install.root, install.app)
	if err != nil || installed["build"] != 124 {
		t.Fatalf("retry %v %v", installed, err)
	}
}

func TestInstallerLocksAndUnsafeDestinations(t *testing.T) {
	for _, kind := range []string{"install-lock", "scheduling-lock", "symlink-lock", "symlink-root", "symlink-app"} {
		t.Run(kind, func(t *testing.T) {
			f := installTestFixture(t)
			install := f.installer
			if err := installDirectory(install.state); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "install-lock", "scheduling-lock":
				name := "install.lock"
				if kind == "scheduling-lock" {
					name = "scheduling.lock"
				}
				lock, err := installLock(install.state, name)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
			case "symlink-lock":
				outside := filepath.Join(install.home, "outside")
				integrationTestWrite(t, outside, nil)
				if err := os.Symlink(outside, filepath.Join(install.state, "install.lock")); err != nil {
					t.Fatal(err)
				}
			case "symlink-root":
				outside := filepath.Join(install.home, "outside")
				if err := os.Mkdir(outside, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(install.root), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, install.root); err != nil {
					t.Fatal(err)
				}
			case "symlink-app":
				outside := filepath.Join(install.home, "outside")
				if err := os.Rename(install.app, outside); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, install.app); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.run(t); err == nil {
				t.Fatal("unsafe installation accepted")
			}
		})
	}
}

// The release smoke script supplies the built app. This test exercises the
// actual universal binaries and native app distributed to users.
func TestInstallerPackagedAppBundle(t *testing.T) {
	appSource := os.Getenv("AGENT_QUEUE_TEST_APP_BUNDLE")
	if appSource == "" {
		t.Skip("release app not supplied")
	}
	if !filepath.IsAbs(appSource) {
		t.Fatal("release app must be absolute")
	}
	managedRuntime := managedTestFixture(t)
	f := managedRuntime.installFixture
	install := f.installer
	base, err := os.MkdirTemp("/tmp", "aq-pkg-")
	if err != nil {
		t.Fatal(err)
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "User With Spaces")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("packaged runtime failure evidence retained at %s", base)
			return
		}
		if err := os.RemoveAll(base); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", home)
	install.home = home
	install.root = filepath.Join(home, ".local/share/agent-heavy")
	install.state = filepath.Join(home, ".local/state/agent-heavy")
	install.config = filepath.Join(home, ".config/agent-heavy")
	install.launch = filepath.Join(home, "Library/LaunchAgents")
	install.app = filepath.Join(home, "Applications/Agent Queue.app")
	if err := os.Mkdir(filepath.Dir(install.app), 0700); err != nil {
		t.Fatal(err)
	}
	copyContext, finishCopy := context.WithTimeout(context.Background(), 30*time.Second)
	output, err := exec.CommandContext(copyContext, "/usr/bin/ditto", "--rsrc", "--extattr", "--qtn", "--acl", appSource, install.app).CombinedOutput()
	finishCopy()
	if err != nil {
		t.Fatalf("copy packaged app into private home: %v: %s", err, output)
	}
	appBefore := installBundleSnapshot(t, install.app)
	managedPackagedRuntimeFixture(t, managedRuntime)
	// Packaged setup now owns actual daemon startup, previously performed later
	// under its own readiness deadline. The five-second synthetic fixture runner
	// cannot include cold executable policy checks, bundle copying and startup.
	runPackaged := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		retries, err := runPackagedSetup(ctx, f, install.execute)
		if retries > 0 {
			t.Logf("Packaged setup observed %d proven unaccepted busy refusals within its original deadline", retries)
		}
		return err
	}
	if err := runPackaged(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(install.config, "pueue.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("packaged fresh install generated legacy queue configuration")
	}
	private := filepath.Join(install.state, "fixture-history")
	integrationTestWrite(t, private, []byte("preserved private fixture"))
	if err := runPackaged(); err != nil {
		t.Fatal(err)
	}
	if string(integrationTestRead(t, private)) != "preserved private fixture" {
		t.Fatal("packaged upgrade changed configuration or private data")
	}
	for _, name := range []string{"agent_heavy.py", ".venv", "remote/server.py"} {
		if _, err := os.Lstat(filepath.Join(install.root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Python support unexpectedly installed: %s", name)
		}
	}
	environment := map[string]string{}
	for key, value := range envMap() {
		if !strings.HasPrefix(key, "AGENT_HEAVY_") && !strings.HasPrefix(key, "PUEUE_") {
			environment[key] = value
		}
	}
	environment["HOME"] = home
	environment["PATH"] = "/usr/bin:/bin:/usr/sbin:/sbin"
	environment["PACKAGED_TEST_VALUE"] = "fixture-env"
	childEnv := envList(environment)
	versionContext, finishVersion := context.WithTimeout(context.Background(), 5*time.Second)
	versionCommand := exec.CommandContext(versionContext, filepath.Join(home, ".local/bin/agent-heavy"), "version", "--json")
	versionCommand.Env = childEnv
	output, err = versionCommand.CombinedOutput()
	finishVersion()
	if err != nil {
		t.Fatalf("packaged self-installed version could not resolve app registration: %v: %s", err, output)
	}
	var version Object
	if err := json.Unmarshal(output, &version); err != nil || version["version"] != install.identity.Version {
		t.Fatalf("packaged self-installed version mismatch: %v %v", version, err)
	}
	start := func(name string, args ...string) *exec.Cmd {
		t.Helper()
		log, err := os.Create(filepath.Join(home, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		command := exec.Command(args[0], args[1:]...)
		command.Env = childEnv
		command.Stdout = log
		command.Stderr = log
		if err := command.Start(); err != nil {
			log.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = command.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- command.Wait() }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = command.Process.Kill()
				<-done
			}
			_ = log.Close()
		})
		return command
	}
	cli := filepath.Join(home, ".local/bin/agent-heavy")
	// Setup starts no helper for an app bundle: the menu bar app does, as its
	// own children, once setup returns. This test plays that supervisor.
	daemon := start("daemon", cli, "daemon")
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		command := exec.CommandContext(ctx, cli, "status", "--json")
		command.Env = childEnv
		err := command.Run()
		cancel()
		if err == nil {
			ready = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("packaged private daemon did not start: %s", integrationTestRead(t, filepath.Join(home, "daemon.log")))
	}
	if info, err := os.Lstat(QueueDatabasePath(install.state)); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("packaged queue database is not a private regular file: %v %v", info, err)
	}
	// Setup refuses to run beside helpers holding their lifetime locks, so
	// the supervisor stops its children first, then starts them again.
	_ = daemon.Process.Signal(syscall.SIGTERM)
	_ = daemon.Wait()
	if err := runPackaged(); err != nil {
		t.Fatalf("packaged app setup could not retry after its helpers stopped: %v", err)
	}
	daemon = start("daemon", cli, "daemon")
	fixtureUntil(t, 10*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, cli, "status", "--json")
		command.Env = childEnv
		return command.Run() == nil
	})
	if _, err := os.Stat(filepath.Join(install.config, "pueue.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("packaged upgrade or daemon generated legacy queue configuration")
	}
	scheduler := start("scheduler", cli, "scheduler")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	job := exec.CommandContext(ctx, cli, "run", "--label", "Packaged fixture", "--", "/bin/sh", "-c", `printf '%s|%s|%s\n' "$1" "$2" "$PACKAGED_TEST_VALUE"; exit 7`, "packaged-fixture", "argument with spaces", "literal;$HOME")
	job.Env = childEnv
	output, err = job.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("packaged job exit %v: %s", err, output)
	}
	if !strings.Contains(string(output), "argument with spaces|literal;$HOME|fixture-env") {
		t.Fatalf("packaged argv/environment/output changed: %s", output)
	}
	var status Object
	telemetry := false
	for ctx.Err() == nil {
		command := exec.CommandContext(ctx, cli, "status", "--json")
		command.Env = childEnv
		raw, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("packaged status %v: %s", err, raw)
		}
		if err := json.Unmarshal(raw, &status); err != nil {
			t.Fatalf("invalid packaged status %v: %s", err, raw)
		}
		scheduler := obj(status["scheduler"])
		host := obj(scheduler["host"])
		if host != nil {
			total, ok := number(host["totalMemoryBytes"])
			if ok && total > 0 {
				telemetry = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !telemetry {
		t.Fatalf("native telemetry unavailable: %v; scheduler log: %s", status, integrationTestRead(t, filepath.Join(home, "scheduler.log")))
	}
	if obj(status["queue"])["legacyOccupied"] != false {
		t.Fatal("completed packaged job retained its execution lease")
	}
	gate := &Gate{State: install.state, Slot: filepath.Join(install.state, "execution.slot")}
	fixtureUntil(t, 5*time.Second, func() bool {
		unlock, err := LockPrivate(gate, "")
		if err != nil {
			return false
		}
		defer unlock()
		_, err = os.Stat(gate.Slot)
		return errors.Is(err, os.ErrNotExist)
	})
	for _, args := range f.calls {
		if len(args) > 1 && args[0] == "service" && args[1] == "bootout" {
			t.Fatal("Go upgrade restarted its daemon")
		}
	}
	if after := installBundleSnapshot(t, install.app); !reflect.DeepEqual(appBefore, after) {
		t.Fatal("packaged self-install or retry mutated the application")
	}
	assertInstallerNoAppCommands(t, f)
	// The documented removal, after the app quit and stopped its helpers. Nothing
	// but the login item was ever registered, so the others read as notFound.
	for _, helper := range []*exec.Cmd{scheduler, daemon} {
		_ = helper.Process.Signal(syscall.SIGTERM)
		_ = helper.Wait()
	}
	for _, service := range []string{"queue", "resources", "remote"} {
		managedRuntime.statuses[service] = "notFound"
	}
	install.unregisterServices = true
	if err := runPackaged(); err != nil {
		t.Fatalf("packaged app could not be removed: %v", err)
	}
	if _, err := os.Lstat(cli); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("removal retained the CLI wrapper", err)
	}
	if after := installBundleSnapshot(t, install.app); !reflect.DeepEqual(appBefore, after) {
		t.Fatal("removal mutated the application")
	}
	if string(integrationTestRead(t, private)) != "preserved private fixture" {
		t.Fatal("removal changed private data")
	}
}
