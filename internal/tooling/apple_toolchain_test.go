package tooling

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppleToolchainFailsBeforeCredentialsForUnqualifiedTools(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"qualified", "wrong version", "wrong build", "missing stapler", "SDK error", "empty SDK", "Swift error", "Go error", "notary error", "notary Xcode missing", "old notarytool", "OS error", "architecture error"} {
		t.Run(variant, func(t *testing.T) {
			root := t.TempDir()
			testTool(t, root, "xcodebuild", `printf 'Xcode %s\nBuild version %s\n' "$TOOLCHAIN_TEST_VERSION" "$TOOLCHAIN_TEST_BUILD"`)
			testTool(t, root, "xcrun", `case "$*" in
--find\ stapler) [ "$TOOLCHAIN_TEST_VARIANT" != 'missing stapler' ] || exit 9; printf '/Applications/Xcode.app/stapler\n';;
--find\ *) printf '/Applications/Xcode.app/tool\n';;
--sdk\ macosx\ --show-sdk-version) [ "$TOOLCHAIN_TEST_VARIANT" != 'SDK error' ] || exit 42; [ "$TOOLCHAIN_TEST_VARIANT" != 'empty SDK' ] || exit 0; printf '15.5\n';;
swift\ --version) [ "$TOOLCHAIN_TEST_VARIANT" != 'Swift error' ] || exit 42; printf 'Apple Swift fixture\n';;
notarytool\ --version) [ "$TOOLCHAIN_TEST_VARIANT" != 'notary error' ] || exit 42
  if [ "$DEVELOPER_DIR" = "$TOOLCHAIN_TEST_NOTARY_DIR" ]; then printf '1.1.0 (39)\n'; else printf '1.0.0 (38)\n'; fi;;
*) exit 99;; esac`)
			testTool(t, root, "go", `[ "$TOOLCHAIN_TEST_VARIANT" != 'Go error' ] || exit 42; printf 'go version fixture\n'`)
			testTool(t, root, "sw_vers", `[ "$TOOLCHAIN_TEST_VARIANT" != 'OS error' ] || exit 42; printf '15.7.9\n'`)
			testTool(t, root, "uname", `[ "$TOOLCHAIN_TEST_VARIANT" != 'architecture error' ] || exit 42; printf 'arm64\n'`)
			version, build := "16.4", "16F6"
			if variant == "wrong version" {
				version = "27.1"
			}
			if variant == "wrong build" {
				build = "other"
			}
			// Notarization uses its own Xcode; the build Xcode's notarytool is the older one.
			notaryDir := t.TempDir()
			selectedNotaryDir := notaryDir
			switch variant {
			case "notary Xcode missing":
				selectedNotaryDir = filepath.Join(notaryDir, "missing")
			case "old notarytool":
				selectedNotaryDir = t.TempDir()
			}
			script, _ := filepath.Abs("../../scripts/apple-toolchain.sh")
			output := filepath.Join(root, "toolchain.json")
			cmd := exec.Command("/bin/bash", script, output)
			cmd.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"),
				"EXPECTED_XCODE_VERSION=16.4", "EXPECTED_XCODE_BUILD=16F6", "TOOLCHAIN_TEST_VERSION="+version,
				"TOOLCHAIN_TEST_BUILD="+build, "TOOLCHAIN_TEST_VARIANT="+variant, "DEVELOPER_DIR=/Applications/Xcode_16.4.app/Contents/Developer",
				"NOTARY_DEVELOPER_DIR="+selectedNotaryDir, "TOOLCHAIN_TEST_NOTARY_DIR="+notaryDir, "EXPECTED_NOTARYTOOL_VERSION=1.1.0")
			result, err := cmd.CombinedOutput()
			if variant != "qualified" {
				if err == nil {
					t.Fatalf("unqualified tools passed: %s", result)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("unqualified tools created a receipt: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("qualified tools: %v: %s", err, result)
			}
			body, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			var record struct {
				Xcode  string
				Build  string `json:"xcode_build"`
				SDK    string `json:"macos_sdk"`
				Notary string `json:"notarytool"`
			}
			if err := json.Unmarshal(body, &record); err != nil {
				t.Fatal(err)
			}
			if record.Xcode != "16.4" || record.Build != "16F6" || record.SDK != "15.5" || record.Notary != "1.1.0 (39)" || strings.Contains(string(body), root) {
				t.Fatalf("incorrect toolchain receipt: %s", body)
			}
		})
	}
}

func TestNotarytoolCrashReportsKeepOnlyCheckedReports(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can read the unreadable fixture")
	}
	source, destination := t.TempDir(), filepath.Join(t.TempDir(), "reports")
	for name, body := range map[string]string{
		"notarytool-2026-12-13.ips": "crash thread 0", "notarytool-key.ips": "-----BEGIN " + "PRIVATE KEY-----",
		"notarytool-unreadable.ips": "crash thread 0", "xcodebuild-2026-12-13.ips": "crash thread 0",
	} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(source, "notarytool-unreadable.ips"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(source, "notarytool-2026-12-13.ips"), filepath.Join(source, "notarytool-link.ips")); err != nil {
		t.Fatal(err)
	}
	script, _ := filepath.Abs("../../scripts/notarytool-crash-reports.sh")
	if output, err := exec.Command("/bin/bash", script, source, destination).CombinedOutput(); err != nil {
		t.Fatalf("collection failed: %v: %s", err, output)
	}
	entries, err := os.ReadDir(destination)
	if err != nil || len(entries) != 1 || entries[0].Name() != "notarytool-2026-12-13.ips" {
		t.Fatalf("only the readable report without key material may be kept: %v %v", entries, err)
	}
	// A runner without crash reports yields an empty artifact directory, not a failure.
	if output, err := exec.Command("/bin/bash", script, filepath.Join(source, "missing"), filepath.Join(t.TempDir(), "none")).CombinedOutput(); err != nil {
		t.Fatalf("missing source failed: %v: %s", err, output)
	}
}
