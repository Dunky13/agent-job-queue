package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pluginFixture(t *testing.T, g *Gate, name, manifest string, hooks map[string]string) string {
	t.Helper()
	directory := filepath.Join(pluginRoot(g), name)
	// Owner-only on Windows too, where the mode is ignored and a directory inherits its parent's access.
	if err := privateDirectory(pluginRoot(g)); err != nil {
		t.Fatal(err)
	}
	if err := privateDirectory(directory); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	for relative, body := range hooks {
		path := filepath.Join(directory, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func laneManifest(plugin string, lanes ...string) string {
	return fmt.Sprintf(`{"schemaVersion":1,"name":%q,"lanes":[%s]}`, plugin, strings.Join(lanes, ","))
}

func pluginByName(registry pluginRegistry, name string) queuePlugin {
	for _, plugin := range registry.plugins {
		if plugin.Name == name {
			return plugin
		}
	}
	return queuePlugin{}
}
