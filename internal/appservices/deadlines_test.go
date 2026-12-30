package appservices

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// The Windows app's limits for the phone-access commands are Go's deadlines added up, written down in C#. They cannot be read from there, so
// this reads the source: if either number moves without the other, the app would end the controller under the administrator prompt, or wait
// longer than Go ever does.
func TestTheWindowsAppsRemoteDeadlinesAreGos(t *testing.T) {
	source, err := os.ReadFile("../../windows/AgentQueue.Core/Cli/QueueCommand.cs")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`RemoteChangeSeconds = (\d+), RemoteCheckSeconds = (\d+);`).FindSubmatch(source)
	if found == nil {
		t.Fatal("QueueCommand.cs no longer declares RemoteChangeSeconds and RemoteCheckSeconds in one line")
	}
	change, _ := strconv.Atoi(string(found[1]))
	check, _ := strconv.Atoi(string(found[2]))
	if want := int(RemoteChangeTimeout.Seconds()); change != want {
		t.Errorf("the app waits %d s for enable, disable and configure; Go's worst case is %d s (internal/appservices/deadlines.go)", change, want)
	}
	if want := int(RemoteCheckTimeout.Seconds()); check != want {
		t.Errorf("the app waits %d s for status --check-firewall; Go's is %d s", check, want)
	}
}
