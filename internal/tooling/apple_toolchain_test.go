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
	for _, variant := range []string{"qualified", "wrong version", "wrong build", "missing stapler", "SDK error", "empty SDK", "Swift error", "Go error", "notary error", "old notarytool", "notary text", "notary prefixed", "exact minimum", "two-digit minor", "OS error", "architecture error"} {
		t.Run(variant, func(t *testing.T) {
			root := t.TempDir()
			testTool(t, root, "xcodebuild", `printf 'Xcode %s\nBuild version %s\n' "$TOOLCHAIN_TEST_VERSION" "$TOOLCHAIN_TEST_BUILD"`)
			testTool(t, root, "xcrun", `case "$*" in
--find\ stapler) [ "$TOOLCHAIN_TEST_VARIANT" != 'missing stapler' ] || exit 9; printf '/Applications/Xcode.app/stapler\n';;
--find\ *) printf '/Applications/Xcode.app/tool\n';;
--sdk\ macosx\ --show-sdk-version) [ "$TOOLCHAIN_TEST_VARIANT" != 'SDK error' ] || exit 42; [ "$TOOLCHAIN_TEST_VARIANT" != 'empty SDK' ] || exit 0; printf '15.5\n';;
swift\ --version) [ "$TOOLCHAIN_TEST_VARIANT" != 'Swift error' ] || exit 42; printf 'Apple Swift fixture\n';;
notarytool\ --version) [ "$TOOLCHAIN_TEST_VARIANT" != 'notary error' ] || exit 42
  case "$TOOLCHAIN_TEST_VARIANT" in 'old notarytool') printf '1.0.0 (38)\n';; 'notary text') printf 'Error: x\n';; 'notary prefixed') printf 'notarytool 1.0.0\n';; 'exact minimum') printf '1.1.0 (39)\n';; 'two-digit minor') printf '1.10.0\n';; *) printf '1.1.4 (43)\n';; esac;;
*) exit 99;; esac`)
			testTool(t, root, "go", `[ "$TOOLCHAIN_TEST_VARIANT" != 'Go error' ] || exit 42; printf 'go version fixture\n'`)
			testTool(t, root, "sw_vers", `[ "$TOOLCHAIN_TEST_VARIANT" != 'OS error' ] || exit 42; printf '15.7.9\n'`)
			testTool(t, root, "uname", `[ "$TOOLCHAIN_TEST_VARIANT" != 'architecture error' ] || exit 42; printf 'arm64\n'`)
			version, build := "26.6", "17F113"
			if variant == "wrong version" {
				version = "27.1"
			}
			if variant == "wrong build" {
				build = "other"
			}
			script, _ := filepath.Abs("../../scripts/apple-toolchain.sh")
			output := filepath.Join(root, "toolchain.json")
			cmd := exec.Command("/bin/bash", script, output)
			cmd.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"),
				"EXPECTED_XCODE_VERSION=26.6", "EXPECTED_XCODE_BUILD=17F113", "TOOLCHAIN_TEST_VERSION="+version,
				"TOOLCHAIN_TEST_BUILD="+build, "TOOLCHAIN_TEST_VARIANT="+variant, "DEVELOPER_DIR=/Applications/Xcode_26.6.app/Contents/Developer",
				"MINIMUM_NOTARYTOOL_VERSION=1.1.0")
			result, err := cmd.CombinedOutput()
			notary := map[string]string{"qualified": "1.1.4 (43)", "exact minimum": "1.1.0 (39)", "two-digit minor": "1.10.0"}[variant]
			if notary == "" {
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
			if record.Xcode != "26.6" || record.Build != "17F113" || record.SDK != "15.5" || record.Notary != notary || strings.Contains(string(body), root) {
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
