//go:build unix

package backend

import (
	"os"
	"testing"
)

func TestQueueOperationalQueryRetainsPrivateFileChecks(t *testing.T) {
	_, s := edgeQueueStore(t)
	if err := os.Chmod(s.path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.unfinishedJobs(); err == nil {
		t.Fatal("operational query read a public database")
	}
}
