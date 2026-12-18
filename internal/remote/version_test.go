package remote

import (
	"io"
	"os"
	"strings"
	"testing"
)

// A launcher compares this with its own build before it starts `serve` (ADR 0014, decision 8).
func TestVersionBuildPrintsTheBuildLinkedIntoTheBinary(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = write
	code := Main([]string{"version", "--build"})
	os.Stdout = original
	write.Close()
	output, err := io.ReadAll(read)
	if err != nil || code != 0 {
		t.Fatalf("exit %d: %v", code, err)
	}
	// A test binary is untracked, so its build is 0.
	if strings.TrimSpace(string(output)) != "0" {
		t.Fatalf("printed %q", output)
	}
}
