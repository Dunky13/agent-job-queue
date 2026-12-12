// Package preview serves an ephemeral dashboard with simulated queue data. It
// never loads installed queue settings or executes the queue controller.
package preview

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/remote"
	"github.com/Dunky13/agent-job-queue/internal/wire"
)

type fakeQueue struct {
	mu              sync.Mutex
	root            string
	events          [][]string
	offline         bool
	limit           int
	scheduler       *wire.Scheduler
	snapshot        *wire.Snapshot
	profileRevision int
	profiles        map[string]*wire.Detail
	jobs            []wire.Job
}

func clone[T any](value T) T {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	var copy T
	if err := json.Unmarshal(data, &copy); err != nil {
		panic(err)
	}
	return copy
}
func (q *fakeQueue) reset() error {
	q.events = make([][]string, 0)
	q.offline = false
	q.limit = 1
	q.scheduler = nil
	q.snapshot = nil
	q.profileRevision = 4
	q.profiles = learningProfiles()
	q.jobs = nil
	for index, title := range []string{"Build app", "Run browser tests", "Typecheck client"} {
		id, state := index+101, "queued"
		position := new(index)
		var started *string
		if index == 0 {
			state = "running"
			position = nil
			started = new("2026-01-01T10:01:00+00:00")
		}
		log := filepath.Join(q.root, strconv.Itoa(id)+".log")
		if err := os.WriteFile(log, []byte("Starting "+title+"\nPassed fixture step\n"), 0600); err != nil {
			return err
		}
		q.jobs = append(q.jobs, wire.Job{ID: id, State: state, Title: title, Project: "example-project", Branch: "feature/queue", Directory: "/example/project", Executable: "fixture-command", QueuePosition: position, SubmittedAt: new("2026-01-01T10:00:00+00:00"), StartedAt: started, LogPath: log, CanReorder: state == "queued", CanStart: state == "queued", CanCancel: true, Phase: strings.ToUpper(state[:1]) + state[1:]})
	}
	return nil
}

func (q *fakeQueue) run(_ context.Context, arguments []string, input []byte) (map[string]any, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.offline {
		return nil, errors.New("Fixture queue is offline")
	}
	if arguments[0] == "profiles" {
		result, err := q.profilesCall(arguments, input)
		if err != nil {
			return nil, err
		}
		return plainObject(result)
	}
	if slices.Equal(arguments, []string{"status", "--json"}) {
		if q.snapshot != nil {
			return statusObject(*q.snapshot)
		}
		running, waiting := 0, 0
		for _, job := range q.jobs {
			if job.State == "running" {
				running++
			}
			if job.State == "queued" {
				waiting++
			}
		}
		return statusObject(wire.Snapshot{UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano), Queue: wire.Queue{Status: "running", Limit: &q.limit, Running: running, Waiting: waiting}, Jobs: q.jobs, Scheduler: q.scheduler})
	}
	q.events = append(q.events, append([]string(nil), arguments...))
	switch arguments[0] {
	case "limit":
		q.limit, _ = strconv.Atoi(arguments[1])
	case "scheduling":
		if q.scheduler == nil {
			return nil, errors.New("Resource sampler unavailable")
		}
		if arguments[1] == "adaptive" && !q.scheduler.Available {
			return nil, errors.New("Resource sampler unavailable")
		}
		q.scheduler.Mode = arguments[1]
	default:
		id, err := strconv.Atoi(arguments[1])
		if err != nil {
			return nil, err
		}
		index := slices.IndexFunc(q.jobs, func(job wire.Job) bool { return job.ID == id })
		if index < 0 {
			return nil, errors.New("Fixture job no longer exists")
		}
		job := &q.jobs[index]
		switch arguments[0] {
		case "start":
			job.State = "running"
			job.Phase = "Running"
			job.QueuePosition = nil
			job.CanStart = false
			job.CanReorder = false
			job.StartedAt = new("2026-01-01T10:02:00+00:00")
		case "cancel":
			job.State = "cancelled"
			job.Phase = "Cancelled"
			job.QueuePosition = nil
			job.CanStart = false
			job.CanCancel = false
			job.CanReorder = false
		case "next", "last":
			waiting := make([]*wire.Job, 0)
			if arguments[0] == "next" {
				waiting = append(waiting, job)
			}
			for other := range q.jobs {
				if other != index && q.jobs[other].State == "queued" {
					waiting = append(waiting, &q.jobs[other])
				}
			}
			if arguments[0] == "last" {
				waiting = append(waiting, job)
			}
			for position, candidate := range waiting {
				candidate.QueuePosition = new(position + 1)
			}
		default:
			return nil, errors.New("Unknown fixture queue action")
		}
	}
	return map[string]any{"ok": true}, nil
}

