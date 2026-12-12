package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestGatewayRepeatedAuthenticationUsesBoundedCache(t *testing.T) {
	settings := testSettings()
	// Caddy's public anti-timing fixture hash and its password retain the
	// production bcrypt cost14 without spending another hash generation.
	settings.PasswordHash = antitimingHash
	g, err := newGateway(&settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	counter := &countingCompare{delegate: g.auth.compare}
	g.auth.compare = counter.compare
	for _, password := range []string{"antitiming", "antitiming", "wrong-fixture", "wrong-fixture"} {
		request := httptest.NewRequest("GET", "https://queue.local/", nil)
		request.SetBasicAuth(username, password)
		if accepted := g.auth.authenticate(httptest.NewRecorder(), request) == nil; accepted != (password == "antitiming") {
			t.Fatal("real bcrypt authentication changed", password, accepted)
		}
	}
	if counter.calls.Load() != 2 {
		t.Fatal("repeated authenticated dashboard polls recomputed bcrypt", counter.calls.Load())
	}
	g.auth.compare = func(_, _ []byte) (bool, error) { return false, nil }
	for i := range authCacheLimit + 10 {
		_, _ = g.auth.verify(fmt.Sprintf("bounded-%d", i))
	}
	if len(g.auth.cache) > authCacheLimit {
		t.Fatal("credential cache exceeded its bound", len(g.auth.cache))
	}
}

func TestGatewayConstructionIsPureAndValidatesSettings(t *testing.T) {
	c := fixtureController(t)
	settings := testSettings()
	settings.Hosts = []string{"127.0.0.1", "Queue.Local"}
	if _, err := newGateway(&settings, nil); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{c.p.certificate, filepath.Join(c.p.state, "gateway.log"), c.p.socket, c.p.gatewayConfig} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("gateway construction provisioned service state", path, err)
		}
	}
	for name, mutate := range map[string]func(*Settings){
		"no hosts":   func(s *Settings) { s.Hosts = nil },
		"bad host":   func(s *Settings) { s.Hosts = []string{"queue.local:1"} },
		"low port":   func(s *Settings) { s.Port = 443 },
		"user":       func(s *Settings) { s.Username = "root" },
		"cost":       func(s *Settings) { s.PasswordHash = "$2a$10$" + settings.PasswordHash[7:] },
		"admission":  func(s *Settings) { s.AuthAdmission = &AuthAdmissionSettings{} },
		"plain hash": func(s *Settings) { s.PasswordHash = "fixture" },
	} {
		bad := settings
		mutate(&bad)
		if _, err := newGateway(&bad, nil); err == nil {
			t.Fatal("invalid gateway settings accepted", name)
		}
	}
}

