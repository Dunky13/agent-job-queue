//go:build unix

package backend

import (
	"io"
	"os"
	"testing"
)

// A trailing --json makes an action print only its message, and a refusal still fails as before.
func TestActionJSONPrintsOnlyTheMessage(t *testing.T) {
	g, _ := schedulerFixtureGate(t)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = write
	code, runErr := dispatch(g, []string{"scheduling", "fixed", "--json"})
	os.Stdout = stdout
	write.Close()
	output, _ := io.ReadAll(read)
	if code != 0 || runErr != nil || string(output) != `{"message":"Scheduling changed to Fixed."}`+"\n" {
		t.Fatalf("%d %v %q", code, runErr, output)
	}
	if _, runErr = dispatch(g, []string{"scheduling", "bogus", "--json"}); runErr == nil {
		t.Fatal("an invalid mode was accepted")
	}
}
