package remote

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Windows app shows one file in Explorer: the certificate at the place its own code works out (CertificatePath.Expected). It cannot ask Go,
// so this reads that code and compares it with where Go makes the certificate. If either moves, this fails, and Show in Explorer does not
// quietly refuse.
func csharpCertificateSegments(t *testing.T) []string {
	t.Helper()
	source, err := os.ReadFile("../../windows/AgentQueue.Core/Shell/CertificatePath.cs")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`Path\.Combine\(localAppData((?:, "[^"]+")+)\)`).FindSubmatch(source)
	if found == nil {
		t.Fatal(`CertificatePath.Expected no longer builds the path as Path.Combine(localAppData, "...", ...)`)
	}
	var segments []string
	for _, match := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(string(found[1]), -1) {
		segments = append(segments, match[1])
	}
	return segments
}

// Below the state directory, on every platform: where Go makes the certificate.
func TestTheAppsCertificateLayoutBelowTheStateIsGos(t *testing.T) {
	c := fixtureController(t)
	below, err := filepath.Rel(c.p.state, c.p.certificate)
	if err != nil {
		t.Fatal(err)
	}
	segments := csharpCertificateSegments(t)
	if len(segments) < 6 || segments[len(segments)-1] != "root.crt" {
		t.Fatalf("the app's path is %v", segments)
	}
	if got := strings.Join(segments[3:], "/"); got != filepath.ToSlash(below) {
		t.Errorf("the app looks for %s below the state directory, Go makes it at %s", got, filepath.ToSlash(below))
	}
}
