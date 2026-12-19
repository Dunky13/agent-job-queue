//go:build unix

package backend

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Jobs far shorter than the sampler's interval still count as successful runs,
// so their prediction becomes confident.
func TestRealDaemonInstantJobsLeaveSuccessfulLearningRuns(t *testing.T) {
	f := daemonAcceptance(t)
	acceptanceProfile(f, "instant-acceptance")
	startAcceptanceController(t, f, "normal")
	command := []string{testShell, "-c", "exit 0"}
	for i := 0; i < 5; i++ {
		f.launch(command...).wait(t, 0)
	}
	identity, e := IdentifyWorkload(command, f.root, acceptanceEnvironment(f.environment))
	if e != nil {
		t.Fatal(e)
	}
	fixtureUntil(t, 20*time.Second, func() bool {
		store, e := NewProfileStore(f.gate.State, true)
		if e != nil {
			return false
		}
		defer store.Close()
		prediction, _, e := readProfile(store, identity, "acceptance-machine")
		return e == nil && prediction["source"] == "variant" && boolean(prediction["confident"]) && metric(prediction["samples"]) == 5
	})
}

// Two light scripts in one automatic workload group are confident, and a third
// script in the same group has never run. Their estimate may size its floor
// job, but it is no evidence about the third script, so the third never starts
// above the limit and its status confidence agrees with that.
func TestRealDaemonNeverRunScriptDoesNotBorrowConfidenceFromItsGroup(t *testing.T) {
	f := daemonAcceptance(t)
	if output, e := exec.Command("git", "init", "-q", f.root).CombinedOutput(); e != nil {
		t.Fatal(string(output), e)
	}
	body := `printf started > "$1.$$"; i=0; while [ ! -f "$2" ]; do i=$((i+1)); [ "$i" -lt 1200 ] || exit 99; sleep .05; done`
	command := func(name string) ([]string, string, string) {
		if e := os.WriteFile(filepath.Join(f.root, name+".sh"), []byte(body+"\n"), 0600); e != nil {
			t.Fatal(e)
		}
		prefix, release := filepath.Join(f.root, name+".started"), filepath.Join(f.root, name+".release")
		return []string{testShell, name + ".sh", prefix, release}, prefix, release
	}
	first, firstPrefix, firstRelease := command("first")
	second, secondPrefix, secondRelease := command("second")
	third, thirdPrefix, thirdRelease := command("third")
	environment := acceptanceEnvironment(f.environment)
	delete(environment, "AGENT_HEAVY_PROFILE")
	f.environment = envList(environment)
	store, e := NewProfileStore(f.gate.State, false)
	if e != nil {
		t.Fatal(e)
	}
	for index, light := range [][]string{first, second} {
		identity, e := IdentifyWorkload(light, f.root, environment)
		if e != nil {
			t.Fatal(e)
		}
		for sample := 0; sample < 5; sample++ {
			if e = store.Record(fmt.Sprintf("light-%d-%d", index, sample), identity, "acceptance-machine", Object{"memoryBytes": 64 * 1024 * 1024, "cpuSeconds": .1, "cpuCores": .1, "durationSeconds": 1}, true, profileZero()); e != nil {
				t.Fatal(e)
			}
		}
	}
	store.Close()
	startAcceptanceController(t, f, "normal")
	acceptanceSetLimit(t, f, 2)
	acceptanceAdaptive(t, f)
	clients := []*queueClient{f.launch(first...)}
	acceptanceWaitStartedCount(t, firstPrefix, 1)
	clients = append(clients, f.launch(second...))
	acceptanceWaitStartedCount(t, secondPrefix, 1)
	for i := 0; i < 3; i++ {
		clients = append(clients, f.launch(third...))
	}
	f.waitJobs(5)
	head := f.latestTask() - 2
	acceptanceWaitReason(t, f, head, "unfamiliar job is next")
	task, e := f.gate.Task(head)
	if e != nil {
		t.Fatal(e)
	}
	state, e := SchedulingView(f.gate)
	if e != nil {
		t.Fatal(e)
	}
	prediction := obj(obj(obj(state["jobs"])[CommandToken(task)])["prediction"])
	if prediction["source"] != "family" || boolean(prediction["confident"]) || prediction["confidence"] != "low" {
		t.Fatalf("a never-run script borrowed confidence from its group: %v", prediction)
	}
	if started := acceptanceStarted(thirdPrefix); started != 0 {
		t.Fatalf("%d never-run scripts started above limit 2", started)
	}
	// The next floor slot goes to the third script, and the rest still wait.
	acceptanceRelease(t, firstRelease)
	acceptanceWaitStartedCount(t, thirdPrefix, 1)
	acceptanceWaitReason(t, f, head+1, "unfamiliar job is next")
	if started := acceptanceStarted(thirdPrefix); started != 1 {
		t.Fatalf("%d never-run scripts ran beside one floor slot", started)
	}
	acceptanceRelease(t, secondRelease)
	acceptanceRelease(t, thirdRelease)
	for _, client := range clients {
		client.wait(t, 0)
	}
}
