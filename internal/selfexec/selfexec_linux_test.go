//go:build linux

package selfexec

import (
	"os"
	"strings"
	"testing"
)

const probeEnvironment = "SELFEXEC_TEST_REPORT"

func TestMain(m *testing.M) {
	if os.Getenv(probeEnvironment) == "1" {
		comm, _ := os.ReadFile("/proc/self/comm")
		exe, _ := os.Readlink("/proc/self/exe")
		os.Stdout.WriteString(strings.TrimSpace(string(comm)) + "\n" + os.Args[0] + "\n" + exe + "\n")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestChildKeepsArgvZeroAndNamesItself starts a child through Command and checks
// that it ran this image, kept argv[0] and renamed itself from "exe".
func TestChildKeepsArgvZeroAndNamesItself(t *testing.T) {
	cmd, err := Command()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Args[0] = "/opt/queue/agent-heavy-with-a-very-long-name"
	cmd.Env = []string{probeEnvironment + "=1"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 {
		t.Fatalf("unexpected report %q", out)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if lines[0] != "agent-heavy-wit" || lines[1] != cmd.Args[0] || lines[2] != self {
		t.Fatalf("comm %q argv0 %q exe %q", lines[0], lines[1], lines[2])
	}
}
