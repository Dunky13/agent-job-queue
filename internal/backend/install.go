package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/appservices"
	"golang.org/x/sys/unix"
	"howett.net/plist"
)

// installer acts on the one app bundle at app. Every invocation is setup of that
// bundle unless InstallMain resolved unregisterServices for removal, or
// pendingInstallation pointed a copy at a retained build with pendingIdentity.
type installer struct {
	home, root, state, config, launch, app, path string
	identity                                     BuildInfo
	pendingIdentity                              *BuildInfo
	pendingBundle                                *managedBundleIdentity
	setupStop                                    <-chan struct{}
	serviceSlot                                  string
	testing                                      bool
	queueSnapshot                                func(context.Context) (Object, error)
	queueControl                                 func(context.Context, string, Object) (Object, error)

	unregisterServices bool
	automaticSetup     bool

	command          func(context.Context, []string) ([]byte, error)
	services         installServices
	host             installHost
	controller       installController
	privateLifecycle bool
	notice           func(string)
}

// announce reports an informational line that never changes setup's outcome.
func (install *installer) announce(message string) {
	if install.notice != nil {
		install.notice(message)
		return
	}
	fmt.Fprintln(os.Stdout, message)
}

var errInstallServiceNotLoaded = errors.New("Launch service is not loaded")
var errInstallPendingCleanup = errors.New("Queue migration must wait for queue work and cleanup to finish. Retained receipts or owned lease markers may still belong to running jobs. Existing files were preserved.")
var errInstallStoppedQueueUnfinished = errors.New("Managed setup requires a drained queue; stopped queue has unfinished jobs or attempts")
var errInstallPhoneCleanupIncomplete = errors.New("Phone access process cleanup is incomplete; application must be preserved")
var errInstallLoginUnverified = errors.New("The login service is notFound, so its registration cannot be verified; application must be preserved")
var errInstallAppRunning = errors.New("Agent Queue is running and owns its queue processes. Quit it, then try setup again. Removal with --unregister-services quits it once its queue is drained")

type installDrainPendingError struct {
	tasks   Object
	removal bool
}

func (err *installDrainPendingError) Error() string {
	if err.removal {
		return "Agent Queue still has active or queued jobs. Finish or cancel them, then run removal again. The app was left running and nothing was changed"
	}
	return "Queue migration requires a drained queue. Finish or cancel all queued, stashed, running, and paused jobs, then open Agent Queue again"
}

type installApprovalError struct{ service string }

func (err *installApprovalError) Error() string {
	return fmt.Sprintf("The %s service is requiresApproval; allow Agent Queue in System Settings before setup can finish", err.service)
}

type installCleanupPendingError struct{ path string }

func (err *installCleanupPendingError) Error() string { return errInstallPendingCleanup.Error() }
func (err *installCleanupPendingError) Unwrap() error { return errInstallPendingCleanup }

