package preview

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Dunky13/agent-job-queue/internal/wire"
)

func TestPreviewQueueAndSettingsScenarios(t *testing.T) {
	q := &fakeQueue{root: t.TempDir()}
	if err := q.reset(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	run := func(arguments ...string) map[string]any {
		t.Helper()
		result, err := q.run(ctx, arguments, nil)
		if err != nil {
			t.Fatal(arguments, err)
		}
		return result
	}
	run("start", "102")
	run("drain", "--for", "30m")
	queue, _ := object(run("status", "--json")["queue"])
	if queue["running"] != float64(2) || queue["drainUntil"] == nil {
		t.Fatal(queue)
	}
	run("undrain", "--keep-paused")
	run("resume")
	run("settings", "set", "headroom.cpu", "25")
	if settings := run("settings", "get"); settings["headroom.cpu"] != float64(25) || settings["headroom.memory"] != float64(10) {
		t.Fatal(settings)
	}
	if advice := run("advice", "--json"); advice["action"] != "lower" {
		t.Fatal(advice)
	}
	if len(q.events) != 5 {
		t.Fatal("reads recorded events or changes did not", q.events)
	}
}

func TestPreviewServesGoldenLearningAndMovesWorkloads(t *testing.T) {
	q := &fakeQueue{root: t.TempDir()}
	if err := q.reset(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	list := func(filters ...string) []map[string]any {
		t.Helper()
		arguments := append([]string{"profiles", "list", "--offset", "0", "--limit", "100", "--query", ""}, filters...)
		result, err := q.run(ctx, append(arguments, "--json"), nil)
		if err != nil {
			t.Fatal(filters, err)
		}
		rows, err := members(result["profiles"])
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	all := list()
	significant := list("--significant")
	if len(all) != 8 || len(significant) != 1 || len(list("--confidence", "low")) != 1 || len(list("--tool", "go", "--project", "big")) != 2 {
		t.Fatal(len(all), significant)
	}
	first, second := all[0]["id"].(string), all[1]["id"].(string)
	correct := func(action, id, body string) map[string]any {
		t.Helper()
		result, err := q.run(ctx, []string{"profiles", action, id, "--json"}, []byte(body))
		if err != nil {
			t.Fatal(action, err)
		}
		return result
	}
	merged := correct("combine", first, `{"revision":3,"profileIds":["`+second+`"],"families":[]}`)
	rows, err := members(merged["members"])
	if err != nil || len(rows) != 3 || len(list()) != 7 || merged["revision"] != float64(4) {
		t.Fatal(rows, err)
	}
	split := correct("split", first, `{"revision":4,"family":"`+rows[2]["family"].(string)+`"}`)
	if separate, _ := members(split["members"]); len(separate) != 1 || len(list()) != 8 {
		t.Fatal(split)
	}
	if _, err := q.run(ctx, []string{"profiles", "reset", first, "--json"}, []byte(`{"revision":3,"confirm":true}`)); err == nil {
		t.Fatal("accepted stale fixture revision")
	}
	correct("edit", first, `{"revision":5,"label":"Renamed","memoryFloorBytes":1,"cpuFloorCores":1e-20}`)
	if reset := correct("reset", first, `{"revision":6,"confirm":true}`); reset["revision"] != float64(7) {
		t.Fatal(reset)
	}
	if len(q.events) != 4 {
		t.Fatal(q.events)
	}
}

func TestPreviewServesRealAPIWithIsolatedFixtureControls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, "127.0.0.1", 0, false, writer); _ = writer.Close() }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("preview did not stop")
		}
	})
	var ready struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(reader).Decode(&ready); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 3 * time.Second}
	response, err := client.Get(ready.URL + "/api/csrf")
	if err != nil {
		t.Fatal(err)
	}
	var csrf struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(response.Body).Decode(&csrf); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	post := func(path, body, token string) int {
		t.Helper()
		request, _ := http.NewRequest("POST", ready.URL+path, bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", ready.URL)
		request.Header.Set("Referer", ready.URL+"/")
		request.Header.Set("X-CSRFToken", token)
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}
	if code := post("/__fixture/state", `{"offline":true}`, ""); code != 400 {
		t.Fatal("fixture route bypassed CSRF", code)
	}
	response, err = client.Get(ready.URL + "/api/profiles?offset=7&limit=100&query=")
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Total    int              `json:"total"`
		Profiles []map[string]any `json:"profiles"`
	}
	if err := json.NewDecoder(response.Body).Decode(&catalog); err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if catalog.Total != 8 || len(catalog.Profiles) != 1 {
		t.Fatal(catalog)
	}
	if code := post("/__fixture/state", `{"offline":true}`, csrf.Token); code != 200 {
		t.Fatal(code)
	}
	response, err = client.Get(ready.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 502 {
		t.Fatal("offline scenario not preserved")
	}
	if code := post("/__fixture/reset", `{}`, csrf.Token); code != 200 {
		t.Fatal(code)
	}
}

