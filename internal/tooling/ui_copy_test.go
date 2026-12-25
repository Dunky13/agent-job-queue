package tooling

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every Queue string in ui-copy.json is a literal in the Mac's source, so the file is the Mac's words and the other
// ports, which read it, cannot drift from them. `\(...)` interpolations in Swift stand for `{}` in the copy.
func TestQueueCopyIsTheMacsWords(t *testing.T) {
	raw, err := os.ReadFile("../../native/tests/fixtures/ui-copy.json")
	if err != nil {
		t.Fatal(err)
	}
	var copy struct {
		QueueRows json.RawMessage `json:"queueRows"`
	}
	if err := json.Unmarshal(raw, &copy); err != nil || len(copy.QueueRows) == 0 {
		t.Fatalf("ui-copy.json has no queueRows: %v", err)
	}
	var source strings.Builder
	err = filepath.WalkDir("../../native", func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".swift") || strings.Contains(path, "/tests/") {
			return err
		}
		data, readErr := os.ReadFile(path)
		source.Write(data)
		return readErr
	})
	if err != nil {
		t.Fatal(err)
	}
	interpolation := regexp.MustCompile(`\\\([^()]*(\([^()]*\))?[^()]*\)`)
	swift := interpolation.ReplaceAllString(source.String(), "{}")
	var strs []string
	var walk func(value any)
	walk = func(value any) {
		switch v := value.(type) {
		case string:
			strs = append(strs, v)
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	var tree any
	if err := json.Unmarshal(copy.QueueRows, &tree); err != nil {
		t.Fatal(err)
	}
	walk(tree)
	// Command names and the empty second halves of a section are not Mac copy.
	skip := map[string]bool{"": true, "next": true, "start": true, "cancel": true, "pause-job": true, "resume-job": true}
	for _, text := range strs {
		if skip[text] {
			continue
		}
		// A literal that opens with the text and ends there or at an escape ("[Showing the latest 64 KB]\n\n" is one).
		if !regexp.MustCompile(`"` + regexp.QuoteMeta(text) + `(["\\]|$)`).MatchString(swift) {
			t.Errorf("%q is in ui-copy.json but not as a literal in the Mac's source", text)
		}
	}
	if len(strs) < 40 {
		t.Errorf("only %d strings checked", len(strs))
	}
}
