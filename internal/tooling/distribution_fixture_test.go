package tooling

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sourceSHA = "1111111111111111111111111111111111111111"

type distributionFixture struct {
	root, script string
	env          []string
}

func newDistributionFixture(t *testing.T) distributionFixture {
	t.Helper()
	for _, tool := range []string{"jq", "unzip", "shasum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("distribution fixture requires %s", tool)
		}
	}
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatal(err)
	}
	f := distributionFixture{root: root}
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		if strings.HasPrefix(name, "GITHUB_") || name == "FIXTURE_ROOT" || name == "PATH" {
			continue
		}
		f.env = append(f.env, value)
	}
	f.env = append(f.env, "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=push", "GITHUB_REF=refs/heads/main",
		"GITHUB_SHA="+sourceSHA, "GITHUB_REPOSITORY=owner/project", "GITHUB_RUN_ID=123", "GITHUB_RUN_NUMBER=45",
		"GITHUB_RUN_ATTEMPT=11", "GITHUB_OUTPUT="+filepath.Join(root, "output"), "FIXTURE_ROOT="+root)
	return f
}

func (f distributionFixture) writeJSON(t *testing.T, name string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f distributionFixture) inventory(t *testing.T, artifacts ...map[string]any) {
	t.Helper()
	if artifacts == nil {
		artifacts = []map[string]any{}
	}
	f.writeJSON(t, "page-1.json", map[string]any{"total_count": len(artifacts), "artifacts": artifacts})
}

type zipEntry struct {
	name string
	data []byte
	mode os.FileMode
}

func testZIP(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		header.SetMode(entry.mode)
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func (f distributionFixture) run(t *testing.T, extra []string, args ...string) (string, error) {
	t.Helper()
	command := exec.Command("/bin/bash", append([]string{f.script}, args...)...)
	command.Dir = f.root
	command.Env = append(append([]string{}, f.env...), extra...)
	output, err := command.CombinedOutput()
	return string(output), err
}
