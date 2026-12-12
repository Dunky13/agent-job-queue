package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Dunky13/agent-job-queue/internal/appservices"
	"golang.org/x/sys/unix"
)

type installRecoveryAction struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Destructive bool   `json:"destructive"`
}

type installRecoveryJob struct {
	ID     int    `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

type installPreflightIssue struct {
	ID      string                  `json:"id"`
	Title   string                  `json:"title"`
	Detail  string                  `json:"detail"`
	Path    string                  `json:"path,omitempty"`
	Actions []installRecoveryAction `json:"actions"`
	Jobs    []installRecoveryJob    `json:"jobs,omitempty"`
}

type installPreflightReport struct {
	SchemaVersion int `json:"schemaVersion"`

	Issues []installPreflightIssue `json:"issues"`
}

type installOptions struct {
	app                string
	preflight          bool
	unregisterServices bool
	repairAndContinue  bool
	recovery           string
	jobID              *int
}

func installParseOptions(args []string) (installOptions, error) {
	options := installOptions{}
	usage := errors.New("Usage: agent-heavy install --app-bundle ABSOLUTE_APP_PATH [--preflight --json | --recover ACTION [--job-id ID] | --repair-and-continue | --unregister-services]")
	if len(args) < 2 || args[0] != "--app-bundle" || !integrationValidPath(args[1]) || filepath.Clean(args[1]) != args[1] {
		return options, usage
	}
	options.app = args[1]
	seen := map[string]bool{}
	for i := 2; i < len(args); i++ {
		flag := args[i]
		if seen[flag] {
			return options, usage
		}
		seen[flag] = true
		switch flag {
		case "--preflight":
			options.preflight = true
		case "--json":

		case "--unregister-services":
			options.unregisterServices = true
		case "--repair-and-continue":
			options.repairAndContinue = true
		case "--recover", "--job-id":
			if i+1 >= len(args) {
				return options, usage
			}
			i++
			value := args[i]
			if value == "" || strings.HasPrefix(value, "--") {
				return options, usage
			}
			switch flag {
			case "--recover":
				options.recovery = value

			case "--job-id":
				id, err := strconv.Atoi(value)
				if err != nil || id < 0 {
					return options, usage
				}
				options.jobID = &id
			}
		default:
			return options, usage
		}
	}
	if options.unregisterServices {
		home, err := os.UserHomeDir()
		if len(args) != 3 || err != nil || installValidateAppPath(home, args[1]) != nil {
			return options, usage
		}
	}
	if options.preflight != seen["--json"] || options.preflight && options.recovery != "" || options.recovery == "" && options.jobID != nil {
		return options, usage
	}
	if options.repairAndContinue && (options.preflight || options.recovery != "") {
		return options, usage
	}
	if options.recovery != "" && !slices.Contains([]string{"cleanup-job", "repair-service", "disable-phone-access", installRestoreServices, installFinishPending}, options.recovery) {
		return options, usage
	}
	if options.recovery != "" && (options.recovery == "cleanup-job") != (options.jobID != nil) {
		return options, usage
	}
	return options, nil
}

func installAction(id string) installRecoveryAction {
	values := map[string]installRecoveryAction{
		"wait":        {ID: "wait", Title: "Wait and continue"},
		"review-jobs": {ID: "review-jobs", Title: "Review jobs"},

		"cleanup-job":          {ID: "cleanup-job", Title: "Run verified cleanup"},
		"repair-service":       {ID: "repair-service", Title: "Start verified service"},
		installRestoreServices: {ID: installRestoreServices, Title: "Restore verified service files", Destructive: true},
		installFinishPending:   {ID: installFinishPending, Title: "Finish the retained pending installation", Destructive: true},
		"disable-phone-access": {ID: "disable-phone-access", Title: "Disable phone access and continue"},

		"review-configuration": {ID: "review-configuration", Title: "Review configuration"},
		"reveal":               {ID: "reveal", Title: "Show affected file"},
		"download-release":     {ID: "download-release", Title: "Download current release"},
		"move-app":             {ID: "move-app", Title: "Move to Applications and reopen"},
	}
	return values[id]
}

func installDisplayText(value string, limit int, multiline bool) string {
	var output strings.Builder
	count := 0
	for _, r := range value {
		if count >= limit {
			output.WriteRune('…')
			break
		}
		if unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\t')) {
			r = ' '
		}
		output.WriteRune(r)
		count++
	}
	return output.String()
}

func (report *installPreflightReport) add(id, title, detail, path string, actions ...string) int {
	if len(report.Issues) >= 24 {
		return -1
	}
	for i, issue := range report.Issues {
		if issue.ID == id && issue.Path == path && issue.Title == title {
			return i
		}
	}
	for _, issue := range report.Issues {
		if issue.ID == id {
			sum := sha256.Sum256([]byte(title + "\x00" + path))
			id += "-" + hex.EncodeToString(sum[:4])
			break
		}
	}
	for i, issue := range report.Issues {
		if issue.ID == id {
			return i
		}
	}
	if !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		path = ""
		filtered := actions[:0]
		for _, action := range actions {
			if action != "reveal" {
				filtered = append(filtered, action)
			}
		}
		actions = filtered
	}
	issue := installPreflightIssue{ID: id, Title: installDisplayText(title, 200, false), Detail: installDisplayText(detail, 1200, true), Path: path, Actions: []installRecoveryAction{}}
	for _, id := range actions {
		issue.Actions = append(issue.Actions, installAction(id))
	}
	report.Issues = append(report.Issues, issue)
	return len(report.Issues) - 1
}

// A preflight must not create coordination files or normalize permissions.
// Probe only an existing descriptor, preserving the kernel's ownership boundary.
func installInspectLock(directory, name string) (bool, error) {
	parent, err := integrationParent(filepath.Join(directory, name), false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer parent.Close()
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return false, err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG || info.Uid != uint32(os.Getuid()) || info.Nlink != 1 || uint32(info.Mode)&0077 != 0 {
		return false, errors.New("Unsafe installer coordination lock; inspect ownership, permissions and file type")
	}
	err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, unix.Flock(fd, unix.LOCK_UN)
}

func installInspectDirectory(directory string) error {
	parent, err := integrationParent(filepath.Join(directory, ".preflight-probe"), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return parent.Close()
}

func (install *installer) inspectService(ctx context.Context, label string) ([]byte, bool, error) {
	output, err := install.loginServices().Print(ctx, label)
	if errors.Is(err, errInstallServiceNotLoaded) {
		return nil, false, nil
	}
	return output, err == nil, err
}

func (install *installer) validateLoadedServices(ctx context.Context) error {
	for _, label := range []string{"io.went.agent-heavy", "io.went.agent-resources"} {
		output, loaded, err := install.inspectService(ctx, label)
		if err != nil {
			return fmt.Errorf("Cannot inspect background service ownership: %w", err)
		}
		if !loaded {
			continue
		}
		definition, err := readBundlePlist(filepath.Join(install.launch, label+".plist"))
		if err != nil {
			return err
		}
		arguments, err := stringsFrom(definition["ProgramArguments"])
		if err != nil {
			return err
		}
		if !installLoadedServiceMatches(output, arguments) {
			return errors.New("Loaded background service differs from its owned definition; no service was changed")
		}
	}
	return nil
}

func (install *installer) installedExecutableReady() (bool, error) {
	filename := filepath.Join(install.root, "bin/agent-heavy")
	parent, err := integrationParent(filename, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer parent.Close()
	fd, err := unix.Openat(int(parent.Fd()), "agent-heavy", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return false, err
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG || info.Uid != uint32(os.Getuid()) || info.Nlink != 1 || uint32(info.Mode)&0022 != 0 {
		return false, errors.New("Unsafe installed executable ownership, permissions or file type")
	}
	return uint32(info.Mode)&0100 != 0, nil
}

func (install *installer) inspectQueueReadiness(ctx context.Context) error {
	deadline := time.Now().Add(15 * time.Second)
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	gate := &Gate{State: install.state, ControlDeadline: deadline}
	_, err := gate.Snapshot()
	return err
}

func (install *installer) preflight(ctx context.Context) installPreflightReport {
	report := installPreflightReport{SchemaVersion: 1, Issues: []installPreflightIssue{}}
	if !install.testing && runtime.GOOS != "darwin" {
		report.add("platform-unsupported", "macOS is required", "Agent Queue installation requires macOS.", "")
		return report
	}
	var preGo *installPreGoError
	if errors.As(install.refusePreGo(), &preGo) {
		report.add("pre-go-install", "Remove the old install, then reinstall", preGo.Error(), preGo.trace, "download-release", "reveal")
		return report
	}
	identity, err := install.validateBundle()
	if err != nil {
		var pending *installPendingError
		if errors.As(err, &pending) {
			actions := []string{"download-release", "reveal"}
			if _, recoveryErr := install.pendingInstallation(ctx); recoveryErr == nil {
				actions = append([]string{installFinishPending}, actions...)
			}
			report.addPendingInstallation(err.Error(), filepath.Join(install.root, "install-in-progress.json"), actions...)
			return report
		}
		actions := []string{"download-release", "reveal"}
		if installValidateAppPath(install.home, install.app) != nil {
			actions = []string{"move-app", "reveal"}
		}
		report.add("payload-invalid", "Review the application package", err.Error(), install.app, actions...)
		if install.validateMarkedBundle() != nil {
			// Nothing in this bundle can be trusted yet, including its helpers.
			return install.preflightServices(ctx, report)
		}
	}
	install.identity = identity
	return install.preflightManaged(ctx, report)
}

func (report *installPreflightReport) addPendingInstallation(detail, path string, actions ...string) {
	index := report.add("pending-installation", "Finish the previous installation", detail, path, actions...)
	if index < 0 {
		return
	}
	for n := range report.Issues[index].Actions {
		if report.Issues[index].Actions[n].ID == "download-release" {
			report.Issues[index].Actions[n].Title = "Open release history"
		}
	}
}

func (install *installer) preflightServices(ctx context.Context, report installPreflightReport) installPreflightReport {
	privateSafe := true
	for _, directory := range []string{install.root, filepath.Join(install.root, "bin"), install.state, install.config, install.launch, filepath.Join(install.home, ".local/bin")} {
		if err := installInspectDirectory(directory); err != nil {
			report.add("private-path-unsafe", "Review private installation permissions", err.Error()+" No permissions or ownership were changed.", directory, "reveal")
			privateSafe = false
		}
	}
	// Dependent inspections must not read through an unsafe ancestor.
	if !privateSafe {
		return report
	}
	for _, entry := range []struct{ directory, name, id, title string }{
		{install.state, "install.lock", "installer-busy", "Another installation is running"},
		{install.state, "scheduling.lock", "scheduling-busy", "A queue change is running"},
		{filepath.Join(install.state, "remote"), "control.lock", "remote-busy", "Phone access settings are changing"},
	} {
		busy, err := installInspectLock(entry.directory, entry.name)
		if err != nil {
			report.add("private-path-unsafe", "Review installation coordination", err.Error(), filepath.Join(entry.directory, entry.name), "reveal")
		} else if busy {
			report.add(entry.id, entry.title, "Wait for the current operation to finish. Setup will recheck before making changes.", "", "wait")
		}
	}
	missingDefinitions := map[string]bool{}
	missingServices, missingDefinitionErr := install.missingServiceDefinitions(ctx)
	if missingDefinitionErr == nil && len(missingServices) > 0 {
		for _, service := range missingServices {
			missingDefinitions[service.label] = true
		}
		report.add("service-definitions-missing", "Restore missing background service files", "Background services are still running, but their LaunchAgent files are missing. Restore standard definitions from verified loaded commands and environment. Lost custom service options cannot be recovered. Running services and jobs will not be restarted or stopped.", install.launch, "reveal", installRestoreServices)
	}
	servicesSafe := true
	if slot, err := install.validateServices(); err == nil {
		install.serviceSlot = slot
	} else {
		servicesSafe = false
		report.add("service-configuration", "Review background service configuration", err.Error()+" Custom settings require an explicit reviewed repair.", install.launch, "review-configuration", "reveal")
	}
	if servicesSafe && len(missingDefinitions) > 0 {
		servicesSafe = false // Restore the verified missing definitions before dependent recovery.
	}
	if servicesSafe {
		if err := install.validateLoadedServices(ctx); err != nil {
			servicesSafe = false
			detail := err.Error()
			if errors.Is(err, os.ErrNotExist) && missingDefinitionErr != nil {
				detail = "A running service's LaunchAgent file is missing. Automatic restoration is unavailable: " + missingDefinitionErr.Error()
			}
			report.add("service-configuration", "Review loaded background service ownership", detail, install.launch, "reveal")
		}
	}
	if enabled, err := install.remoteEnabled(); err != nil {
		report.add("configuration-invalid", "Review phone access configuration", err.Error(), filepath.Join(install.config, "remote.json"), "reveal")
	} else {
		_, loaded, inspectErr := install.inspectService(ctx, "io.went.agent-remote")
		if inspectErr != nil {
			report.add("service-configuration", "Cannot inspect phone access service", inspectErr.Error(), install.launch, "reveal")
		} else if loaded && missingDefinitions["io.went.agent-remote"] {
			// The explicit service-file recovery must finish before phone recovery.
		} else if loaded && install.validatePhoneAccessRecovery(ctx) != nil {
			report.add("service-configuration", "Review loaded phone access ownership", "The loaded phone access service does not match a safe canonical definition. Setup will not stop it or replace its configuration.", filepath.Join(install.launch, "io.went.agent-remote.plist"), "reveal")
		} else if enabled {
			if exists, _ := pathExists(filepath.Join(install.state, "remote/error.json")); exists {
				report.add("remote-migration", "Phone access needs attention", "Review phone service diagnostics, or disable phone access and finish upgrading. Credentials and trusted certificates will be preserved. Disabling is allowed only after jobs and cleanup have finished.", filepath.Join(install.state, "remote/error.json"), "reveal", "disable-phone-access")
			}
		}
	}
	if install.embeddedDefinition() && servicesSafe {
		executableReady, executableErr := install.installedExecutableReady()
		_, loaded, err := install.inspectService(ctx, "io.went.agent-heavy")
		if executableErr != nil {
			report.add("private-path-unsafe", "Review the installed backend", executableErr.Error(), filepath.Join(install.root, "bin/agent-heavy"), "reveal")
		} else if !executableReady {
			// Normal installation repairs missing or non-executable components.
		} else if err != nil {
			report.add("service-configuration", "Cannot inspect queue service", err.Error(), install.launch, "reveal")
		} else if !loaded {
			report.add("service-not-ready", "The queue service is stopped", "Start the verified installed service before continuing. Existing jobs will not be restarted automatically.", filepath.Join(install.state, "daemon.log"), "reveal", "repair-service")
		} else if err := install.inspectQueueReadiness(ctx); err != nil {
			report.add("service-not-ready", "The queue service is not ready", "Inspect its startup diagnostics. Setup will not restart a running service or uncertain job attempts.", filepath.Join(install.state, "daemon.log"), "reveal", "wait")
		}
	}
	return report
}

func (install *installer) preflightJobs(report *installPreflightReport, tasks Object) {
	jobs := []installRecoveryJob{}
	for key, raw := range tasks {
		id, err := strconv.Atoi(key)
		status, _, statusErr := TaskStatus(obj(raw))
		if err != nil || id < 0 || statusErr != nil {
			report.add("configuration-invalid", "Cannot inspect queue jobs", "A task has an invalid identity or status.", install.state, "reveal")
			return
		}
		if status != "Done" {
			label := text(obj(raw)["label"])
			if label == "" {
				label = "Job " + key
			}
			label = installDisplayText(label, 120, false)
			jobs = append(jobs, installRecoveryJob{ID: id, Label: label, Status: status})
		}
	}
	if len(jobs) == 0 {
		return
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID < jobs[j].ID })
	index := report.add("managed-jobs", "Waiting for queue jobs", "Existing jobs continue while setup waits. Installation will resume automatically once the queue is drained. Paused or stashed jobs require an operator decision.", "", "review-jobs", "wait")
	if len(jobs) > 25 {
		jobs = jobs[:25]
	}
	if index >= 0 {
		report.Issues[index].Jobs = jobs
	}
}

func (install *installer) preflightCleanupJobs(report *installPreflightReport, tasks Object) {
	parent, err := integrationParent(filepath.Join(install.state, "receipts/.preflight-probe"), false)
	if err != nil {
		return
	}
	defer parent.Close()
	entries, err := parent.ReadDir(-1)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for i := range report.Issues {
		if report.Issues[i].ID != "pending-cleanup" {
			continue
		}
		for _, entry := range entries {
			id, err := strconv.Atoi(strings.TrimSuffix(entry.Name(), ".json"))
			if err != nil || id < 0 || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			status, _, err := TaskStatus(obj(tasks[strconv.Itoa(id)]))
			if err != nil || status != "Done" {
				continue
			}
			if len(report.Issues[i].Jobs) >= 25 {
				break
			}
			report.Issues[i].Jobs = append(report.Issues[i].Jobs, installRecoveryJob{ID: id, Label: fmt.Sprintf("Job %d", id), Status: "Cleanup pending"})
		}
		if len(report.Issues[i].Jobs) > 0 {
			report.Issues[i].Actions = append(report.Issues[i].Actions, installAction("cleanup-job"))
		}
	}
}

func (install *installer) recoveryGate() *Gate {
	g := &Gate{Config: filepath.Join(install.config, "pueue.yml"), State: install.state, Slot: install.serviceSlot, ControlEnv: map[string]string{"HOME": install.home, "PATH": install.path, "AGENT_HEAVY_STATE": install.state, "AGENT_HEAVY_CONFIG": filepath.Join(install.config, "pueue.yml")}, ControlDeadline: time.Now().Add(20 * time.Second)}
	g.Jobs = filepath.Join(g.State, "jobs")
	g.Receipts = filepath.Join(g.State, "receipts")
	g.Cancelled = filepath.Join(g.State, "cancelled")
	g.Metadata = filepath.Join(g.State, "metadata")
	return g
}

func installValidateRecoveryFiles(g *Gate, id int) error {
	for _, directory := range []string{g.Jobs, g.Receipts, g.Cancelled, g.Metadata, g.Slot, filepath.Join(g.Slot, "agent-heavy-jobs")} {
		if err := installInspectDirectory(directory); err != nil {
			return err
		}
	}
	paths := []string{g.ReceiptPath(id), filepath.Join(g.Cancelled, strconv.Itoa(id)+".json"), filepath.Join(g.Slot, "agent-heavy.json"), filepath.Join(g.Slot, "agent-heavy-lease.json")}
	if raw, err := readOwnedFile(g.ReceiptPath(id), 32*1024*1024); err == nil {
		receipt, err := decodeObject(raw)
		if err != nil {
			return err
		}
		if token, ok := receipt["token"].(string); ok && validToken(token) {
			paths = append(paths, filepath.Join(g.Jobs, token+".json"), filepath.Join(g.Slot, "agent-heavy-jobs", fmt.Sprintf("%d-%s.json", id, token)))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, path := range paths {
		if _, err := readOwnedFile(path, 32*1024*1024); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (install *installer) recover(ctx context.Context, action string, jobID *int) error {
	if !slices.Contains([]string{"cleanup-job", "repair-service", "disable-phone-access", installRestoreServices, installFinishPending}, action) {
		return errors.New("Unsupported installation recovery action")
	}
	if (action == "cleanup-job") != (jobID != nil) {
		return errors.New("This recovery action requires exactly one selected job")
	}
	if jobID != nil && *jobID < 0 {
		return errors.New("Recovery job ID must be nonnegative")
	}
	if err := install.refusePreGo(); err != nil {
		return err
	}
	if action == installFinishPending {
		return install.finishPendingInstallation(ctx)
	}
	identity, err := install.validateBundle()
	if err != nil {
		return err
	}
	install.identity = identity
	for _, directory := range []string{install.root, filepath.Join(install.root, "bin"), install.state, install.config, install.launch} {
		if err := installInspectDirectory(directory); err != nil {
			return err
		}
	}
	// Recovery cannot operate against a nonexistent installation.
	if _, err := os.Lstat(install.state); err != nil {
		return err
	}
	lock, err := installLock(install.state, "install.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	scheduling, err := installLock(install.state, "scheduling.lock")
	if err != nil {
		return err
	}
	defer scheduling.Close()
	if install.serviceSlot, err = install.validateServices(); err != nil {
		return err
	}
	if action == installRestoreServices {
		return install.restoreServiceDefinitions(ctx)
	}
	if action == "cleanup-job" {
		previous, err := appservices.Load(install.home)
		if err != nil {
			return err
		}
		if previous != nil {
			return install.recoverManagedCleanup(ctx, *jobID)
		}
	}
	if err := install.validateLoadedServices(ctx); err != nil {
		return err
	}
	report := install.preflight(ctx)
	allowed := false
	for _, issue := range report.Issues {
		for _, offered := range issue.Actions {
			if offered.ID == action {
				if jobID == nil {
					allowed = true
				} else {
					for _, job := range issue.Jobs {
						if job.ID == *jobID {
							allowed = true
						}
					}
				}
			}
		}
	}
	if !allowed {
		return errors.New("The selected recovery is no longer offered; check the current installation again")
	}
	switch action {
	case "disable-phone-access":
		if err := install.validatePhoneAccessRecovery(ctx); err != nil {
			return err
		}
		if err := install.requirePhoneAccessDrained(ctx); err != nil {
			return err
		}
		return install.runRemote(ctx, "disable")
	case "repair-service":
		if !install.embeddedDefinition() {
			return errors.New("Only an installed Go service can be started by this recovery")
		}
		if _, loaded, err := install.inspectService(ctx, "io.went.agent-heavy"); err != nil {
			return err
		} else if loaded {
			return errors.New("The service is already loaded; inspect diagnostics instead of restarting active work")
		}
		if ready, err := install.installedExecutableReady(); err != nil {
			return err
		} else if !ready {
			return errors.New("The installed backend is not executable; setup retires it instead of starting its service")
		}
		return install.loginServices().Bootstrap(ctx, filepath.Join(install.launch, "io.went.agent-heavy.plist"))
	}
	return errors.New("Unsupported installation recovery action")
}

func installWritePreflight(report installPreflightReport) error {
	report.compact()
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if len(raw) > 32*1024 {
		return errors.New("Preflight report exceeds its safe display limit; inspect installation diagnostics")
	}
	_, err = fmt.Fprintln(os.Stdout, string(raw))
	return err
}

// Keep every blocker represented even when long private paths or Unicode job
// labels would otherwise exceed the native transport's finite report budget.
func (report *installPreflightReport) compact() {
	raw, err := json.Marshal(report)
	if err != nil || len(raw) <= 30*1024 {
		return
	}
	for i := range report.Issues {
		issue := &report.Issues[i]
		issue.Detail = installDisplayText(issue.Detail, 200, true)
		if len(issue.Jobs) > 10 {
			issue.Jobs = issue.Jobs[:10]
		}
		for j := range issue.Jobs {
			issue.Jobs[j].Label = installDisplayText(issue.Jobs[j].Label, 40, false)
		}
	}
	raw, err = json.Marshal(report)
	if err != nil || len(raw) <= 30*1024 {
		return
	}
	for i := range report.Issues {
		issue := &report.Issues[i]
		if len(issue.Path) > 128 {
			issue.Path = ""
			actions := []installRecoveryAction{}
			for _, action := range issue.Actions {
				if action.ID != "reveal" {
					actions = append(actions, action)
				}
			}
			issue.Actions = actions
			issue.Detail = installDisplayText(issue.Detail, 140, true) + " Open installation settings to inspect its full private path."
		}
	}
}
