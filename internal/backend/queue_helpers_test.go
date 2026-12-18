package backend

import (
	"path/filepath"
	"testing"
)

// Portable fixtures shared by the queue tests that run on Windows too.

func testGate(t *testing.T) *Gate {
	t.Helper()
	root := t.TempDir()
	t.Setenv("AGENT_HEAVY_STATE", filepath.Join(root, "state"))
	t.Setenv("AGENT_HEAVY_CONFIG", filepath.Join(root, "config.yml"))
	t.Setenv("AGENT_HEAVY_LEGACY_SLOT", filepath.Join(root, "slot"))
	t.Setenv("AGENT_HEAVY_ACTIVE", "")
	g, err := NewGate()
	if err != nil {
		t.Fatal(err)
	}
	if err = g.Prepare(); err != nil {
		t.Fatal(err)
	}
	return g
}
func mustWrite(t *testing.T, path string, value Object) {
	t.Helper()
	if err := WritePrivate(path, value); err != nil {
		t.Fatal(err)
	}
}
func edgeQueueStore(t *testing.T) (*Gate, *queueStore) {
	t.Helper()
	g := testGate(t)
	s, err := openQueueStore(g.State, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return g, s
}