func installQuote(value string) string {
	if integrationShellSafe.MatchString(value) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func installDirectory(directory string) error {
	parent, err := integrationParent(filepath.Join(directory, ".installer-probe"), true)
	if err != nil {
		return err
	}
	defer parent.Close()
	return unix.Fchmod(int(parent.Fd()), 0700)
}

func installAtomic(filename string, data []byte, mode os.FileMode) error {
	parent, err := integrationParent(filename, false)
	if err != nil {
		return err
	}
	defer parent.Close()
	name := filepath.Base(filename)
	fd := int(parent.Fd())
	var old unix.Stat_t
	if err := unix.Fstatat(fd, name, &old, unix.AT_SYMLINK_NOFOLLOW); err == nil {
		if uint32(old.Mode)&unix.S_IFMT != unix.S_IFREG || old.Uid != uint32(os.Getuid()) || old.Nlink != 1 || uint32(old.Mode)&0022 != 0 {
			return errors.New("Unsafe installed file ownership or permissions")
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return err
	}
	temporary := ".install-" + token() + ".tmp"
	defer unix.Unlinkat(fd, temporary, 0)
	if err := integrationPrivateWrite(parent, temporary, data); err != nil {
		return err
	}
	if err := unix.Fchmodat(fd, temporary, uint32(mode.Perm()), unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if err := unix.Renameat(fd, temporary, fd, name); err != nil {
		return err
	}
	return parent.Sync()
}

func (install *installer) executable(name string) (string, error) {
	directories := filepath.SplitList(install.path)
	if install.testing {
		// The test tools folder leads the path. A tool missing there must not
		// resolve to the real one further along, such as /bin/launchctl.
		directories = directories[:min(1, len(directories))]
	}
	for _, directory := range directories {
		filename := filepath.Join(directory, name)
		info, err := os.Stat(filename)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return filename, nil
		}
	}
	return "", fmt.Errorf("Required tool %s is unavailable", name)
}

func installCommandContext(ctx context.Context, args []string) (context.Context, context.CancelFunc) {
	if len(args) > 1 && (args[1] == "--service-management" || args[1] == "--prepare-app-replacement") {
		// The native bridge has its own 30-second completion deadline. Allow
		// startup and delivery of its failure result before the outer bound.
		timeout := appservices.NativeCommandTimeout
		if len(args) == 4 && args[1] == "--service-management" && args[2] == "status" {
			timeout = appservices.NativeStatusTimeout
		}
		return context.WithTimeout(ctx, timeout)
	}
	if len(args) == 2 && filepath.Base(args[0]) == "agent-remote" && slices.Contains([]string{"migrate", "disable"}, args[1]) {
		return context.WithTimeout(ctx, appservices.ControllerCommandTimeout)
	}
	return context.WithTimeout(ctx, 30*time.Second)
}

func (install *installer) commandEnvironment(args []string) []string {
	environment := envMap()
	environment["PATH"] = install.path

	managedRemote := len(args) == 2 && (args[1] == "disable" || args[1] == "migrate") && args[0] == filepath.Join(install.app, "Contents/MacOS/agent-remote")
	if managedRemote {
		// Recovery targets this installation, including when launched from a
		// developer shell with private remote-controller fixture overrides.
		for key := range environment {
			if strings.HasPrefix(key, "AGENT_REMOTE_") || strings.HasPrefix(key, "AGENT_HEAVY_") {
				delete(environment, key)
			}
		}
		environment["HOME"] = install.home
	}
	if managedRemote && install.testing {
		// agent-remote then refuses to change services, settings or processes.
		environment["AGENT_QUEUE_INSTALL_TEST_MODE"] = "1"
	}
	replacement := len(args) == 3 && args[1] == "--prepare-app-replacement" && args[2] == install.app && args[0] == filepath.Join(install.app, "Contents/MacOS/AgentQueue")
	if replacement || slices.Equal(args, []string{filepath.Join(install.root, "bin/agent-heavy"), "status", "--json"}) || slices.Equal(args, []string{filepath.Join(install.app, "Contents/MacOS/agent-heavy"), "status", "--json"}) || len(args) > 1 && args[0] == filepath.Join(install.app, "Contents/MacOS/AgentQueue") && args[1] == "--service-management" {
		// Installation always targets this user's installed state. An ambient
		// developer queue override must never establish readiness for that target.
		for key := range environment {
			if strings.HasPrefix(key, "AGENT_HEAVY_") {
				delete(environment, key)
			}
		}
		environment["HOME"] = install.home
		environment["AGENT_HEAVY_STATE"] = install.state
		environment["AGENT_HEAVY_CONFIG"] = filepath.Join(install.config, "pueue.yml")
		if install.serviceSlot != "" {
			environment["AGENT_HEAVY_LEGACY_SLOT"] = install.serviceSlot
		}
	}
	return envList(environment)
}

func (install *installer) run(ctx context.Context, args ...string) ([]byte, error) {
	if install.command != nil {
		return install.command(ctx, args)
	}
	return install.runAs(ctx, args, args)
}

// runAs runs args with the environment and output limit of the command standsFor.
func (install *installer) runAs(ctx context.Context, standsFor, args []string) ([]byte, error) {
	commandPath := args[0]
	if !filepath.IsAbs(commandPath) {
		var err error
		commandPath, err = install.executable(commandPath)
		if err != nil {
			return nil, err
		}
	}
	bounded, cancel := installCommandContext(ctx, args)
	defer cancel()
	command := exec.CommandContext(bounded, commandPath, args[1:]...)
	command.Env = install.commandEnvironment(standsFor)
	output := &boundedOutput{limit: 4 * 1024 * 1024}
	command.Stdout = output
	command.Stderr = output
	command.WaitDelay = time.Second
	if err := command.Run(); err != nil {
		if bounded.Err() != nil {
			return nil, fmt.Errorf("Installer command %s timed out", filepath.Base(args[0]))
		}
		// Adapters read the output to classify a failure.
		return output.Bytes(), fmt.Errorf("Installer command %s failed: %w", filepath.Base(args[0]), err)
	}
	return output.Bytes(), nil
}

// runRemote runs the app's agent-remote and keeps the reason it reports.
func (install *installer) runRemote(ctx context.Context, action string) error {
	output, err := install.run(ctx, filepath.Join(install.app, "Contents/MacOS/agent-remote"), action)
	if err == nil {
		return nil
	}
	// A failure is one {"error": text} object on the combined output; other lines may surround it.
	for _, line := range strings.Split(string(output), "\n") {
		failure, decodeErr := decodeObject([]byte(line))
		if reason, ok := failure["error"].(string); decodeErr == nil && len(failure) == 1 && ok && reason != "" {
			// One line only: the app reads setup state markers from this output.
			return fmt.Errorf("%w: %s", err, DisplayText(reason, 500))
		}
	}
	return err
}

func installServiceAbsent(output []byte, exitCode int, label string) bool {
	return appservices.LaunchServiceAbsent(output, exitCode, label)
}

func (install *installer) loaded(ctx context.Context, label string) bool {
	_, err := install.loginServices().Print(ctx, label)
	return err == nil
}

// validateServices returns the legacy lease slot the existing definitions name.
func (install *installer) validateServices() (string, error) {
	configuredSlot, err := install.configuredSlot()
	if err != nil {
		return "", err
	}
	serviceSlot := ""
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		filename := filepath.Join(install.launch, label+".plist")
		exists, err := pathExists(filename)
		if err != nil {
			return "", err
		}
		if !exists {
			continue
		}
		value, err := readBundlePlist(filename)
		if err != nil {
			return "", err
		}
		if value["Label"] != label {
			return "", errors.New("Existing launch agent has an unexpected service identity")
		}
		args, err := stringsFrom(value["ProgramArguments"])
		if err != nil {
			return "", err
		}
		if raw, present := value["Program"]; present {
			program, valid := raw.(string)
			if !valid || len(args) == 0 || program != args[0] {
				return "", errors.New("Existing launch agent Program differs from its expected executable; preserve its behavior before opening Agent Queue again")
			}
		}
		valid := false
		if label == "io.went.agent-heavy" {
			valid = len(args) == 2 && args[0] == filepath.Join(install.root, "bin/agent-heavy") && args[1] == "daemon"
		} else {
			valid = len(args) == 2 && args[0] == filepath.Join(install.root, "bin/agent-heavy") && args[1] == "scheduler"
		}
		if !valid {
			return "", errors.New("Existing launch agent is customized; preserve its behavior before opening Agent Queue again")
		}
		environment := Object{}
		if raw, present := value["EnvironmentVariables"]; present {
			environment = obj(raw)
			if environment == nil {
				return "", errors.New("Existing launch agent environment is invalid")
			}
		}
		for key, expected := range map[string]string{"HOME": install.home, "AGENT_HEAVY_STATE": install.state, "AGENT_HEAVY_CONFIG": filepath.Join(install.config, "pueue.yml")} {
			if raw, present := environment[key]; present {
				actual, valid := raw.(string)
				if !valid || actual != expected {
					return "", fmt.Errorf("Existing launch agent %s differs from the installation target; preserve its configuration before opening Agent Queue again", key)
				}
			}
		}
		slot := configuredSlot
		if raw, present := environment["AGENT_HEAVY_LEGACY_SLOT"]; present {
			actual, valid := raw.(string)
			if !valid || !integrationValidPath(actual) {
				return "", errors.New("Existing launch agent AGENT_HEAVY_LEGACY_SLOT must name a valid absolute path")
			}
			slot = actual
		}
		if serviceSlot != "" && serviceSlot != slot {
			return "", errors.New("Existing queue and resource controller use different legacy slots; reconcile their configuration before opening Agent Queue again")
		}
		serviceSlot = slot
	}
	if serviceSlot == "" {
		serviceSlot = configuredSlot
	}
	return serviceSlot, nil
}

// configuredSlot is the queue lease an installation retained. legacy-slot.json
// is the current on-disk name; the runtime reads it through LeaseSlot.
func (install *installer) configuredSlot() (string, error) {
	settings, err := ReadPrivate(filepath.Join(install.state, "legacy-slot.json"))
	if errors.Is(err, os.ErrNotExist) {
		return filepath.Join(install.state, "execution.slot"), nil
	}
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	return installValidateSlot(raw)
}

func installReadInfo(filename string) (BuildInfo, error) {
	raw, err := readOwnedFile(filename, 16384)
	if err != nil {
		return BuildInfo{}, err
	}
	return ValidateBuildInfo(raw)
}

func installValidateAppPath(home, app string) error {
	if !integrationValidPath(app) || filepath.Clean(app) != app || !strings.HasSuffix(filepath.Base(app), ".app") {
		return errors.New("App bundle must be a direct application in /Applications or your home Applications directory")
	}
	parent := filepath.Dir(app)
	if parent != "/Applications" && parent != filepath.Join(home, "Applications") {
		return errors.New("Move Agent Queue to /Applications or your home Applications directory before setup")
	}
	return nil
}

// Open every parent without following symlinks. Root ownership is permitted only
// for immutable bundle resources, never for installed private state or locks.
// /Applications is an Apple-managed shared parent and must not be chmodded.
func installPayloadParent(root, filename string) (*os.File, error) {
	if !integrationValidPath(root) || filepath.Clean(root) != root || !integrationValidPath(filename) || filepath.Clean(filename) != filename || !strings.HasPrefix(filename, root+string(filepath.Separator)) {
		return nil, errors.New("Installer read escapes its canonical payload boundary")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	current := ""
	for _, part := range strings.Split(strings.TrimPrefix(filepath.Dir(filename), "/"), "/") {
		current += "/" + part
		child, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = child
		var info unix.Stat_t
		if err := unix.Fstat(fd, &info); err != nil {
			_ = unix.Close(fd)
			return nil, err
		}
		inside := current == root || strings.HasPrefix(current, root+"/")
		owner := info.Uid == uint32(os.Getuid()) || info.Uid == 0
		sharedTemporary := !inside && info.Uid == 0 && uint32(info.Mode)&unix.S_ISVTX != 0
		sharedApplications := !inside && current == "/Applications" && info.Uid == 0 && uint32(info.Mode)&0002 == 0
		if !owner || (uint32(info.Mode)&0022 != 0 && !sharedTemporary && !sharedApplications) {
			_ = unix.Close(fd)
			return nil, errors.New("Installer payload has unsafe parent ownership or permissions")
		}
	}
	return os.NewFile(uintptr(fd), filepath.Dir(filename)), nil
}

func installReadPayload(root, filename string, limit int64) ([]byte, error) {
	parent, err := installPayloadParent(root, filename)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	fd, err := unix.Openat(int(parent.Fd()), filepath.Base(filename), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), filename)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG || (info.Uid != uint32(os.Getuid()) && info.Uid != 0) || uint32(info.Mode)&0022 != 0 || info.Nlink != 1 {
		return nil, errors.New("Installer payload has unsafe ownership, permissions, or file type")
	}
	before := integrationStatIdentity(&info)
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("Installer payload exceeds its size limit")
	}
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, err
	}
	if before != integrationStatIdentity(&info) {
		return nil, errors.New("Installer payload changed during inspection")
	}
	return data, nil
}

