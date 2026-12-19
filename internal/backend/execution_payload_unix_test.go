//go:build unix

package backend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJobPayloadRetainsPrivateOwnershipChecks(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "payload.json")
	content := Object{"argv": []string{testShell}, "cwd": directory, "env": Object{}}
	if err := WriteJobPayload(path, content); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(directory, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJobPayload(link); err == nil {
		t.Fatal("read execution bytes through symlink")
	}
	if err := WriteJobPayload(link, content); err == nil {
		t.Fatal("replaced execution payload symlink")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJobPayload(path); err == nil {
		t.Fatal("read public execution bytes")
	}
	if err := WriteJobPayload(path, content); err == nil {
		t.Fatal("replaced unsafe execution payload")
	}
}
func TestJobPayloadSchedulingAndDescriptionConsumers(t *testing.T) {
	g := testGate(t)
	value := token()
	path, _ := g.PayloadPath(value)
	argv := []string{testShell, "-c", "exit 0", "arg-\xff"}
	environment := map[string]string{"VALUE": "env-\xfe"}
	if err := WriteJobPayload(path, Object{"token": value, "task_id": 0, "argv": argv, "cwd": g.State, "env": environment, "label": "Validation batch", "explicit_label": false}); err != nil {
		t.Fatal(err)
	}
	expected := identityForTest(t, argv, g.State, environment)
	identity, err := EnsureSchedulingIdentity(g, value, 0)
	if err != nil || !jsonEqual(identity, expected) {
		t.Fatalf("scheduler did not recover the same raw-byte identity: got=%v expected=%v err=%v", identity, expected, err)
	}
	description, err := DescribeTask(g, Object{"token": value, "path": g.State, "label": "Validation batch"}, "queued")
	if err != nil || description["title"] != "Validation batch" || description["executable"] != "sh" {
		t.Fatalf("metadata fallback did not decode private byte payload: %v %v", description, err)
	}
}
