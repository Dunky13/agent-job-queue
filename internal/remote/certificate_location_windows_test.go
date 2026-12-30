//go:build windows

package remote

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dunky13/agent-job-queue/internal/winsec"
)

// The whole path, from Local AppData: what Go's Windows install does outside test mode.
func TestTheAppsCertificatePathIsGos(t *testing.T) {
	for _, name := range []string{"AGENT_REMOTE_TEST_MODE", "AGENT_QUEUE_INSTALL_TEST_MODE", "AGENT_REMOTE_STATE", "AGENT_REMOTE_CONFIG"} {
		t.Setenv(name, "")
	}
	p, err := newPaths()
	if err != nil {
		t.Fatal(err)
	}
	local, err := winsec.LocalAppData()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(append([]string{local}, csharpCertificateSegments(t)...)...)
	if !strings.EqualFold(filepath.Clean(p.certificate), want) {
		t.Errorf("the app looks for %s, Go makes the certificate at %s", want, p.certificate)
	}
}