func (install *installer) readPayload(filename string, limit int64) ([]byte, error) {
	return installReadPayload(install.app, filename, limit)
}

// SparkleFramework and sparkleLinks describe the only symlinks an app bundle may
// contain: the trimmed Sparkle.framework's version links, relative to the framework.
const SparkleFramework = "Contents/Frameworks/Sparkle.framework"

var sparkleLinks = map[string]string{
	"Versions/Current": "B",
	"Sparkle":          "Versions/Current/Sparkle",
	"Resources":        "Versions/Current/Resources",
	"Autoupdate":       "Versions/Current/Autoupdate",
	"Updater.app":      "Versions/Current/Updater.app",
}

// SparkleLinks returns a copy of the allowed framework links, so no caller can widen
// what setup accepts.
func SparkleLinks() map[string]string {
	return maps.Clone(sparkleLinks)
}

// installBundleLink returns the target of filename, a symlink inside the bundle
// root, only when it is one of Sparkle's version links with its exact target. No
// symlink is followed while checking it.
func installBundleLink(root, filename string) (string, error) {
	relative, err := filepath.Rel(root, filename)
	if err != nil {
		return "", err
	}
	inside, found := strings.CutPrefix(relative, SparkleFramework+"/")
	want, known := sparkleLinks[inside]
	if !found || !known {
		return "", errors.New("Application payload contains a symlink or special file")
	}
	parent, err := installPayloadParent(root, filename)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	var info unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), filepath.Base(filename), &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return "", err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFLNK || (info.Uid != uint32(os.Getuid()) && info.Uid != 0) {
		return "", errors.New("Installer payload has unsafe ownership, permissions, or file type")
	}
	buffer := make([]byte, 256)
	size, err := unix.Readlinkat(int(parent.Fd()), filepath.Base(filename), buffer)
	if err != nil {
		return "", err
	}
	if string(buffer[:size]) != want {
		return "", errors.New("Application payload contains an unexpected symlink")
	}
	return want, nil
}