func TestRemoteConfigureDoesNotProvisionPKI(t *testing.T) {
	c := fixtureController(t)
	value, err := decodeObject([]byte(`{"password":"fixture","port":8743}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.configure(value); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{c.p.certificate, c.p.socket, c.p.gatewayConfig, filepath.Join(c.p.state, "gateway.log")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("configure provisioned gateway state", path, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(c.p.state, "caddy"))
	if err != nil || len(entries) != 0 {
		t.Fatal("configure generated certificate material", err)
	}
}

func makeCAAssets(t *testing.T, p remotePaths) map[string][]byte {
	t.Helper()
	rootPublic, rootPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	interPublic, interPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Private fixture root"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	intermediate := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Private fixture intermediate"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(12 * time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, rootPublic, rootPrivate)
	if err != nil {
		t.Fatal(err)
	}
	interDER, err := x509.CreateCertificate(rand.Reader, intermediate, root, interPublic, rootPrivate)
	if err != nil {
		t.Fatal(err)
	}
	rootKey, err := x509.MarshalPKCS8PrivateKey(rootPrivate)
	if err != nil {
		t.Fatal(err)
	}
	interKey, err := x509.MarshalPKCS8PrivateKey(interPrivate)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"root.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), "root.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rootKey}), "intermediate.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: interDER}), "intermediate.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: interKey})}
	directory := filepath.Dir(p.certificate)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(directory, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestGatewayRefusesIncompleteOrUnsafeCAWithoutReplacingTrust(t *testing.T) {
	for _, scenario := range []string{"missing-root-cert", "missing-root-key", "missing-root-pair", "mismatched-root-key", "public-key", "writable-cert", "symlink-cert", "hardlinked-key", "writable-directory"} {
		t.Run(scenario, func(t *testing.T) {
			c := fixtureController(t)
			files := makeCAAssets(t, c.p)
			directory := filepath.Dir(c.p.certificate)
			switch scenario {
			case "missing-root-cert":
				_ = os.Remove(filepath.Join(directory, "root.crt"))
				delete(files, "root.crt")
			case "missing-root-key":
				_ = os.Remove(filepath.Join(directory, "root.key"))
				delete(files, "root.key")
			case "missing-root-pair":
				for _, name := range []string{"root.crt", "root.key"} {
					_ = os.Remove(filepath.Join(directory, name))
					delete(files, name)
				}
			case "mismatched-root-key":
				files["root.key"] = files["intermediate.key"]
				_ = os.WriteFile(filepath.Join(directory, "root.key"), files["root.key"], 0600)
			case "public-key":
				_ = os.Chmod(filepath.Join(directory, "root.key"), 0644)
			case "writable-cert":
				_ = os.Chmod(filepath.Join(directory, "root.crt"), 0622)
			case "symlink-cert":
				target := filepath.Join(c.p.state, "fixture-root.crt")
				_ = os.Rename(filepath.Join(directory, "root.crt"), target)
				_ = os.Symlink(target, filepath.Join(directory, "root.crt"))
			case "hardlinked-key":
				_ = os.Link(filepath.Join(directory, "root.key"), filepath.Join(c.p.state, "fixture-hardlink"))
			case "writable-directory":
				_ = os.Chmod(directory, 0777)
				t.Cleanup(func() { _ = os.Chmod(directory, 0700) })
			}
			if _, err := loadAuthority(c.p, nil); err == nil {
				t.Fatal("accepted unsafe/incomplete CA", scenario)
			}
			entries, err := os.ReadDir(directory)
			if err != nil || len(entries) != len(files) {
				t.Fatal("CA guard changed stored assets", err)
			}
			for name, want := range files {
				body, err := os.ReadFile(filepath.Join(directory, name))
				if err != nil || !bytes.Equal(body, want) {
					t.Fatal("CA guard replaced existing trust material", name, err)
				}
			}
			for _, path := range []string{c.p.socket, filepath.Join(c.p.state, "gateway.log")} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("CA guard opened service state", path)
				}
			}
		})
	}
}

func TestGatewayAcceptsFreshOrMatchingExistingCAWithoutGeneratingFiles(t *testing.T) {
	c := fixtureController(t)
	if _, err := loadAuthority(c.p, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(c.p.certificate)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty CA guard generated material")
	}
	files := makeCAAssets(t, c.p)
	if _, err := loadAuthority(c.p, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"intermediate.crt", "intermediate.key"} {
		_ = os.Remove(filepath.Join(filepath.Dir(c.p.certificate), name))
	}
	if _, err := loadAuthority(c.p, nil); err != nil {
		t.Fatal("complete root pair cannot renew its intermediate", err)
	}
	body, _ := os.ReadFile(c.p.certificate)
	if !bytes.Equal(body, files["root.crt"]) {
		t.Fatal("existing trust root changed")
	}
}

func TestGatewayLogRefusesUnsafeExistingTargets(t *testing.T) {
	for _, scenario := range []string{"symlink", "hardlink", "public", "directory"} {
		t.Run(scenario, func(t *testing.T) {
			c := fixtureController(t)
			path := filepath.Join(c.p.state, "gateway.log")
			target := filepath.Join(c.p.state, "private-target")
			_ = os.WriteFile(target, []byte("private fixture"), 0600)
			switch scenario {
			case "symlink":
				_ = os.Symlink(target, path)
			case "hardlink":
				_ = os.Link(target, path)
			case "public":
				_ = os.WriteFile(path, nil, 0644)
				_ = os.Chmod(path, 0644)
			case "directory":
				_ = os.Mkdir(path, 0700)
			}
			if _, err := openGatewayLog(c.p); err == nil {
				t.Fatal("accepted unsafe gateway log")
			}
			body, _ := os.ReadFile(target)
			if string(body) != "private fixture" {
				t.Fatal("gateway log modified another private file")
			}
		})
	}
	c := fixtureController(t)
	l, err := openGatewayLog(c.p)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	info, err := os.Stat(filepath.Join(c.p.state, "gateway.log"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("gateway log creation is not private", err)
	}
}

func TestRemoteHelpIsAvailableWithoutSettingsOrDependencies(t *testing.T) {
	t.Setenv("PATH", "")
	t.Setenv("AGENT_REMOTE_TEST_MODE", "1")
	t.Setenv("AGENT_REMOTE_STATE", "invalid-relative-fixture-path")
	for _, flag := range []string{"--help", "-h"} {
		for _, action := range []string{"", "status", "configure", "enable", "disable", "serve"} {
			args := []string{flag}
			if action != "" {
				args = []string{action, flag}
			}
			if code := Main(args); code != 0 {
				t.Fatalf("help needs valid state or dependencies: %v: %d", args, code)
			}
		}
	}
}

func TestGatewayCannotStartThroughUnmanagedEntryPoints(t *testing.T) {
	c := fixtureController(t)
	settings := testSettings()
	settings.Enabled = true
	if err := writePrivate(c.p.config, settings); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_REMOTE_TEST_HELPER", "1")
	for _, args := range [][]string{{"api"}, {"child", "caddy", strings.Repeat("a", 32)}} {
		command, err := selfArguments(args...)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(command[0], command[1:]...)
		cmd.Env = os.Environ()
		body, err := cmd.CombinedOutput()
		if err == nil || !bytes.Contains(body, []byte(`"error"`)) {
			t.Fatal("unmanaged gateway entrypoint accepted", args, err)
		}
	}
	if err := c.apiProcess(strings.Repeat("a", 32)); err == nil {
		t.Fatal("unregistered API started gateway")
	}
	for _, path := range []string{c.p.socket, c.p.certificate, filepath.Join(c.p.state, "gateway.log")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unmanaged entrypoint opened service state", path)
		}
	}
}

func TestRemoteMigrateUsesLatestEnabledChoiceAndRetainsCredentials(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(strings.ToLower(map[bool]string{true: "enabled", false: "disabled"}[enabled]), func(t *testing.T) {
			c := fixtureController(t)
			settings := testSettings()
			settings.Enabled = enabled
			if err := writePrivate(c.p.config, settings); err != nil {
				t.Fatal(err)
			}
			var actions []string
			c.serviceFn = func(action string) error { actions = append(actions, action); return nil }
			if err := c.migrate(); err != nil {
				t.Fatal(err)
			}
			after, err := loadSettings(c.p)
			if err != nil || after.Enabled != enabled || after.PasswordHash != settings.PasswordHash || after.SecretKey != settings.SecretKey {
				t.Fatal("migration changed current choice or credentials", err)
			}
			if slices.Contains(actions, "start") != enabled {
				t.Fatal("migration applied stale enabled choice", actions)
			}
		})
	}
}

func TestRemoteFixtureChildrenUseSystemOnlyToolPath(t *testing.T) {
	var childPath, productionPath string
	for _, entry := range controlEnvironment(true) {
		if strings.HasPrefix(entry, "PATH=") {
			childPath = strings.TrimPrefix(entry, "PATH=")
		}
	}
	for _, entry := range controlEnvironment(false) {
		if strings.HasPrefix(entry, "PATH=") {
			productionPath = strings.TrimPrefix(entry, "PATH=")
		}
	}
	if childPath != fixtureToolPath || strings.Contains(childPath, "homebrew") || strings.Contains(childPath, "/usr/local") {
		t.Fatal("fixture service children can discover the installed Homebrew gateway")
	}
	if productionPath != toolPath {
		t.Fatal("fixture isolation changed production tool discovery")
	}
}

func TestRemoteMigrateReadsChoiceAfterAcquiringControlLock(t *testing.T) {
	c := fixtureController(t)
	settings := testSettings()
	settings.Enabled = true
	if err := writePrivate(c.p.config, settings); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_REMOTE_TEST_HELPER", "1")
	unlock, err := c.lock("control.lock", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	t.Setenv("AGENT_REMOTE_TEST_CONTROL_ATTEMPT", "1")
	arguments, _ := selfArguments("migrate")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, arguments[0], arguments[1:]...)
	cmd.Env = os.Environ()
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	attempted := false
	for time.Now().Before(deadline) {
		var marker struct {
			PID int `json:"pid"`
		}
		if readPrivate(filepath.Join(c.p.state, "control-attempt.json"), &marker) == nil && marker.PID == cmd.Process.Pid {
			attempted = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !attempted {
		t.Fatal("migration did not reach the held control lock")
	}
	settings.Enabled = false
	if err := writePrivate(c.p.config, settings); err != nil {
		t.Fatal(err)
	}
	unlock()
	unlock = nil
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, output.String())
	}
	var status struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(output.Bytes(), &status); err != nil || status.Enabled {
		t.Fatal("migration reenabled access after concurrent disable", err)
	}
	if _, err := os.Stat(c.p.plist); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("disabled migration published a launch agent")
	}
}

func TestRemoteGatewayStartupFailureNeverPublishesReady(t *testing.T) {
	for _, scenario := range []string{"partial-ca", "occupied-port"} {
		t.Run(scenario, func(t *testing.T) {
			c := fixtureController(t)
			t.Setenv("AGENT_REMOTE_TEST_HELPER", "1")
			t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
			settings := testSettings()
			settings.Hosts = []string{"127.0.0.1"}
			settings.Enabled = true
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			settings.Port = listener.Addr().(*net.TCPAddr).Port
			var preserved map[string][]byte
			if scenario == "partial-ca" {
				listener.Close()
				preserved = makeCAAssets(t, c.p)
				if err := os.Remove(c.p.certificate); err != nil {
					t.Fatal(err)
				}
				delete(preserved, "root.crt")
			}
			if err := writePrivate(c.p.config, settings); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.disable() })
			arguments, _ := selfArguments("serve")
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, arguments[0], arguments[1:]...)
			command.Env = os.Environ()
			output, err := command.CombinedOutput()
			if err == nil || !bytes.Contains(output, []byte(`"error"`)) {
				t.Fatal("failed embedded gateway reported success", err)
			}
			if ctx.Err() != nil {
				t.Fatal("failed embedded gateway did not terminate within its deadline")
			}
			status, err := c.status()
			if err != nil || status["running"] != false || status["error"] == nil {
				t.Fatal("failed gateway published Ready or hid failure", status, err)
			}
			if _, err := os.Lstat(c.p.socket); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failed gateway retained private listener", err)
			}
			for name, want := range preserved {
				got, err := os.ReadFile(filepath.Join(filepath.Dir(c.p.certificate), name))
				if err != nil || !bytes.Equal(got, want) {
					t.Fatal("startup replaced partial CA material", name, err)
				}
			}
			if scenario == "partial-ca" {
				if _, err := os.Stat(c.p.certificate); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("startup regenerated missing trust root")
				}
			}
		})
	}
}