func TestPreviewRejectsPublicAndWildcardBindings(t *testing.T) {
	for _, bind := range []string{"0.0.0.0", "8.8.8.8", "::1", "localhost", "invalid"} {
		if err := Run(context.Background(), bind, 0, false, io.Discard); err == nil {
			t.Fatal("accepted binding", bind)
		}
	}
}

func TestPreviewServesAndResetsAContractSnapshot(t *testing.T) {
	q := &fakeQueue{root: t.TempDir()}
	if err := q.reset(); err != nil {
		t.Fatal(err)
	}
	golden, err := os.ReadFile("../../native/tests/fixtures/queue.json")
	if err != nil {
		t.Fatal(err)
	}
	post := func(body string) int {
		response := httptest.NewRecorder()
		q.ServeHTTP(response, httptest.NewRequest("POST", "/__fixture/state", strings.NewReader(body)))
		return response.Code
	}
	if code := post(`{"snapshot":` + string(golden) + `}`); code != 200 {
		t.Fatal(code)
	}
	served, err := q.run(context.Background(), []string{"status", "--json"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var expected map[string]any
	if err := json.Unmarshal(golden, &expected); err != nil {
		t.Fatal(err)
	}
	for _, raw := range expected["jobs"].([]any) {
		job, _ := object(raw)
		job["logPath"] = filepath.Join(q.root, fmt.Sprint(job["id"])+".log")
	}
	if !reflect.DeepEqual(served, expected) {
		t.Fatalf("served %v, want %v", served, expected)
	}
	for _, chosen := range []string{"/etc/passwd", "../../secret"} {
		if code := post(`{"snapshot":{"jobs":[{"id":7,"logPath":"` + chosen + `"}]}}`); code != 200 {
			t.Fatal(code)
		}
		if path := q.snapshot.Jobs[0].LogPath; path != filepath.Join(q.root, "7.log") {
			t.Fatalf("a fixture chose log path %q", path)
		}
	}
	for _, invalid := range []string{`{"snapshot":{"undeclared":true}}`, `{"scheduler":{"undeclared":true}}`, `{"resources":{"undeclared":true}}`} {
		if code := post(invalid); code != 400 {
			t.Fatalf("%s: %d", invalid, code)
		}
	}
	if err := q.reset(); err != nil || q.snapshot != nil {
		t.Fatal("reset kept the contract snapshot", err)
	}
}

func TestPreviewStateReplacesTheSchedulerRatherThanMerging(t *testing.T) {
	q := &fakeQueue{root: t.TempDir()}
	if err := q.reset(); err != nil {
		t.Fatal(err)
	}
	q.scheduler = &wire.Scheduler{Mode: "fixed", Reason: "must be removed"}
	response := httptest.NewRecorder()
	q.ServeHTTP(response, httptest.NewRequest("POST", "/__fixture/state", strings.NewReader(`{"scheduler":{"mode":"adaptive"}}`)))
	if response.Code != 200 || q.scheduler.Mode != "adaptive" || q.scheduler.Reason != "" {
		t.Fatal("fixture state retained replaced entries", response.Code, q.scheduler)
	}
}

func object(value any) (map[string]any, bool) {
	result, ok := value.(map[string]any)
	return result, ok
}

// members reads a JSON list of objects back as plain values.
func members(value any) ([]map[string]any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var result []map[string]any
	return result, json.Unmarshal(data, &result)
}

// The fixture queue pauses and resumes a running job as the daemon does, so a shell's browser test can press the buttons
// Go offers and see them swap.
func TestPreviewPausesAndResumesAJob(t *testing.T) {
	q := &fakeQueue{root: t.TempDir()}
	if err := q.reset(); err != nil {
		t.Fatal(err)
	}
	offered := func() (pause, resume bool) {
		status, err := q.run(context.Background(), []string{"status", "--json"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range status["jobs"].([]any) {
			if job, _ := object(raw); fmt.Sprint(job["id"]) == "101" {
				actions, _ := object(job["actions"])
				pauseAction, _ := object(actions["pause"])
				resumeAction, _ := object(actions["resume"])
				return pauseAction["visible"] == true, resumeAction["visible"] == true
			}
		}
		t.Fatal("the fixture has no job 101")
		return false, false
	}
	if pause, resume := offered(); !pause || resume {
		t.Fatalf("a running job offers pause %v and resume %v", pause, resume)
	}
	result, err := q.run(context.Background(), []string{"pause-job", "101", "--json"}, nil)
	if err != nil || result["message"] != "Job #101 paused." {
		t.Fatalf("pause: %v %v", result, err)
	}
	if pause, resume := offered(); pause || !resume {
		t.Fatalf("a paused job offers pause %v and resume %v", pause, resume)
	}
	if result, err = q.run(context.Background(), []string{"resume-job", "101", "--json"}, nil); err != nil || result["message"] != "Job #101 resumed." {
		t.Fatalf("resume: %v %v", result, err)
	}
	if pause, resume := offered(); !pause || resume {
		t.Fatalf("a resumed job offers pause %v and resume %v", pause, resume)
	}
}