func installValidatePayloadTree(root string) error {
	count := 0
	var total int64
	return filepath.WalkDir(root, func(filename string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		count++
		if count > 10000 {
			return errors.New("Application payload exceeds its file limit")
		}
		if entry.IsDir() {
			parent, err := installPayloadParent(root, filepath.Join(filename, ".installer-probe"))
			if err != nil {
				return err
			}
			return parent.Close()
		}
		if entry.Type()&os.ModeSymlink != 0 {
			_, err := installBundleLink(root, filename)
			return err
		}
		if !entry.Type().IsRegular() {
			return errors.New("Application payload contains a symlink or special file")
		}
		parent, err := installPayloadParent(root, filename)
		if err != nil {
			return err
		}
		var info unix.Stat_t
		err = unix.Fstatat(int(parent.Fd()), filepath.Base(filename), &info, unix.AT_SYMLINK_NOFOLLOW)
		parent.Close()
		if err != nil {
			return err
		}
		if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG || (info.Uid != uint32(os.Getuid()) && info.Uid != 0) || uint32(info.Mode)&0022 != 0 || info.Nlink != 1 {
			return errors.New("Installer payload has unsafe ownership, permissions, or file type")
		}
		total += info.Size
		if info.Size > maxArchiveBytes || total > maxExpandedBytes {
			return errors.New("Application payload exceeds its size limit")
		}
		return nil
	})
}

