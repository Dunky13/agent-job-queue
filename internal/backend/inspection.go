package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Dunky13/agent-job-queue/internal/policy"
	"github.com/Dunky13/agent-job-queue/internal/wire"
	"github.com/google/shlex"

	"github.com/Dunky13/agent-job-queue/internal/trustedexec"
)

var genericTitles = map[string]bool{"Shell batch": true, "Python batch": true, "Validation batch": true, "Active validation batch": true}

func DisplayText(value string, limit int) string {
	runes := []rune{}
	for _, r := range value {
		if !unicode.IsPrint(r) {
			r = ' '
		}
		runes = append(runes, r)
	}
	runes = []rune(strings.Join(strings.Fields(string(runes)), " "))
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

// commandLimit bounds one job's share of a status, which the shells read up to 2 MB of.
const commandLimit = 4096

// commandText is the command as a person would type it, cut with an ellipsis when it is very long.
func commandText(argv []string) string {
	words := make([]string, len(argv))
	for i, word := range argv {
		words[i] = shellQuote(word)
	}
	runes := []rune(strings.Join(words, " "))
	if len(runes) > commandLimit {
		runes = append(runes[:commandLimit-1], '…')
	}
	return string(runes)
}
func SafeSummary(argv []string) (string, string) {
	executable := ""
	if len(argv) > 0 {
		executable = DisplayText(filepath.Base(argv[0]), 80)
	}
	base := strings.TrimSuffix(strings.ToLower(executable), ".exe") // A Windows program is named with its extension.
	if len(argv) > 1 && !strings.HasPrefix(argv[1], "-") {
		extension := strings.ToLower(filepath.Ext(argv[1]))
		if extension == ".sh" || extension == ".py" || extension == ".js" || extension == ".mjs" || extension == ".cjs" {
			return DisplayText(filepath.Base(argv[1]), 120), executable
		}
	}
	for _, shell := range []string{"sh", "bash", "zsh", "fish", "dash"} {
		if base == shell {
			return "Shell batch", executable
		}
	}
	if strings.HasPrefix(base, "python") {
		return "Python batch", executable
	}
	if base == "go" && len(argv) > 1 {
		title := map[string]string{"test": "Go tests", "build": "Go build", "vet": "Go vet"}[argv[1]]
		if title == "" {
			title = "Go batch"
		}
		return title, executable
	}
	if len(argv) > 0 {
		if title := commandTitle(base, argv[1:]); title != "" {
			return title, executable
		}
	}
	if containsString([]string{"npm", "pnpm", "yarn", "bun", "node", "npx", "uv", "cargo", "swift", "make"}, base) {
		return executable + " batch", executable
	}
	if title := verbTitles[base]; title != "" {
		return title, executable
	}
	if executable == "" {
		return "Validation batch", ""
	}
	return executable, executable
}

var verbTitles = map[string]string{"typecheck": "Typecheck", "type-check": "Typecheck", "tsc": "Typecheck", "tsgo": "Typecheck", "test": "Tests", "tests": "Tests", "vitest": "Tests", "jest": "Tests", "mocha": "Tests", "ava": "Tests", "pytest": "Tests", "nextest": "Tests", "playwright": "Browser tests", "build": "Build", "lint": "Lint", "clippy": "Lint", "check": "Checks", "vet": "Go vet"}

// operationTitles are titles that read back as the same operation.
var operationTitles = map[string]string{"tests": "Tests", "browser-tests": "Browser tests", "native-tests": "Native tests", "race-tests": "Race tests", "full-tests": "Full tests", "build": "Build", "lint": "Lint", "typecheck": "Typecheck", "dependencies": "Dependencies", "benchmark": "Benchmark", "checks": "Checks"}

// commandTitle names what a tool with subcommands, tasks or targets was asked
// to do, or returns "".
func commandTitle(tool string, args []string) string {
	words := []string{}
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		if arg := args[i]; strings.HasPrefix(arg, "-") {
			if profileTakesValue(tool, arg) {
				i++
			}
		} else if !strings.Contains(arg, "=") {
			words = append(words, arg)
		}
	}
	switch tool {
	case "docker", "docker-compose":
		if len(words) > 1 && (words[0] == "compose" || words[0] == "buildx") {
			words = words[1:]
		}
		if len(words) > 0 && (words[0] == "build" || words[0] == "bake") {
			return "Build"
		}
	case "mvn", "mvnw":
		// Maven runs every phase up to the last one named.
		title := ""
		for _, word := range words {
			if phase := map[string]string{"compile": "Build", "test": "Tests", "package": "Build", "integration-test": "Tests", "verify": "Checks", "install": "Build", "deploy": "Build"}[word]; phase != "" {
				title = phase
			}
		}
		return title
	case "gradle", "gradlew":
		for _, word := range words {
			task := word[strings.LastIndex(word, ":")+1:]
			switch {
			case strings.HasPrefix(task, "test") || strings.HasSuffix(task, "Test"):
				return "Tests"
			case task == "build" || strings.HasPrefix(task, "assemble") || strings.HasPrefix(task, "compile"):
				return "Build"
			case strings.HasPrefix(task, "lint"):
				return "Lint"
			case task == "check":
				return "Checks"
			}
		}
	case "xcodebuild":
		for _, word := range words {
			if action := map[string]string{"test": "Tests", "test-without-building": "Tests", "build": "Build", "build-for-testing": "Build", "archive": "Build", "analyze": "Lint"}[word]; action != "" {
				return action
			}
		}
		// Building is the default action.
		if containsString(args, "-scheme") || containsString(args, "-target") {
			return "Build"
		}
	case "npm", "pnpm", "yarn", "bun", "node", "npx", "turbo", "uv", "cargo", "swift", "make", "gmake", "just":
		targets := containsString([]string{"make", "gmake", "just"}, tool)
		manager := containsString([]string{"npm", "pnpm", "yarn", "bun"}, tool)
		if manager && len(words) > 0 && (words[0] == "ci" || words[0] == "install") {
			return "Dependencies"
		}
		for _, word := range words[:min(3, len(words))] {
			if title := verbTitles[word]; title != "" {
				return title
			}
			// A compound target or script, such as test-unit or test:e2e.
			if (targets || manager) && strings.ContainsAny(word, "-_:") {
				if title := operationTitles[profileOperation(word)]; title != "" {
					return title
				}
			}
		}
	}
	return ""
}
func ProjectDescription(g *Gate, directory string) Object {
	if value, ok := g.ProjectCache[directory]; ok {
		return value
	}
	project := filepath.Base(directory)
	if project == "." || project == "/" {
		project = "Unknown project"
	}
	result := Object{"project": project, "branch": "", "directory": directory}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := trustedexec.CommandContext(ctx, "/usr/bin/git", "-C", directory, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel", "--abbrev-ref", "HEAD")
	cmd.Env = envList(g.ControlEnv)
	output, err := cmd.Output()
	if err == nil {
		lines := strings.Split(strings.TrimSpace(string(output)), "\n")
		if len(lines) == 3 {
			if filepath.Base(lines[0]) == ".git" {
				result["project"] = filepath.Base(filepath.Dir(lines[0]))
			} else {
				result["project"] = filepath.Base(lines[1])
			}
			result["branch"] = DisplayText(lines[2], 120)
		}
	}
	result["project"] = DisplayText(text(result["project"]), 120)
	result["learningScope"] = profileDirectoryScope(directory)
	g.ProjectCache[directory] = result
	return result
}
func MakeDescription(g *Gate, argv []string, directory, label string) (Object, error) {
	title, executable := SafeSummary(argv)
	if label != "" {
		if strings.TrimSpace(label) == "" || len([]rune(label)) > 120 {
			return nil, errors.New("Label must be 1 to 120 printable characters")
		}
		for _, r := range label {
			if !unicode.IsPrint(r) {
				return nil, errors.New("Label must be 1 to 120 printable characters")
			}
		}
		title = strings.TrimSpace(label)
	}
	result := Object{}
	for k, v := range ProjectDescription(g, directory) {
		result[k] = v
	}
	result["title"] = title
	result["executable"] = executable
	if kind := profileCommandKind(argv, title, executable); kind != "" {
		result["learningKind"] = kind
	}
	tool, operation := profileClassify(argv, title, executable)
	result["learningTool"], result["learningOperation"] = tool, operation
	result["learningFeatures"] = profileFeatures(argv, directory, tool)
	return result, nil
}
func payloadLabel(payload Object) string {
	label := text(payload["label"])
	if boolean(payload["explicit_label"]) || !genericTitles[label] {
		return label
	}
	return ""
}
func CacheDescription(g *Gate, value string, description Object) error {
	if _, err := g.PayloadPath(value); err != nil {
		return err
	}
	if err := WritePrivate(filepath.Join(g.Metadata, value+".json"), description); err != nil {
		return err
	}
	g.DescriptionCache[value] = description
	return nil
}
func ReadDescription(g *Gate, value string) (Object, error) {
	if _, err := g.PayloadPath(value); err != nil {
		return nil, err
	}
	if cached := g.DescriptionCache[value]; cached != nil {
		return cached, nil
	}
	description, err := ReadPrivate(filepath.Join(g.Metadata, value+".json"))
	if err == nil {
		g.DescriptionCache[value] = description
	}
	return description, err
}
func CommandToken(task Object) string {
	if value := text(task["token"]); validToken(value) {
		return value
	}
	command, ok := task["command"].(string)
	if !ok {
		return ""
	}
	fields, err := shlex.Split(command)
	if err != nil || len(fields) < 2 || fields[len(fields)-2] != "execute" || !validToken(fields[len(fields)-1]) {
		return ""
	}
	return fields[len(fields)-1]
}
func DescribeTask(g *Gate, task Object, state string) (Object, error) {
	value := CommandToken(task)
	description := g.DescriptionCache[value]
	if value != "" && description == nil {
		var err error
		description, err = ReadDescription(g, value)
		if errors.Is(err, os.ErrNotExist) {
			path, _ := g.PayloadPath(value)
			payload, e := ReadJobPayload(path)
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				return nil, e
			}
			if payload != nil {
				argv, e := stringsFrom(payload["argv"])
				if e != nil {
					return nil, e
				}
				description, err = MakeDescription(g, argv, text(payload["cwd"]), payloadLabel(payload))
			} else {
				err = nil
			}
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if description == nil {
		description = Object{}
		for k, v := range ProjectDescription(g, text(task["path"])) {
			description[k] = v
		}
		description["title"] = "Validation batch"
		if state == "running" {
			description["title"] = "Active validation batch"
		}
		description["executable"] = ""
	}
	result := Object{}
	for _, key := range []string{"project", "branch", "directory", "title", "executable"} {
		value, ok := description[key].(string)
		if !ok {
			return nil, errors.New("Invalid cached job description")
		}
		result[key] = value
	}
	explicitGeneric := false
	if value != "" && genericTitles[text(result["title"])] {
		path, _ := g.PayloadPath(value)
		payload, err := ReadJobPayload(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if payload != nil {
			explicitGeneric = boolean(payload["explicit_label"])
			argv, err := stringsFrom(payload["argv"])
			if err != nil {
				return nil, err
			}
			title, executable := SafeSummary(argv)
			if !explicitGeneric && !genericTitles[title] {
				result["title"] = title
				result["executable"] = executable
			}
		}
	}
	label, ok := task["label"].(string)
	if ok && strings.TrimSpace(label) != "" && (!genericTitles[label] || explicitGeneric || genericTitles[text(result["title"])]) {
		result["title"] = DisplayText(label, 120)
	}
	if value != "" {
		// The classification is known only at submission, so the cached file keeps
		// it; the returned description stays limited to the display fields.
		persisted := Object{}
		for k, v := range result {
			persisted[k] = v
		}
		for _, key := range []string{"learningTool", "learningOperation", "learningFeatures"} {
			if v, ok := description[key]; ok {
				persisted[key] = v
			}
		}
		if !jsonEqual(g.DescriptionCache[value], persisted) {
			if err := CacheDescription(g, value, persisted); err != nil {
				return nil, err
			}
		}
		g.DescriptionCache[value] = persisted
	}
	return result, nil
}
func LegacyOccupied(g *Gate) bool {
	if _, err := os.Lstat(g.Slot); errors.Is(err, os.ErrNotExist) {
		return false
	}
	unlock, err := LockPrivate(g, "")
	if err != nil {
		return true
	}
	defer unlock()
	if _, err := os.Lstat(g.Slot); errors.Is(err, os.ErrNotExist) {
		return false
	}
	manifest, err := SharedManifest(g)
	return err != nil || manifest == nil
}
func StatusData(g *Gate) (wire.Snapshot, error) {
	if err := g.Prepare(); err != nil {
		return wire.Snapshot{}, err
	}
	snapshot, err := g.RecentSnapshot(recentDoneJobs)
	if err != nil {
		return wire.Snapshot{}, err
	}
	scheduling, err := SchedulingView(g)
	if err != nil {
		return wire.Snapshot{}, err
	}
	jobs := []wire.Job{}
	doneEntries := []Object{}
	entries := []Object{}
	for key, raw := range obj(snapshot["tasks"]) {
		id, err := strconv.Atoi(key)
		if err != nil || id < 0 {
			return wire.Snapshot{}, errors.New("Invalid task ID")
		}
		task := obj(raw)
		if task == nil {
			return wire.Snapshot{}, errors.New("Invalid task")
		}
		name, details, err := TaskStatus(task)
		if err != nil {
			return wire.Snapshot{}, err
		}
		entry := Object{"id": id, "task": task, "end": details["end"]}
		if name == "Done" {
			doneEntries = append(doneEntries, entry)
		} else {
			entries = append(entries, entry)
		}
	}
	sort.Slice(doneEntries, func(i, j int) bool {
		a, b := text(doneEntries[i]["end"]), text(doneEntries[j]["end"])
		if a != b {
			return a > b
		}
		ai, _ := integer(doneEntries[i]["id"])
		bi, _ := integer(doneEntries[j]["id"])
		return ai > bi
	})
	entries = append(entries, doneEntries[:min(recentDoneJobs, len(doneEntries))]...)
	lanes := obj(snapshot["lanes"])
	for _, entry := range entries {
		id, _ := integer(entry["id"])
		task := obj(entry["task"])
		name, details, err := TaskStatus(task)
		if err != nil {
			return wire.Snapshot{}, err
		}
		if taskIsLease(task) {
			job, err := leaseStatusJob(id, task, details, scheduling)
			if err != nil {
				return wire.Snapshot{}, err
			}
			jobs = append(jobs, job)
			continue
		}
		state := strings.ToLower(name)
		receipt, err := g.Receipt(id)
		if err != nil {
			return wire.Snapshot{}, err
		}
		value := CommandToken(task)
		resources := obj(obj(scheduling["jobs"])[value])
		ownedWaiting := name == "Stashed" && value != ""
		if ownedWaiting {
			state = "queued"
		}
		phase := name
		if name == "Running" && receipt != nil && receipt["pgid"] == nil {
			phase = "Starting, waiting for its slot"
		}
		if (ownedWaiting || name == "Queued") && scheduling["mode"] == "adaptive" {
			phase = text(obj(resources["decision"])["reason"])
			if phase == "" {
				phase = "Waiting for resource admission"
			}
		}
		if name == "Done" && receipt != nil {
			phase = "Finishing cleanup"
		}
		priority := 0
		if raw, present := task["priority"]; present {
			valid := false
			priority, valid = integer(raw)
			if !valid {
				return wire.Snapshot{}, errors.New("Queue returned an invalid priority")
			}
		}
		description, err := DescribeTask(g, task, state)
		if err != nil {
			return wire.Snapshot{}, err
		}
		job := wire.Job{ID: id, State: state, Priority: priority, SubmittedAt: nullableText(task["created_at"]), StartedAt: nullableText(details["start"]), FinishedAt: nullableText(details["end"]), LogPath: g.LogPathFromTask(id, task), CanReorder: name == "Queued" || ownedWaiting, CanStart: name == "Queued" || ownedWaiting, CanCancel: name == "Queued" || name == "Stashed" || name == "Running" || name == "Paused", Phase: phase, Project: text(description["project"]), Branch: text(description["branch"]), Directory: text(description["directory"]), Title: text(description["title"]), Executable: text(description["executable"]), Command: text(task["command_line"]), Lane: taskLane(task), Kind: "command"}
		if name == "Done" {
			code, err := ResultCode(details["result"])
			if err != nil {
				return wire.Snapshot{}, err
			}
			job.ExitCode = &code
		}
		if resources != nil {
			value, err := decodeWire[wire.Resources](resources)
			if err != nil {
				return wire.Snapshot{}, err
			}
			// A decision describes a waiting job. The status file can lag the queue,
			// so a job that has started must not keep its refusal.
			if name != "Queued" && name != "Stashed" {
				value.Decision = nil
			}
			job.Resources = &value
		}
		jobs = append(jobs, job)
	}
	active, waiting, done := []wire.Job{}, []wire.Job{}, []wire.Job{}
	for _, job := range jobs {
		switch job.State {
		case "running", "paused", "held":
			active = append(active, job)
		case "done", "released", "expired", "dropped":
			done = append(done, job)
		default:
			waiting = append(waiting, job)
		}
	}
	lanePriority := func(job wire.Job) int {
		priority, _ := integer(obj(lanes[job.Lane])["priority"])
		return priority
	}
	sort.Slice(active, func(i, j int) bool { return active[i].ID < active[j].ID })
	sort.Slice(waiting, func(i, j int) bool {
		if a, b := lanePriority(waiting[i]), lanePriority(waiting[j]); a != b {
			return a > b
		}
		if a, b := waiting[i].Priority, waiting[j].Priority; a != b {
			return a > b
		}
		return waiting[i].ID < waiting[j].ID
	})
	position := 0
	lanePositions := map[string]int{}
	for index := range waiting {
		job := &waiting[index]
		if job.State == "queued" {
			position++
			job.QueuePosition = new(position)
			lanePositions[job.Lane]++
			if job.Kind == "lease" {
				job.Lease.Position = new(lanePositions[job.Lane])
			}
		}
	}
	sort.Slice(done, func(i, j int) bool {
		a, b := pointerText(done[i].FinishedAt), pointerText(done[j].FinishedAt)
		if a != b {
			return a > b
		}
		return done[i].ID > done[j].ID
	})
	all := append(append(active, waiting...), done...)
	group := defaultGroup(snapshot)
	limit, err := decodeWire[*int](group["parallel_tasks"])
	if err != nil {
		return wire.Snapshot{}, err
	}
	scheduler, err := decodeWire[wire.Scheduler](scheduling)
	if err != nil {
		return wire.Snapshot{}, err
	}
	status := strings.ToLower(text(group["status"]))
	if status == "" {
		status = "unknown"
	}
	statusLaneList, err := statusLanes(snapshot, limit, len(active), len(waiting))
	if err != nil {
		return wire.Snapshot{}, err
	}
	plugins, err := statusPlugins(snapshot)
	if err != nil {
		return wire.Snapshot{}, err
	}
	queue := wire.Queue{Status: status, Limit: limit, Running: len(active), Waiting: len(waiting), LegacyOccupied: LegacyOccupied(g), PausedByRestart: pausedByRestart(group)}
	// Set only while intake is closed, or when the drain file cannot be trusted.
	if until, draining, err := drainUntil(g); err != nil {
		queue.DrainError = err.Error()
	} else if draining {
		queue.DrainUntil = until.UTC().Format(time.RFC3339)
	}
	result := wire.Snapshot{UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano), Queue: queue, Jobs: all, Scheduler: &scheduler, Lanes: statusLaneList, Plugins: plugins}
	// A settings file that cannot be read must not hide the queue: the words and actions use the default
	// headroom, and the scheduler says what is wrong.
	headroom, settingsErr := LoadResourceSettings(g)
	if settingsErr != nil {
		headroom = defaultResourceSettings()
	}
	policy.Apply(&result, headroom.wire(), time.Now())
	if settingsErr != nil {
		result.Scheduler.Notes = append(result.Scheduler.Notes, wire.Note{Text: "Headroom settings unreadable", Detail: settingsErr.Error() + ". The default headroom is used until it is fixed."})
	}
	return result, nil
}

// decodeWire converts a value the daemon or resource controller owns into its
// wire type. Keys the wire type does not declare are not published.
func decodeWire[T any](value any) (T, error) {
	var result T
	data, err := json.Marshal(value)
	if err != nil {
		return result, err
	}
	if err = json.Unmarshal(data, &result); err != nil {
		return result, fmt.Errorf("Queue returned invalid status data: %w", err)
	}
	return result, nil
}

func nullableText(value any) *string {
	if result, ok := value.(string); ok {
		return &result
	}
	return nil
}

func pointerText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// statusLanes lists every lane in priority order. A daemon that predates lanes
// publishes none; its queue is reported as the default lane alone.
func statusLanes(snapshot Object, limit *int, running, waiting int) ([]wire.Lane, error) {
	published := obj(snapshot["lanes"])
	if published == nil {
		return []wire.Lane{{Name: defaultLaneName, Label: "Default", Concurrency: limit, SharesLimit: true, Running: running, Waiting: waiting}}, nil
	}
	lanes := []wire.Lane{}
	for _, lane := range sortedLanes(published) {
		value, err := decodeWire[wire.Lane](lane)
		if err != nil {
			return nil, err
		}
		lanes = append(lanes, value)
	}
	return lanes, nil
}

func statusPlugins(snapshot Object) ([]wire.Plugin, error) {
	plugins := []wire.Plugin{}
	for _, raw := range list(snapshot["plugins"]) {
		if plugin := obj(raw); plugin != nil {
			value, err := decodeWire[wire.Plugin](plugin)
			if err != nil {
				return nil, err
			}
			plugins = append(plugins, value)
		}
	}
	return plugins, nil
}

// leaseStatusJob keeps every field existing status consumers require, with
// empty project and log values: a lease has neither a command nor output.
func leaseStatusJob(id int, task, details, scheduling Object) (wire.Job, error) {
	fields := leaseFields(id, task, nil)
	state := text(fields["state"])
	phase := map[string]string{"queued": "Waiting for lane capacity", "held": "Held", "released": "Released", "expired": "Expired", "dropped": "Dropped"}[state]
	if state == "queued" && scheduling["mode"] == "adaptive" {
		if reason := text(obj(obj(obj(scheduling["leases"])[strconv.Itoa(id)])["decision"])["reason"]); reason != "" {
			phase = reason
		}
	}
	if reason := text(fields["reason"]); reason != "" && state != "queued" && state != "held" {
		phase += " (" + strings.ReplaceAll(reason, "-", " ") + ")"
	}
	title := text(task["label"])
	if strings.TrimSpace(title) == "" {
		title = "Lease"
	}
	priority, _ := integer(task["priority"])
	lease, err := decodeWire[wire.Lease](fields)
	if err != nil {
		return wire.Job{}, err
	}
	return wire.Job{ID: id, State: state, Title: DisplayText(title, 120), Priority: priority, SubmittedAt: nullableText(task["created_at"]), StartedAt: nullableText(details["start"]), FinishedAt: nullableText(details["end"]), CanReorder: state == "queued", CanStart: state == "queued", CanCancel: state == "queued" || state == "held", Phase: phase, Kind: "lease", Lane: text(fields["lane"]), Lease: &lease}, nil
}
func ValidateLimit(value int) error {
	if value < 1 || value > MaxParallel {
		return fmt.Errorf("Parallel limit must be from 1 to %d; zero means unlimited and is forbidden", MaxParallel)
	}
	return nil
}
func ValidatePriority(value int) error {
	if value < -(1<<31) || value > (1<<31)-1 {
		return errors.New("Priority must be a signed 32-bit integer")
	}
	return nil
}
func SetLimit(g *Gate, value int) error {
	if e := ValidateLimit(value); e != nil {
		return e
	}
	if e := g.Prepare(); e != nil {
		return e
	}
	result, e := g.QueueControl("limit", Object{"limit": value})
	if e != nil {
		return e
	}
	n, ok := integer(result["parallel_tasks"])
	if !ok || n != value {
		return errors.New("Queue limit was not acknowledged")
	}
	return nil
}
func StartJob(g *Gate, id int) error {
	if id < 0 {
		return errors.New("Task ID must be nonnegative")
	}
	if err := g.Prepare(); err != nil {
		return err
	}
	previous := g.ControlDeadline
	g.ControlDeadline = time.Now().Add(20 * time.Second)
	defer func() { g.ControlDeadline = previous }()
	unlock, err := LockPrivate(g, "scheduling.lock")
	if err != nil {
		return err
	}
	defer unlock()
	snapshot, err := g.ActiveSnapshot()
	if err != nil {
		return err
	}
	task := snapshotTaskByID(snapshot, id)
	name, _, err := TaskStatus(task)
	if err != nil {
		return err
	}
	value := CommandToken(task)
	lease := taskIsLease(task)
	if (name != "Queued" && name != "Stashed") || value == "" && !lease {
		return fmt.Errorf("Only a queued agent-heavy job can be started; inspect job %d", id)
	}
	// Start now overrides the global limit and resource admission, never a
	// lane's own concurrency. The daemon recounts; this check explains early.
	if lane := snapshotLane(snapshot, taskLane(task)); taskLane(task) != defaultLaneName && lane != nil {
		concurrency, _ := integer(lane["concurrency"])
		running, _ := integer(lane["running"])
		held, _ := integer(lane["held"])
		if running+held >= concurrency {
			return fmt.Errorf("%w (%s: %d of %d in use); Start now cannot exceed a lane's concurrency", errQueueLaneFull, taskLane(task), running+held, concurrency)
		}
	}
	if !lease {
		if err = ManualGrant(g, id, value); err != nil {
			return err
		}
	}
	if _, err = g.QueueControl("start", Object{"id": id}); err != nil {
		if errors.Is(err, errQueueLaneFull) && !lease {
			_ = revokeManualGrant(g, id, value)
		}
		return err
	}
	task, err = g.Task(id)
	if err != nil {
		return err
	}
	name, _, err = TaskStatus(task)
	if err != nil {
		return err
	}
	if name != "Running" && name != "Done" {
		return fmt.Errorf("Job %d start could not be verified", id)
	}
	return nil
}

// SetJobPaused pauses or resumes a running job's whole process group through the daemon, which verifies the group's
// owner, refuses a job that is not running or paused, and records the new state only once the processes have stopped
// or started.
func SetJobPaused(g *Gate, id int, paused bool) error {
	if id < 0 {
		return errors.New("Task ID must be nonnegative")
	}
	if err := g.Prepare(); err != nil {
		return err
	}
	operation := "resume-job"
	if paused {
		operation = "pause-job"
	}
	_, err := g.QueueControl(operation, Object{"id": id})
	return err
}
func Reorder(g *Gate, id int, action string, priority int) (int, error) {
	if id < 0 {
		return 0, errors.New("Task ID must be nonnegative")
	}
	if action != "next" && action != "last" && action != "priority" {
		return 0, errors.New("Invalid reorder action")
	}
	if e := ValidatePriority(priority); e != nil {
		return 0, e
	}
	result, e := g.QueueControl(action, Object{"id": id, "priority": priority})
	if e != nil {
		return 0, e
	}
	n, ok := integer(result["priority"])
	if !ok {
		return 0, errors.New("Invalid acknowledged priority")
	}
	return n, nil
}

// ReorderAll moves several waiting jobs or leases to the front (next) or end
// (last) of their lanes in one daemon operation, keeping their relative order.
func ReorderAll(g *Gate, ids []int, action string) error {
	_, e := g.QueueControl(action, Object{"ids": ids})
	return e
}

// Move places a waiting job or lease directly before or after another waiting
// item of its lane, in one daemon operation, and returns its new priority.
func Move(g *Gate, id, target int, after bool) (int, error) {
	if id < 0 || target < 0 {
		return 0, errors.New("Task ID must be nonnegative")
	}
	position := "before"
	if after {
		position = "after"
	}
	result, e := g.QueueControl("move", Object{"id": id, "target": target, "position": position})
	if e != nil {
		return 0, e
	}
	n, ok := integer(result["priority"])
	if !ok {
		return 0, errors.New("Invalid acknowledged priority")
	}
	return n, nil
}
func (g *Gate) LogPathFromTask(id int, task Object) string {
	if path := text(task["logPath"]); path != "" {
		return path
	}
	return filepath.Join(g.State, "logs", strconv.Itoa(id)+".log")
}
func (g *Gate) LogPath(id int) string {
	task, e := g.Task(id)
	if e == nil && task != nil {
		return g.LogPathFromTask(id, task)
	}
	return filepath.Join(g.State, "logs", strconv.Itoa(id)+".log")
}
