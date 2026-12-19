package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureEnvironment(environment []string, key, value string, present bool) []string {
	result := []string{}
	for _, entry := range environment {
		if !strings.HasPrefix(entry, key+"=") {
			result = append(result, entry)
		}
	}
	if present {
		result = append(result, key+"="+value)
	}
	return result
}

func fixtureExecutable(t *testing.T, path, script string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if err := setTestMode(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestRealDaemonRejectsUnknownExecutionByteVersion(t *testing.T) {
	f := daemonAcceptance(t)
	value := token()
	path, _ := f.gate.PayloadPath(value)
	encoded := validBytePayload()
	encoded["version"] = 2
	mustWrite(t, path, Object{"token": value, "execution_bytes": encoded})
	if _, err := f.gate.QueueControl("submit", Object{"token": value}); err == nil {
		t.Fatal("daemon acknowledged an unsupported execution byte payload")
	}
	if ids := f.taskIDs(); len(ids) != 0 {
		t.Fatal("malformed payload created queue work", ids)
	}
}
