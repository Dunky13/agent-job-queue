package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureEnvironment(environment []string, key, value string, present bool) []string {
	result := []string{}
	for _, entry := range environment {
		if !strings.HasPrefix(entry, key+"=") {
			result = append(result, entry)
		}
	}
	if present {
		result = append(result, key+"="+value)
	}
	return result
}

func fixtureExecutable(t *testing.T, path, script string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestRealDaemonPATHRetriesOnlyFailedStarts(t *testing.T) {
	f := daemonAcceptance(t)
	baseEnvironment := f.environment
	for _, test := range []struct {
		name, script string
		mode         os.FileMode
		code         int
		output       string
	}{
		{"owner-denied", "#!/bin/sh\nprintf forbidden", 0610, 0, "fallback"},
		{"missing-interpreter", "#!/nonexistent/queue-fixture-interpreter\nprintf forbidden", 0700, 0, "fallback"},
		{"invalid-executable-format", "printf forbidden", 0700, 0, "fallback"},
		{"command-exits-126", "#!/bin/sh\nprintf first; exit 126", 0700, 126, "first"},
		{"command-exits-127", "#!/bin/sh\nprintf first; exit 127", 0700, 127, "first"},
	} {
		t.Run(test.name, func(t *testing.T) {
			first := filepath.Join(f.root, test.name, "first")
			second := filepath.Join(f.root, test.name, "second")
			fixtureExecutable(t, filepath.Join(first, "queue-command"), test.script, test.mode)
			fixtureExecutable(t, filepath.Join(second, "queue-command"), "#!/bin/sh\nprintf fallback", 0700)
			f.environment = fixtureEnvironment(baseEnvironment, "PATH", first+":"+second, true)
			if output := f.launch("queue-command").wait(t, test.code); output != test.output {
				t.Fatalf("PATH execution output=%q want=%q", output, test.output)
			}
		})
	}
}

func TestRealDaemonPATHDefaultsRelativeEntriesAndErrors(t *testing.T) {
	f := daemonAcceptance(t)
	baseEnvironment := f.environment
	fixtureExecutable(t, filepath.Join(f.root, "queue-command"), "#!/bin/sh\nprintf cwd", 0700)
	fixtureExecutable(t, filepath.Join(f.root, "relative", "queue-command"), "#!/bin/sh\nprintf relative", 0700)
	fixtureExecutable(t, filepath.Join(f.root, "denied", "queue-command"), "#!/bin/sh\nprintf forbidden", 0600)
	for _, test := range []struct {
		name, path, command, output string
		present                     bool
		code                        int
	}{
		{"absent", "", "sh", "default", false, 0},
		{"empty", "", "queue-command", "cwd", true, 0},
		{"relative", "relative", "queue-command", "relative", true, 0},
		{"permission-before-missing", "denied:missing", "queue-command", "", true, 126},
		{"permission-after-missing", "missing:denied", "queue-command", "", true, 126},
		{"missing", "missing", "queue-command", "", true, 127},
		{"not-a-directory", "queue-command", "queue-command", "", true, 125},
		{"explicit-relative", "relative", "./queue-command", "cwd", true, 0},
		{"explicit-denied", "relative", "./denied/queue-command", "", true, 126},
		{"explicit-missing", "relative", "./missing/queue-command", "", true, 127},
	} {
		t.Run(test.name, func(t *testing.T) {
			f.environment = fixtureEnvironment(baseEnvironment, "PATH", test.path, test.present)
			args := []string{test.command}
			if test.name == "absent" {
				args = append(args, "-c", "printf default")
			}
			if output := f.launch(args...).wait(t, test.code); (test.code == 0 || test.output != "") && output != test.output {
				t.Fatalf("PATH output=%q want=%q", output, test.output)
			}
		})
	}
}

func TestRealDaemonRejectsUnknownExecutionByteVersion(t *testing.T) {
	f := daemonAcceptance(t)
	value := token()
	path, _ := f.gate.PayloadPath(value)
	encoded := validBytePayload()
	encoded["version"] = 2
	mustWrite(t, path, Object{"token": value, "execution_bytes": encoded})
	if _, err := f.gate.QueueControl("submit", Object{"token": value}); err == nil {
		t.Fatal("daemon acknowledged an unsupported execution byte payload")
	}
	if ids := f.taskIDs(); len(ids) != 0 {
		t.Fatal("malformed payload created queue work", ids)
	}
}