// statusObject gives the controller interface the same plain JSON values a real
// controller's output decodes into.
func statusObject(snapshot wire.Snapshot) (map[string]any, error) { return plainObject(snapshot) }

// plainObject gives the controller interface the plain JSON values of any wire value.
func plainObject(value any) (map[string]any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	return object, json.Unmarshal(data, &object)
}

// fixtureValue rejects a field the wire contract does not declare, so a mistyped
// browser fixture fails instead of silently dropping data.
func fixtureValue(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func (q *fakeQueue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if r.Method == "GET" && r.URL.Path == "/__fixture/events" {
		writeJSON(w, 200, map[string]any{"events": q.events})
		return
	}
	if r.Method == "POST" && r.URL.Path == "/__fixture/reset" {
		if err := q.reset(); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if r.Method != "POST" || r.URL.Path != "/__fixture/state" {
		writeJSON(w, 404, map[string]any{"error": "Not Found"})
		return
	}
	var values map[string]json.RawMessage
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&values); err != nil || values == nil {
		writeJSON(w, 400, map[string]any{"error": "Invalid fixture state"})
		return
	}
	fields := []string{"profileFloors", "profileRevision", "profileCount", "profileMemberCount", "profiles", "offline", "title", "scheduler", "resources", "snapshot"}
	for key := range values {
		if !slices.Contains(fields, key) {
			writeJSON(w, 400, map[string]any{"error": "Unknown fixture state field"})
			return
		}
	}
	for _, key := range fields {
		value, exists := values[key]
		if !exists {
			continue
		}
		var err error
		switch key {
		case "profileFloors":
			if detail, ok := q.profiles[strings.Repeat("a", 64)]; ok {
				err = fixtureValue(value, &detail.Profile)
			}
		case "profileRevision":
			err = json.Unmarshal(value, &q.profileRevision)
		case "profileCount":
			var count int
			err = json.Unmarshal(value, &count)
			if err == nil && (count < 0 || count > 10000) {
				err = errors.New("Invalid fixture profile count")
			}
			if err == nil {
				template := learningProfiles()[strings.Repeat("a", 64)]
				q.profiles = make(map[string]*wire.Detail, count)
				for index := range count {
					id := fmt.Sprintf("%064x", index)
					detail := clone(template)
					detail.Profile.ID = id
					detail.Profile.Label = fmt.Sprintf("Workload %d", index)
					for memberIndex := range detail.Members {
						member := &detail.Members[memberIndex]
						oldFamily := member.Family
						member.Family = fmt.Sprintf("%064x", 1000000+index*2+memberIndex)
						member.Label = fmt.Sprintf("Workload %d task %d", index, memberIndex+1)
						for row := range detail.Variants {
							if detail.Variants[row].Family == oldFamily {
								detail.Variants[row].Family = member.Family
							}
						}
						for row := range detail.Runs {
							if detail.Runs[row].Family == oldFamily {
								detail.Runs[row].Family = member.Family
							}
						}
					}
					q.profiles[id] = detail
				}
			}
		case "profileMemberCount":
			var count int
			err = json.Unmarshal(value, &count)
			if err == nil && (count < 1 || count > 10000) {
				err = errors.New("Invalid fixture member count")
			}
			if err == nil {
				detail, exists := q.profiles[strings.Repeat("a", 64)]
				if !exists {
					err = errors.New("Missing fixture profile")
					break
				}
				detail.Members = make([]wire.Member, 0, count)
				for index := range count {
					detail.Members = append(detail.Members, wire.Member{Family: fmt.Sprintf("%064x", index), Label: fmt.Sprintf("Member %03d", index), Project: "example-project", Executable: "go", Features: []string{}, Operation: detail.Profile.Operation, Tool: "go"})
				}
				detail.Profile.MemberCount = count
				retainProfileMembers(detail)
			}
		case "profiles":
			var profiles map[string]*wire.Detail
			err = fixtureValue(value, &profiles)
			if err == nil {
				for _, detail := range profiles {
					if detail == nil {
						err = errors.New("Invalid fixture profile")
						break
					}
					// A partial fixture still lists empty arrays, as the real API does.
					detail.Members, detail.Variants, detail.Runs = orEmpty(detail.Members), orEmpty(detail.Variants), orEmpty(detail.Runs)
					detail.Significance, detail.Profile.SignificantFeatures = orEmpty(detail.Significance), orEmpty(detail.Profile.SignificantFeatures)
					detail.Profile.Confidence = previewOr(detail.Profile.Confidence, "unknown")
					for index := range detail.Members {
						detail.Members[index].Features = orEmpty(detail.Members[index].Features)
					}
					for index := range detail.Runs {
						detail.Runs[index].Features = orEmpty(detail.Runs[index].Features)
					}
				}
				q.profiles = profiles
			}
		case "offline":
			err = json.Unmarshal(value, &q.offline)
		case "title":
			var title string
			err = json.Unmarshal(value, &title)
			if err == nil {
				q.jobs[1].Title = title
			}
		case "scheduler":
			var scheduler *wire.Scheduler
			err = fixtureValue(value, &scheduler)
			if err == nil {
				q.scheduler = scheduler
			}
		case "resources":
			var resources *wire.Resources
			err = fixtureValue(value, &resources)
			if err == nil {
				q.jobs[1].Resources = resources
			}
		case "snapshot":
			var snapshot *wire.Snapshot
			err = fixtureValue(value, &snapshot)
			if err == nil && snapshot != nil {
				// The test-mode log endpoint trusts this path, so a fixture must never choose it.
				for index := range snapshot.Jobs {
					snapshot.Jobs[index].LogPath = filepath.Join(q.root, strconv.Itoa(snapshot.Jobs[index].ID)+".log")
				}
			}
			if err == nil {
				q.snapshot = snapshot
			}
		default:
			err = errors.New("Unknown fixture state field")
		}
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (q *fakeQueue) screenshotData() error {
	now := time.Now().UTC().Truncate(time.Minute)
	examples := [][3]string{{"Build desktop app", "desktop-app", "feat/menu-bar"}, {"Run browser tests", "web-dashboard", "fix/queue-refresh"}, {"Typecheck API", "api-service", "feat/job-controls"}}
	for index, example := range examples {
		job := &q.jobs[index]
		job.Title = example[0]
		job.Project = example[1]
		job.Branch = example[2]
		job.SubmittedAt = new(now.Add(-time.Duration(5-index) * time.Minute).Format(time.RFC3339))
		if index == 0 {
			job.StartedAt = new(now.Add(-2 * time.Minute).Format(time.RFC3339))
		}
		if err := os.WriteFile(job.LogPath, []byte("Starting "+example[0]+"\nExample validation step passed\n"), 0600); err != nil {
			return err
		}
	}
	return nil
}

// Run serves fake data until ctx ends. It returns its URL as one JSON line.
func Run(ctx context.Context, bind string, port int, screenshots bool, output io.Writer) error {
	ip := net.ParseIP(bind)
	if ip == nil || ip.To4() == nil || ip.IsUnspecified() || !ip.IsPrivate() && !ip.IsLoopback() {
		return errors.New("Use an explicit loopback or private IPv4 address")
	}
	if port < 0 || port > 65535 {
		return errors.New("Port must be from 0 to 65535")
	}
	root, err := os.MkdirTemp("", "agent-queue-browser-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	queue := &fakeQueue{root: root}
	if err := queue.reset(); err != nil {
		return err
	}
	if screenshots {
		if err := queue.screenshotData(); err != nil {
			return err
		}
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(bind, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	actualPort := listener.Addr().(*net.TCPAddr).Port
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	settings := remote.Settings{Hosts: []string{bind}, Port: actualPort, SecretKey: hex.EncodeToString(key)}
	options := remote.APIOptions{TestMode: true, Scheme: "http", InsecureCookie: true}
	if !screenshots {
		options.FixtureHandler = queue
	}
	handler, err := remote.NewHandler(settings, queue.run, options)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = server.Close()
		case <-done:
		}
	}()
	defer close(done)
	url := fmt.Sprintf("http://%s:%d", bind, actualPort)
	if screenshots {
		_, err = fmt.Fprintf(output, "Simulated dashboard: %s/\nAll projects and jobs are artificial. Ctrl+C stops this preview.\n", url)
	} else {
		err = json.NewEncoder(output).Encode(map[string]any{"url": url})
	}
	if err != nil {
		return err
	}
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Main runs the explicitly simulated dashboard server used by browser tests.
func Main(arguments []string) int {
	flags := flag.NewFlagSet("queue-preview", flag.ContinueOnError)
	bind := flags.String("bind", "127.0.0.1", "Explicit private or loopback IPv4 address")
	port := flags.Int("port", 0, "Port (0 selects an ephemeral port)")
	screenshots := flags.Bool("screenshots", false, "Use public screenshot examples and disable fixture mutation endpoints")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "Unexpected preview arguments")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := Run(ctx, *bind, *port, *screenshots, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