// validateMarkedBundle establishes that app is a marked bundle in an allowed
// location, before validateBundle trusts anything inside it.
func (install *installer) validateMarkedBundle() error {
	if err := installValidateAppPath(install.home, install.app); err != nil {
		return err
	}
	if exists, err := pathExists(filepath.Join(install.app, "Contents/Resources/payload/Agent Queue.app")); err != nil {
		return err
	} else if exists {
		return errors.New("App bundle payload must not contain a recursive Agent Queue.app")
	}
	if err := installValidatePayloadTree(install.app); err != nil {
		return err
	}
	metadata, err := install.readPayload(filepath.Join(install.app, "Contents/Info.plist"), 16384)
	if err != nil {
		return err
	}
	var packaging map[string]any
	if _, err := plist.Unmarshal(metadata, &packaging); err != nil {
		return err
	}
	marker, present := packaging["AgentQueueServiceManagement"]
	if !present {
		return errors.New("App bundle lacks the service management packaging marker")
	}
	if marker != true {
		return errors.New("Invalid service management packaging marker")
	}
	return nil
}

// validateBundle returns the build identity of the bundle at app. It changes
// nothing, so its callers decide when that identity becomes the selected one.
func (install *installer) validateBundle() (BuildInfo, error) {
	if err := install.validateMarkedBundle(); err != nil {
		return BuildInfo{}, err
	}
	app := install.app
	if err := appservices.ValidateBundle(app); err != nil {
		return BuildInfo{}, err
	}
	filename := filepath.Join(app, "Contents/MacOS/AgentQueue")
	if _, err := install.readPayload(filename, maxArchiveBytes); err != nil {
		return BuildInfo{}, err
	}
	stat, err := os.Lstat(filename)
	if err != nil || !stat.Mode().IsRegular() {
		return BuildInfo{}, errors.New("Incomplete installer payload")
	}
	if stat.Mode().Perm()&0111 == 0 {
		return BuildInfo{}, errors.New("Installer backend binaries must be executable")
	}
	raw, err := install.readPayload(filepath.Join(app, "Contents/Resources/payload/source/build-info.json"), 16384)
	if err != nil {
		return BuildInfo{}, err
	}
	identity, err := ValidateBuildInfo(raw)
	if err != nil {
		return BuildInfo{}, err
	}
	if install.pendingIdentity != nil && !identity.Equal(*install.pendingIdentity) {
		return BuildInfo{}, errors.New("The retained app changed from the exact pending build; recovery stopped")
	}
	if install.pendingIdentity != nil {
		pending, err := installReadInfo(filepath.Join(install.root, "install-in-progress.json"))
		if err != nil || !pending.Equal(*install.pendingIdentity) {
			return BuildInfo{}, errors.New("The pending installation changed; recovery stopped")
		}
	}
	if install.pendingBundle != nil {
		if err := managedRequireBundle(install.app, *install.pendingBundle); err != nil {
			return BuildInfo{}, err
		}
	}
	raw, err = install.readPayload(filepath.Join(app, "Contents/Resources/build-info.json"), 16384)
	if err != nil {
		return BuildInfo{}, err
	}
	bundled, err := ValidateBuildInfo(raw)
	if err != nil {
		return BuildInfo{}, err
	}
	if !identity.Equal(bundled) {
		return BuildInfo{}, errors.New("Installer app and support build identities differ")
	}
	raw, err = install.readPayload(filepath.Join(app, "Contents/Info.plist"), 16384)
	if err != nil {
		return BuildInfo{}, err
	}
	var info map[string]any
	if _, err := plist.Unmarshal(raw, &info); err != nil {
		return BuildInfo{}, errors.New("Installer app metadata is invalid")
	}
	build := "0"
	if identity.Build != nil {
		build = strconv.Itoa(*identity.Build)
	}
	if info["CFBundleIdentifier"] != "io.went.agent-queue" || info["CFBundleShortVersionString"] != identity.Version || info["CFBundleVersion"] != build {
		return BuildInfo{}, errors.New("Installer app version differs from its build identity")
	}
	for _, marker := range []string{filepath.Join(install.root, "build-info.json"), filepath.Join(install.root, "install-in-progress.json")} {
		exists, err := pathExists(marker)
		if err != nil {
			return BuildInfo{}, err
		}
		if !exists {
			continue
		}
		installed, err := installReadInfo(marker)
		if err != nil {
			return BuildInfo{}, err
		}
		if install.unregisterServices {
			// Removal verifies identities but never activates code. An installed
			// old app can still be removed after preparation of a newer candidate.
			continue
		}
		if installed.Build != nil && identity.Build == nil {
			return BuildInfo{}, errors.New("Refusing to replace a tracked completed or pending installation with an untracked build")
		}
		if identity.Build != nil && installed.Build != nil {
			if *identity.Build < *installed.Build {
				return BuildInfo{}, errors.New("Refusing to install an older tracked build over a newer installation")
			}
			if *identity.Build == *installed.Build && !identity.Equal(installed) {
				return BuildInfo{}, errors.New("The same tracked build number has a different commit or version")
			}
		}
		if marker == filepath.Join(install.root, "install-in-progress.json") && !identity.Equal(installed) {
			superseded, err := install.managedPendingSuperseded(identity, installed)
			if err != nil {
				return BuildInfo{}, err
			}
			if !superseded {
				return BuildInfo{}, &installPendingError{identity: installed}
			}
		}
	}
	return identity, nil
}

