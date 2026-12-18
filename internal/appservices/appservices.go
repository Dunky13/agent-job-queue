// Package appservices describes the installed, bundle-owned service boundary.
// It never registers services or changes files.
package appservices

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"howett.net/plist"

	"github.com/Dunky13/agent-job-queue/internal/paths"
)

type Installation struct {
	SchemaVersion     int    `json:"schemaVersion"`
	App               string `json:"app"`
	ServiceManagement bool   `json:"serviceManagement"`
}

type Status struct {
	SchemaVersion int    `json:"schemaVersion"`
	Service       string `json:"service"`
	Status        string `json:"status"`
}

// ReadFile performs a bounded no-follow read. Bundle files may be root-owned;
// private metadata must belong to the current user, including its ancestors.
func ReadFile(boundary, filename string, limit int64, bundle bool) ([]byte, error) {
	return readFile(boundary, filename, limit, bundle, false)
}

// decode rejects duplicate keys as well as unknown fields and trailing values.
func decode(raw []byte, value any) error {
	if len(raw) > 16384 {
		return errors.New("service JSON exceeds size limit")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return errors.New("invalid service JSON object")
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return errors.New("duplicate service JSON field")
		}
		seen[name] = true
		var field json.RawMessage
		if err := d.Decode(&field); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing service JSON")
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(value)
}

func validAppPath(home, app string) bool {
	return filepath.IsAbs(app) && filepath.Clean(app) == app && strings.HasSuffix(filepath.Base(app), ".app") && (filepath.Dir(app) == "/Applications" || filepath.Dir(app) == filepath.Join(home, "Applications"))
}

// Load returns nil only when installation.json is absent. Malformed or unsafe
// metadata never falls back to the legacy service layout.
func Load(home string) (*Installation, error) {
	root, err := paths.DataFor(home)
	if err != nil {
		return nil, err
	}
	boundary := home
	if !strings.HasPrefix(root, home+"/") {
		// An XDG data directory outside home is its own trust boundary.
		boundary = filepath.Dir(root)
	}
	raw, err := ReadFile(boundary, filepath.Join(root, "installation.json"), 16384, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var value Installation
	if err := decode(raw, &value); err != nil {
		return nil, err
	}
	if value.SchemaVersion != 1 || !value.ServiceManagement || !validAppPath(home, value.App) {
		return nil, errors.New("invalid managed installation metadata")
	}
	return &value, nil
}

// BundleForExecutable accepts only the exact canonical helper spellings.
func BundleForExecutable(executable string) (string, bool) {
	if !filepath.IsAbs(executable) || filepath.Clean(executable) != executable || !slices.Contains([]string{"agent-heavy", "agent-remote"}, filepath.Base(executable)) {
		return "", false
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	return app, strings.HasSuffix(filepath.Base(app), ".app") && executable == filepath.Join(app, "Contents/MacOS", filepath.Base(executable))
}

// ValidateApp allows immutable reads of a Finder-installed root-owned bundle.
// Cryptographic verification is performed by the installer before publication
// and by the owning native executable before lifecycle operations.
func ValidateApp(home, app string) error {
	if !validAppPath(home, app) {
		return errors.New("managed app must be in Applications")
	}
	return ValidateBundle(app)
}

// ValidateBundle also supports an installer staging bundle outside Applications.
func ValidateBundle(app string) error {
	raw, err := ReadFile(app, filepath.Join(app, "Contents/Info.plist"), 16384, true)
	if err != nil {
		return err
	}
	var info map[string]any
	if _, err := plist.Unmarshal(raw, &info); err != nil {
		return err
	}
	if info["CFBundleIdentifier"] != "io.went.agent-queue" || info["AgentQueueServiceManagement"] != true {
		return errors.New("missing managed app packaging marker")
	}
	for _, name := range []string{"AgentQueue", "agent-heavy", "agent-remote"} {
		filename := filepath.Join(app, "Contents/MacOS", name)
		if _, err := readFile(app, filename, 128*1024*1024, true, true); err != nil {
			return err
		}
	}
	if _, err := ReadFile(app, filepath.Join(app, "Contents/Resources/payload/source/build-info.json"), 16384, true); err != nil {
		return err
	}
	for service, helper := range map[string]string{"heavy": "agent-heavy", "resources": "agent-heavy", "remote": "agent-remote"} {
		raw, err := ReadFile(app, filepath.Join(app, "Contents/Library/LaunchAgents/io.went.agent-"+service+".plist"), 16384, true)
		if err != nil {
			return err
		}
		var value map[string]any
		if _, err := plist.Unmarshal(raw, &value); err != nil {
			return err
		}
		if value["Label"] != "io.went.agent-"+service || value["BundleProgram"] != "Contents/MacOS/"+helper {
			return errors.New("invalid managed service definition")
		}
		if _, exists := value["Program"]; exists {
			return errors.New("managed service overrides BundleProgram")
		}
		command := map[string]string{"heavy": "daemon", "resources": "scheduler", "remote": "serve"}[service]
		args, ok := value["ProgramArguments"].([]any)
		if !ok || len(args) != 2 || args[1] != command || args[0] != helper && args[0] != "Contents/MacOS/"+helper {
			return errors.New("managed service has unexpected helper arguments")
		}
	}
	// The support payload must never carry a second executable installation.
	if _, err := os.Lstat(filepath.Join(app, "Contents/Resources/payload/source/bin")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("managed app embeds private backend binaries")
	}
	return nil
}

func Arguments(app, action, service string) ([]string, error) {
	if !filepath.IsAbs(app) || filepath.Clean(app) != app || !strings.HasSuffix(filepath.Base(app), ".app") || !slices.Contains([]string{"status", "register", "unregister"}, action) || !slices.Contains([]string{"queue", "resources", "remote", "login"}, service) {
		return nil, errors.New("invalid service management command")
	}
	return []string{filepath.Join(app, "Contents/MacOS/AgentQueue"), "--service-management", action, service}, nil
}

func DecodeStatus(raw []byte, expectedService string) (Status, error) {
	var value Status
	if err := decode(raw, &value); err != nil {
		return Status{}, err
	}
	if !slices.Contains([]string{"queue", "resources", "remote", "login"}, expectedService) || value.SchemaVersion != 1 || value.Service != expectedService || !slices.Contains([]string{"notRegistered", "enabled", "requiresApproval", "notFound"}, value.Status) {
		return Status{}, fmt.Errorf("invalid native service status for %s", expectedService)
	}
	return value, nil
}

// LaunchServiceAbsent accepts only launchctl's exact user-domain absence
// witness. Permission errors, other labels and generic command failures cannot
// establish that it is safe to proceed without unregistering a service.
func LaunchServiceAbsent(output []byte, exitCode int, label string) bool {
	if !slices.Contains([]string{"io.went.agent-remote", "io.went.agent-heavy", "io.went.agent-resources", "io.went.agent-queue"}, label) {
		return false
	}
	expected := fmt.Sprintf("Bad request.\nCould not find service \"%s\" in domain for user gui: %d", label, os.Getuid())
	return exitCode == 113 && strings.TrimSpace(string(output)) == expected
}
