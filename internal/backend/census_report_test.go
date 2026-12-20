package backend

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// stderrOf runs fn with the process's standard error captured.
func stderrOf(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = writer
	func() {
		defer func() { os.Stderr = old }()
		fn()
	}()
	_ = writer.Close()
	text, _ := io.ReadAll(reader)
	return string(text)
}

// A record that parsed badly is a rare race and gets its cause written; a listing that cannot be read at all is
// the same every time and is not repeated on every snapshot.
func TestOnlyABadRecordIsReportedWithItsCause(t *testing.T) {
	bad := fmt.Errorf("%w: pid 2 stat %q", census.ErrInvalid, "2 (y")
	if got := stderrOf(t, func() { reportRejectedListing(bad) }); !strings.Contains(got, `pid 2 stat "2 (y"`) {
		t.Fatalf("a bad record was not reported with its cause: %q", got)
	}
	if got := stderrOf(t, func() { reportRejectedListing(census.ErrTruncated) }); got == "" {
		t.Fatal("a truncated record was not reported")
	}
	for _, unreadable := range []error{census.ErrUnreadable, census.ErrIncomplete, census.ErrAmbiguous} {
		if got := stderrOf(t, func() { reportRejectedListing(unreadable) }); got != "" {
			t.Fatalf("%v was reported: %q", unreadable, got)
		}
	}
}
