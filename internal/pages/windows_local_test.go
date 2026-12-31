package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTheAcceptanceHelperListensOnTheLoopbackOnly(t *testing.T) {
	for _, bad := range []string{"0.0.0.0:8443", "192.168.1.5:8443", "example.com:8443", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:99999", ":8443"} {
		if _, err := localAddress(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, good := range []string{"127.0.0.1:8443", "localhost:8443"} {
		if got, err := localAddress(good); err != nil || got != "localhost:8443" {
			t.Errorf("%q: %q, %v", good, got, err)
		}
	}
}

func TestTheAcceptanceHelperServesAFeedTheAppsKeyAccepts(t *testing.T) {
	directory := t.TempDir()
	var printed bytes.Buffer
	if err := localKeys(directory, &printed); err != nil {
		t.Fatal(err)
	}
	public, err := base64.StdEncoding.DecodeString(strings.TrimSpace(printed.String()))
	if err != nil || len(public) != ed25519.PublicKeySize {
		t.Fatal("the helper must print the one-line public key", printed.String())
	}
	installer := filepath.Join(t.TempDir(), "Agent-Queue-Setup-0.1.0-x64.exe")
	if err := os.WriteFile(installer, []byte("installer of build 12"), 0o600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	go func() { _ = localServe(directory, installer, "0.1.0", 12, "127.0.0.1:"+strconv.Itoa(port), io.Discard) }()
	crt, err := os.ReadFile(filepath.Join(directory, "tls.crt"))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(crt)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 5 * time.Second}
	base := "https://localhost:" + strconv.Itoa(port)
	var feed []byte
	for attempt := 0; attempt < 50; attempt++ {
		response, err := client.Get(base + "/" + windowsAppcastName)
		if err == nil {
			feed, _ = io.ReadAll(response.Body)
			response.Body.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(feed) == 0 {
		t.Fatal("the helper did not serve the feed")
	}
	get := func(path string) []byte {
		response, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		return body
	}
	detached := get("/" + windowsSignatureName)
	served := get("/releases/download/build-12-0000000/Agent-Queue-Setup-0.1.0-x64.exe")
	release := windowsRelease{Version: "0.1.0", Build: 12, Tag: "build-12-0000000", Installer: "Agent-Queue-Setup-0.1.0-x64.exe", Base: base + "/releases"}
	if err := verifyWindowsFeed(ed25519.PublicKey(public), feed, string(detached), served, release); err != nil {
		t.Fatal(err)
	}
	// A feed of another key, or served for another build, does not verify with this key.
	other, _ := windowsTestKeys(t)
	if err := verifyWindowsFeed(other, feed, string(detached), served, release); err == nil {
		t.Fatal("another key verified the feed")
	}
}
