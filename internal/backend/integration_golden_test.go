package backend

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The registry's wording walks up from its file to a root. A root is its own parent on every platform, and the walk must
// stop there: on Windows the old test for "/" never matched, so a path with no link in it looped forever.
func TestIntegrationRegistryReadErrorEndsAtTheRoot(t *testing.T) {
	err := integrationRegistryReadError(syscall.ENOTDIR)
	if err == nil || !strings.HasPrefix(err.Error(), "runners.json cannot be read") {
		t.Fatalf("error = %v", err)
	}
}

// integrationGolden writes or checks one status a native shell reads strictly. The paths in it are those of a fixed
// account, never the machine's: the temporary home the scenario used is replaced before the comparison, in the form
// JSON writes it, so a Windows path with its doubled backslashes is replaced as well.
func integrationGolden(t *testing.T, name, home, fixedHome, regenerate string) {
	t.Helper()
	body, err := json.Marshal(IntegrationSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	encoded := func(path string) []byte {
		quoted, err := json.Marshal(path)
		if err != nil {
			t.Fatal(err)
		}
		return quoted[1 : len(quoted)-1]
	}
	body = bytes.ReplaceAll(body, encoded(home), encoded(fixedHome))
	var indented bytes.Buffer
	if err := json.Indent(&indented, body, "", "  "); err != nil {
		t.Fatal(err)
	}
	indented.WriteByte('\n')
	path := filepath.Join("../../native/tests/fixtures", name)
	if *updateStatusContract {
		if err := os.WriteFile(path, indented.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, indented.Bytes()) {
		t.Errorf("%s is stale (%v). %s: go test -p 2 ./internal/backend -run '^%s$' -update%s", path, err, regenerate, t.Name(), firstDifference(got, indented.Bytes()))
	}
}
