// Package backend implements the private, daemon-backed command queue.
package backend

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/paths"
	"github.com/Dunky13/agent-job-queue/internal/policy"
)

// Object retains the versioned JSON shape shared with existing installations.
// Values crossing a filesystem, process, or HTTP interface are validated by the
// owning operation before they can authorize work or mutate private state.
type Object = map[string]any

const ToolPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
const MaxParallel = policy.MaxParallel

var overrides = []string{"AGENT_HEAVY_CONFIG", "AGENT_HEAVY_STATE", "AGENT_HEAVY_LEGACY_SLOT"}

// controlEnvironmentNames is the per-platform allowlist of variables the queue
// passes to the commands it starts itself. A desktop session does not inherit a
// terminal's profile, so Linux also keeps the session variables tools there need.
func controlEnvironmentNames() []string {
	names := []string{"HOME", "PATH", "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL"}
	if runtime.GOOS == "linux" {
		names = append(names, "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "DBUS_SESSION_BUS_ADDRESS")
	}
	return names
}

func obj(value any) Object { result, _ := value.(map[string]any); return result }
func list(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case []Object:
		result := make([]any, len(v))
		for i := range v {
			result[i] = v[i]
		}
		return result
	case []string:
		result := make([]any, len(v))
		for i := range v {
			result[i] = v[i]
		}
		return result
	}
	return nil
}
func text(value any) string  { result, _ := value.(string); return result }
func boolean(value any) bool { result, _ := value.(bool); return result }
func integer(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, true
	case int64:
		n := int(v)
		return n, int64(n) == v
	case uint64:
		if v <= math.MaxInt {
			return int(v), true
		}
	case json.Number:
		n, err := strconv.ParseInt(string(v), 10, 64)
		return int(n), err == nil && int64(int(n)) == n
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v >= math.MinInt64 && v < float64(math.MaxInt64) && math.Trunc(v) == v {
			return int(v), true
		}
	}
	return 0, false
}
func number(value any) (float64, bool) {
	var n float64
	switch v := value.(type) {
	case float64:
		n = v
	case float32:
		n = float64(v)
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	case uint64:
		n = float64(v)
	case json.Number:
		var err error
		n, err = v.Float64()
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}
func token() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func validToken(value string) bool {
	if len(value) != 32 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && strings.ToLower(value) == value
}
func envMap() map[string]string {
	result := map[string]string{}
	for _, item := range os.Environ() {
		k, v, ok := strings.Cut(item, "=")
		if ok {
			result[k] = v
		}
	}
	return result
}
func envList(values map[string]string) []string {
	result := make([]string, 0, len(values))
	for k, v := range values {
		result = append(result, k+"="+v)
	}
	return result
}
func stringsFrom(value any) ([]string, error) {
	values := list(value)
	if values == nil {
		return nil, errors.New("Expected an argument list")
	}
	result := make([]string, len(values))
	for i, v := range values {
		s, ok := v.(string)
		if !ok || strings.ContainsRune(s, 0) {
			return nil, errors.New("Invalid command arguments")
		}
		result[i] = s
	}
	return result, nil
}

func decodeObject(data []byte) (Object, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value Object
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if value == nil {
		return nil, errors.New("Expected a JSON object")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("Trailing JSON content")
	}
	return value, nil
}

func fileOwned(info os.FileInfo, private bool) bool {
	if !ownedByCurrentUser(info) || !info.Mode().IsRegular() {
		return false
	}
	mask := os.FileMode(0o022)
	if private {
		mask = 0o077
	}
	return info.Mode().Perm()&mask == 0
}

// ReadPrivate refuses symlinks, anything but a regular file, other users' files,
// files other users can read or write, and files with more than one link.
func ReadPrivate(path string) (Object, error) {
	data, err := readPrivateFile(path, 32*1024*1024)
	switch {
	case errors.Is(err, paths.ErrUnsafe):
		return nil, fmt.Errorf("Unsafe private job file: %s", path)
	case errors.Is(err, paths.ErrTooLarge):
		return nil, errors.New("Private job file exceeds the size limit")
	case err != nil:
		return nil, err
	}
	return decodeObject(data)
}

// readPresent reads a private file its owner may remove at any moment, such as
// the receipt or slot member of a job that just finished. ok is false once it is gone.
func readPresent(path string) (value Object, ok bool, err error) {
	value, err = ReadPrivate(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return value, err == nil, err
}

func WritePrivate(path string, value Object) error {
	if info, err := lstat(path); err == nil {
		if !fileOwned(info, true) {
			return fmt.Errorf("Unsafe private job file: %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	temporary := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+"."+token()+".tmp")
	file, err := createTemporary(temporary)
	if err != nil {
		return err
	}
	defer os.Remove(temporary)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = replaceFile(temporary, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func privateDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ownedByCurrentUser(info) {
		return fmt.Errorf("Unsafe private directory: %s", path)
	}
	return protectDirectory(path)
}

type Gate struct {
	Config, State, Slot, Jobs, Receipts, Cancelled, Metadata string
	ControlEnv                                               map[string]string
	// Data is the data directory and SocketDir the daemon socket's directory,
	// both resolved once in NewGate. Empty means unknown: no build, <State>/run.
	Data, SocketDir, socketFor     string
	ControlDeadline                time.Time
	lateProbe                      func() error // the entry probe a run skipped, for after its drain wait
	controlContext                 context.Context
	queueControl                   func(string, Object) (Object, error)
	DescriptionCache, ProjectCache map[string]Object
}

func NewGate() (*Gate, error) {
	home, err := homeDirectory()
	if err != nil {
		return nil, err
	}
	stateDirectory, err := defaultStateDirectory(home)
	if err != nil {
		return nil, err
	}
	configDirectory, err := defaultConfigDirectory(home)
	if err != nil {
		return nil, err
	}
	state, err := paths.StateOr(stateDirectory)
	if err != nil {
		return nil, err
	}
	config, err := paths.ConfigFileOr(filepath.Join(configDirectory, "pueue.yml"))
	if err != nil {
		return nil, err
	}
	g := &Gate{Config: config, State: state, ControlEnv: map[string]string{}, DescriptionCache: map[string]Object{}, ProjectCache: map[string]Object{}}
	g.Jobs = filepath.Join(state, "jobs")
	g.Receipts = filepath.Join(state, "receipts")
	g.Cancelled = filepath.Join(state, "cancelled")
	g.Metadata = filepath.Join(state, "metadata")
	for _, name := range append(controlEnvironmentNames(), overrides...) {
		if value, ok := os.LookupEnv(name); ok {
			g.ControlEnv[name] = value
		}
	}
	platform, err := platformEnvironment()
	if err != nil {
		return nil, err
	}
	for name, value := range platform {
		g.ControlEnv[name] = value
	}
	if _, ok := g.ControlEnv["PATH"]; !ok {
		g.ControlEnv["PATH"] = ToolPath
	}
	g.SocketDir, g.socketFor = paths.SocketDirectory(state), state
	// The build number is advisory, so a missing record only leaves it unknown here.
	g.Data, _ = defaultDataDirectory(home)
	g.Slot, err = LeaseSlot(state)
	return g, err
}
func LeaseSlot(state string) (string, error) {
	value, present := os.LookupEnv("AGENT_HEAVY_LEGACY_SLOT")
	if !present {
		settings, err := ReadPrivate(filepath.Join(state, "legacy-slot.json"))
		if errors.Is(err, os.ErrNotExist) {
			return filepath.Join(state, "execution.slot"), nil
		}
		if err != nil {
			return "", fmt.Errorf("Cannot safely read the retained legacy lease configuration: %w", err)
		}
		if len(settings) != 1 {
			return "", errors.New("Invalid retained legacy lease configuration fields")
		}
		value = text(settings["slot"])
	}
	if value == "" || strings.ContainsRune(value, 0) || !filepath.IsAbs(value) {
		return "", errors.New("Legacy lease configuration must name an absolute path")
	}
	return value, nil
}
func (g *Gate) Prepare() error {
	for _, path := range []string{g.State, g.Jobs, g.Receipts, g.Cancelled, g.Metadata, filepath.Join(g.State, "workloads"), filepath.Join(g.State, "resource-runs"), filepath.Join(g.State, "resource-usage"), filepath.Join(g.State, "logs")} {
		if err := privateDirectory(path); err != nil {
			return err
		}
	}
	return nil
}

// prepareSocketDirectory makes the socket's directory. On Linux that is
// /run/user/<uid>/agent-heavy, and /run/user/<uid> must already exist: the
// login manager owns it, so without it the daemon fails visibly instead of
// binding somewhere clients would not look.
func prepareSocketDirectory(g *Gate) error {
	directory := socketDirectory(g)
	if directory == paths.RuntimeDirectory() {
		if err := requireRuntimeParent(filepath.Dir(directory)); err != nil {
			return err
		}
	}
	return privateDirectory(directory)
}

func requireRuntimeParent(parent string) error {
	info, err := os.Lstat(parent)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("The per-user runtime directory %s does not exist; start Agent Queue from a login session of this user", parent)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ownedByCurrentUser(info) || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("Unsafe per-user runtime directory: %s", parent)
	}
	return nil
}
func (g *Gate) ReceiptPath(id int) string { return filepath.Join(g.Receipts, strconv.Itoa(id)+".json") }
func (g *Gate) PayloadPath(value string) (string, error) {
	if !validToken(value) {
		return "", errors.New("Invalid private job token")
	}
	return filepath.Join(g.Jobs, value+".json"), nil
}
func (g *Gate) Receipt(id int) (Object, error) {
	value, err := ReadPrivate(g.ReceiptPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return value, err
}

type boundedOutput struct {
	bytes.Buffer
	limit    int
	exceeded bool
}

func (b *boundedOutput) ReadFrom(reader io.Reader) (int64, error) {
	// bytes.Buffer's promoted ReaderFrom would let io.Copy bypass Write and
	// its capture limit. Keep the destination's only fast path bounded too.
	return io.Copy(struct{ io.Writer }{b}, reader)
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		b.exceeded = true
		return 0, errors.New("Control output exceeds size limit")
	}
	return b.Buffer.Write(p)
}

// Snapshot retains the private task shape while callers migrate to typed jobs.
// It holds all retained history, so its cost grows with every finished job; a
// repeating caller reads ActiveSnapshot, RecentSnapshot or Task instead.
func (g *Gate) Snapshot() (Object, error) {
	return g.QueueControl("snapshot", nil)
}

// recentDoneJobs is how many finished jobs status and the scheduler look at.
const recentDoneJobs = 30

// ActiveSnapshot leaves out jobs whose cleanup has finished. An older daemon
// ignores the scope and answers with all history, so callers still check states.
func (g *Gate) ActiveSnapshot() (Object, error) {
	return g.RecentSnapshot(0)
}

// RecentSnapshot adds the most recently finished jobs to ActiveSnapshot.
func (g *Gate) RecentSnapshot(done int) (Object, error) {
	return g.QueueControl("snapshot", Object{"recentDone": done})
}

// defaultGroup reads the default queue from the daemon's private state. That
// shape is not the status wire snapshot in internal/wire.
func defaultGroup(snapshot Object) Object { return obj(obj(snapshot["groups"])["default"]) }

func (g *Gate) operationContext() context.Context {
	if g.controlContext != nil {
		return g.controlContext
	}
	return context.Background()
}
func (g *Gate) Task(id int) (Object, error) {
	task, _, err := g.taskWithQueue(id)
	return task, err
}

// taskWithQueue is Task with the default queue's settings from the same snapshot.
func (g *Gate) taskWithQueue(id int) (Object, Object, error) {
	snapshot, err := g.QueueControl("snapshot", Object{"id": id})
	if err != nil {
		return nil, nil, err
	}
	raw := obj(snapshot["tasks"])[strconv.Itoa(id)]
	if raw == nil {
		return nil, defaultGroup(snapshot), nil
	}
	value := obj(raw)
	if value == nil {
		return nil, nil, errors.New("Queue returned an invalid task")
	}
	return value, defaultGroup(snapshot), nil
}

// errQueueLockTimeout says another process held a coordination lock for the whole wait.
var errQueueLockTimeout = errors.New("Queue coordination lock did not become available")

// queueLockWait is how long LockPrivate waits for a held lock; tests shorten it.
var queueLockWait = 10 * time.Second

func LockPrivate(g *Gate, name string) (func(), error) {
	return lockPrivateWithin(g, name, queueLockWait)
}

// lockPollMax caps the wait between attempts to take a held lock. The first
// attempts follow each other within a millisecond, so a lock that is held for
// moments is not waited for in 50 ms steps.
const lockPollMax = 20 * time.Millisecond

func lockPollStep(attempt int) time.Duration {
	return min(time.Millisecond<<min(attempt, 5), lockPollMax)
}

// lockPrivateWithin is LockPrivate that gives up with errQueueLockTimeout after wait.
func lockPrivateWithin(g *Gate, name string, wait time.Duration) (func(), error) {
	ctx := g.operationContext()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if name == "" {
		name = "lease.lock"
	}
	if filepath.Base(name) != name {
		return nil, errors.New("Invalid coordination lock name")
	}
	path := filepath.Join(g.State, name)
	file, err := openPrivate(path, openLockFile)
	if err != nil {
		return nil, err
	}
	info, err := fstat(file)
	if err != nil {
		file.Close()
		return nil, err
	}
	if !fileOwned(info, true) || linkCount(info) != 1 {
		file.Close()
		return nil, errors.New("Unsafe queue coordination lock")
	}
	deadline := time.Now().Add(wait)
	var unlock func()
	var busy bool
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			file.Close()
			return nil, err
		}
		unlock, busy, err = tryLock(file)
		if err == nil {
			break
		}
		if !busy {
			file.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			file.Close()
			return nil, errQueueLockTimeout
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, ctx.Err()
		case <-time.After(lockPollStep(attempt)):
		}
	}
	return func() { unlock(); _ = file.Close() }, nil
}

func TaskStatus(task Object) (string, Object, error) {
	if task == nil {
		return "Missing", Object{}, nil
	}
	status := obj(task["status"])
	if len(status) != 1 {
		return "", nil, errors.New("Queue returned invalid task status")
	}
	for name, raw := range status {
		details := obj(raw)
		if details == nil {
			return "", nil, errors.New("Queue returned invalid task status details")
		}
		return name, details, nil
	}
	return "", nil, errors.New("Invalid task status")
}
func ResultCode(result any) (int, error) {
	if result == "Success" {
		return 0, nil
	}
	if result == "Killed" {
		return 137, nil
	}
	if result == "Errored" || result == "DependencyFailed" {
		return 125, nil
	}
	if value := obj(result); value != nil {
		if len(value) == 1 {
			if code, ok := integer(value["Failed"]); ok && code > 0 && code <= 255 {
				return code, nil
			}
		}
		if _, ok := value["FailedToSpawn"]; ok {
			return 125, nil
		}
	}
	return 0, errors.New("Queue returned an unknown task result")
}