func installLock(state, name string) (*os.File, error) {
	fd, err := unix.Open(filepath.Join(state, name), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		file.Close()
		return nil, err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG || info.Uid != uint32(os.Getuid()) || info.Nlink != 1 || uint32(info.Mode)&0077 != 0 {
		file.Close()
		return nil, errors.New("Unsafe installer coordination lock")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("Another installer or queue change is running; finish it before trying again: %w", err)
	}
	return file, nil
}

func installRequireDrained(tasks Object) error {
	unfinished := false
	for _, raw := range tasks {
		task := obj(raw)
		if task == nil {
			return errors.New("Cannot safely inspect an existing queue task")
		}
		status, _, err := TaskStatus(task)
		if err != nil {
			return err
		}
		if status != "Done" {
			unfinished = true
		}
	}
	if unfinished {
		return &installDrainPendingError{tasks: tasks}
	}
	return nil
}

func (install *installer) requireLegacyCleanup() error {
	receipts, err := integrationParent(filepath.Join(install.state, "receipts", ".installer-probe"), false)
	if err == nil {
		entries, readErr := receipts.ReadDir(-1)
		receipts.Close()
		if readErr != nil {
			return readErr
		}
		if len(entries) != 0 {
			return &installCleanupPendingError{path: filepath.Join(install.state, "receipts")}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	slot := install.serviceSlot
	if slot == "" {
		slot, err = install.configuredSlot()
		if err != nil {
			return err
		}
	}
	// The shared slot may be occupied by an unrelated validator. Only Agent
	// Queue's own marker names establish unfinished queue cleanup here.
	for _, name := range []string{"agent-heavy.json", "agent-heavy-lease.json"} {
		if _, err := os.Lstat(filepath.Join(slot, name)); err == nil {
			return &installCleanupPendingError{path: filepath.Join(slot, name)}
		} else if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, unix.ENOTDIR) {
			return err
		}
	}
	jobs, err := integrationParent(filepath.Join(slot, "agent-heavy-jobs", ".installer-probe"), false)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
		return nil
	}
	if err != nil {
		return err
	}
	defer jobs.Close()
	entries, err := jobs.ReadDir(-1)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return &installCleanupPendingError{path: filepath.Join(slot, "agent-heavy-jobs")}
	}
	return nil
}

func (install *installer) embeddedDefinition() bool {
	definition, err := readBundlePlist(filepath.Join(install.launch, "io.went.agent-heavy.plist"))
	if err != nil {
		return false
	}
	args, err := stringsFrom(definition["ProgramArguments"])
	return err == nil && slices.Equal(args, []string{filepath.Join(install.root, "bin/agent-heavy"), "daemon"})
}

func installValidateSlot(raw []byte) (string, error) {
	value, err := decodeObject(raw)
	if err != nil || len(value) != 1 {
		return "", errors.New("Invalid persisted queue lease setting")
	}
	slot, ok := value["slot"].(string)
	if !ok || !filepath.IsAbs(slot) || strings.ContainsRune(slot, 0) {
		return "", errors.New("Invalid persisted queue lease setting")
	}
	return slot, nil
}

func (install *installer) remoteEnabled() (bool, error) {
	filename := filepath.Join(install.config, "remote.json")
	exists, err := pathExists(filename)
	if err != nil || !exists {
		return false, err
	}
	settings, err := ReadPrivate(filename)
	if err != nil {
		return false, err
	}
	enabled, ok := settings["enabled"].(bool)
	if !ok {
		return false, errors.New("Cannot safely inspect remote access configuration")
	}
	return enabled, nil
}

func (install *installer) disabledRemoteCleanup(ctx context.Context) (bool, error) {
	if install.loaded(ctx, "io.went.agent-remote") {
		return true, nil
	}
	remoteState := filepath.Join(install.state, "remote")
	filename := filepath.Join(remoteState, "processes.json")
	if exists, err := pathExists(filename); err != nil {
		return false, err
	} else if exists {
		record, err := ReadPrivate(filename)
		if err != nil {
			return false, err
		}
		active, ok := record["active"].(bool)
		if !ok {
			return false, errors.New("Cannot safely inspect remote generation ownership")
		}
		if active {
			return true, nil
		}
	}
	parent, err := integrationParent(filepath.Join(remoteState, "children/.installer-probe"), false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer parent.Close()
	entries, err := parent.ReadDir(-1)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			return true, nil
		}
	}
	return false, nil
}

func (install *installer) validatePhoneAccessRecovery(ctx context.Context) error {
	const label = "io.went.agent-remote"
	filename := filepath.Join(install.launch, label+".plist")
	exists, err := pathExists(filename)
	if err != nil {
		return err
	}
	output, queryErr := install.loginServices().Print(ctx, label)
	if queryErr != nil && !errors.Is(queryErr, errInstallServiceNotLoaded) {
		return fmt.Errorf("Cannot inspect phone access service ownership: %w", queryErr)
	}
	loaded := queryErr == nil
	if !exists {
		if loaded {
			return errors.New("Cannot establish phone access service ownership without its launch agent definition")
		}
		return nil
	}
	definition, err := readBundlePlist(filename)
	if err != nil {
		return err
	}
	arguments, err := stringsFrom(definition["ProgramArguments"])
	if err != nil || text(definition["Label"]) != label || !slices.Equal(arguments, []string{filepath.Join(install.root, "bin/agent-remote"), "serve"}) {
		return errors.New("Phone access launch agent is customized; resolve its ownership before continuing setup")
	}
	if program, present := definition["Program"]; present && text(program) != arguments[0] {
		return errors.New("Phone access launch agent Program differs from its expected executable")
	}
	if raw, present := definition["EnvironmentVariables"]; present {
		environment := obj(raw)
		if environment == nil {
			return errors.New("Phone access launch agent environment is invalid")
		}
		for key, expected := range map[string]string{"HOME": install.home, "AGENT_REMOTE_STATE": filepath.Join(install.state, "remote"), "AGENT_REMOTE_CONFIG": filepath.Join(install.config, "remote.json")} {
			if actual, present := environment[key]; present && text(actual) != expected {
				return errors.New("Phone access launch agent targets another installation")
			}
		}
		if value, present := environment["AGENT_REMOTE_TEST_MODE"]; present && text(value) != "0" {
			return errors.New("Phone access launch agent uses a private test environment")
		}
	}
	if loaded {
		if !installLoadedServiceMatches(output, arguments) {
			return errors.New("Loaded phone access service differs from its owned launch agent; no service was stopped")
		}
	}
	return nil
}

// launchctl print exposes the loaded executable and arguments. A disk plist
// alone cannot prove which process a service label currently owns.
func installLoadedServiceMatches(output []byte, expected []string) bool {
	if len(expected) == 0 {
		return false
	}
	return installLoadedServiceProgramMatches(output, expected[0], expected)
}

func installLoadedServiceProgramMatches(output []byte, program string, expected []string) bool {
	programMatches := false
	arguments := []string{}
	inArguments := false
	programs, blocks := 0, 0
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "program = ") {
			programs++
			programMatches = line == "program = "+program
		}
		if line == "arguments = {" {
			blocks++
			inArguments = true
			continue
		}
		if inArguments {
			if line == "}" {
				inArguments = false
			} else {
				arguments = append(arguments, line)
			}
		}
	}
	return programs == 1 && blocks == 1 && !inArguments && programMatches && slices.Equal(arguments, expected)
}

func (install *installer) serviceEnvironment(previous Object) Object {
	environment := Object{}
	for key, value := range previous {
		environment[key] = value
	}
	environment["HOME"] = install.home
	environment["AGENT_HEAVY_STATE"] = install.state
	environment["AGENT_HEAVY_CONFIG"] = filepath.Join(install.config, "pueue.yml")
	environment["AGENT_HEAVY_LEGACY_SLOT"] = install.serviceSlot
	return environment
}

func (install *installer) execute(ctx context.Context) error {
	if !install.testing && runtime.GOOS != "darwin" {
		return errors.New("Agent Job Queue requires macOS")
	}
	if err := install.refusePreGo(); err != nil {
		return err
	}
	identity, err := install.validateBundle()
	if err != nil {
		return err
	}
	install.identity = identity
	if install.unregisterServices {
		return install.removeManaged(ctx)
	}
	return install.executeManaged(ctx)
}

// installReportFailure writes what the app reads from a failed setup.
func installReportFailure(output io.Writer, err error) {
	var approval *installApprovalError
	if errors.As(err, &approval) {
		// The app waits for macOS approval, then runs setup again.
		fmt.Fprintln(output, "AGENT_QUEUE_SETUP_STATE:requires-approval")
	}
	var review *installReviewError
	if errors.As(err, &review) {
		fmt.Fprintln(output, "AGENT_QUEUE_SETUP_STATE:requires-review")
	}
	fmt.Fprintf(output, "Agent Queue setup: %v\n", err)

}

const installTestLayoutRequired = "Installer test mode requires a private test home: HOME must be \"User With Spaces\" in a canonical agent-queue-install-test-* folder, AGENT_QUEUE_INSTALL_TEST_TOOLS must be its tools sibling, and all three folders must be yours with mode 0700"

func InstallMain(args []string) int {
	options, optionErr := installParseOptions(args)
	if optionErr != nil {
		fmt.Fprintln(os.Stderr, optionErr)
		return 2
	}
	home, err := os.UserHomeDir()
	if err != nil || !integrationValidPath(home) {
		fmt.Fprintln(os.Stderr, "Installer requires an absolute user home directory")
		return 1
	}
	path := ToolPath
	testing := os.Getenv("AGENT_QUEUE_INSTALL_TEST_MODE") == "1"
	if testing {
		tools := os.Getenv("AGENT_QUEUE_INSTALL_TEST_TOOLS")
		if !integrationValidPath(tools) {
			fmt.Fprintln(os.Stderr, "Installer test tools must name an absolute directory")
			return 1
		}
		if !installPrivateTestLayout(home, tools) {
			fmt.Fprintln(os.Stderr, installTestLayoutRequired)
			return 1
		}
		path = tools + string(os.PathListSeparator) + path
	}
	install := &installer{home: home, root: filepath.Join(home, ".local/share/agent-heavy"), state: filepath.Join(home, ".local/state/agent-heavy"), config: filepath.Join(home, ".config/agent-heavy"), launch: filepath.Join(home, "Library/LaunchAgents"), app: options.app, path: path, testing: testing, unregisterServices: options.unregisterServices}
	if testing {
		install.selectTestLifecycle()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if options.repairAndContinue {
		requests := make(chan os.Signal, 1)
		signal.Notify(requests, syscall.SIGUSR1)
		defer signal.Stop(requests)
		requested, done := make(chan struct{}), make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-requests:
				close(requested)
			case <-done:
			}
		}()
		install.setupStop = requested
	}
	if !options.repairAndContinue {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		ctx = bounded
	}
	if options.preflight || options.recovery != "" {
		if options.recovery != "" {
			if err := install.recover(ctx, options.recovery, options.jobID); err != nil {
				fmt.Fprintf(os.Stderr, "Agent Queue recovery: %v\n", err)
				return 1
			}
		}
		if err := installWritePreflight(install.preflight(ctx)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if options.repairAndContinue {
		err = install.repairAndExecute(ctx)
	} else {
		err = install.execute(ctx)
	}
	if err != nil {
		installReportFailure(os.Stderr, err)
		return 1
	}
	if options.unregisterServices {
		fmt.Println("Unregistered Agent Queue services. The application can now be removed; private data is preserved.")
		return 0
	}
	fmt.Println("Installed Agent Queue. Your queue is private; manage optional phone access in settings.")
	fmt.Printf("CLI: %s\n", filepath.Join(home, ".local/bin/agent-heavy"))
	return 0
}
