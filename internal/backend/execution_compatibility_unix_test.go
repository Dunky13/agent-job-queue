//go:build unix

package backend

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRealDaemonPreservesRawUnixArgumentsAndEnvironment(t *testing.T) {
	f := daemonAcceptance(t)
	f.environment = append(f.environment, "QUEUE_BYTES=env-\xfe", "QUEUE_FILE=environment-résultat")
	output := f.launch(testShell, "-c", `printf '%s' "$1" > "$2"; printf '%s' "$QUEUE_BYTES" > "$QUEUE_FILE"; printf '%s\000%s' "$1" "$QUEUE_BYTES"`, "fixture", "arg-\xff", "argument-résultat").wait(t, 0)
	if output != "arg-\xff\x00env-\xfe" {
		t.Fatalf("raw argument/environment bytes changed: %x", []byte(output))
	}
	for filename, expected := range map[string]string{"argument-résultat": "arg-\xff", "environment-résultat": "env-\xfe"} {
		body, err := os.ReadFile(filepath.Join(f.root, filename))
		if err != nil || string(body) != expected {
			t.Fatalf("literal filename/data changed: filename=%q body=%x err=%v", filename, body, err)
		}
	}
}
func TestRealDaemonPreservesRawUnixDirectoryExecutableAndFilenames(t *testing.T) {
	f := daemonAcceptance(t)
	f.root = filepath.Join(f.root, "directory-\xff")
	if err := os.Mkdir(f.root, 0700); err != nil {
		if errors.Is(err, syscall.EILSEQ) {
			t.Skip("filesystem rejects invalid UTF-8 pathnames with EILSEQ; raw cwd execution needs a byte-preserving filesystem")
		}
		t.Fatal(err)
	}
	executable := "command-\xfe"
	fixtureExecutable(t, filepath.Join(f.root, executable), "#!/bin/sh\nprintf '%s\\000%s\\000%s' \"$1\" \"$QUEUE_BYTES\" \"$PWD\"; printf '%s' \"$1\" > \"$2\"; printf '%s' \"$QUEUE_BYTES\" > \"$QUEUE_FILE\"; exit 9", 0700)
	f.environment = fixtureEnvironment(f.environment, "PATH", "", true)
	f.environment = append(f.environment, "QUEUE_BYTES=env-\xfe", "QUEUE_FILE=env-file-\xfd")
	for _, command := range []string{executable, "./" + executable} {
		output := f.launch(command, "arg-\xff", "arg-file-\xfc").wait(t, 9)
		if output != "arg-\xff\x00env-\xfe\x00"+f.root {
			t.Fatalf("raw command execution changed bytes: %x", []byte(output))
		}
		for name, expected := range map[string]string{"arg-file-\xfc": "arg-\xff", "env-file-\xfd": "env-\xfe"} {
			body, err := os.ReadFile(filepath.Join(f.root, name))
			if err != nil || string(body) != expected {
				t.Fatalf("raw filename %x: body=%x err=%v", []byte(name), body, err)
			}
		}
	}
}
func TestRealDaemonPreservesRawUnixEnvironmentNames(t *testing.T) {
	f := daemonAcceptance(t)
	pair := "NAME-\xff=value-\xfe"
	f.environment = append(f.environment, pair)
	output := f.launch(testEnv).wait(t, 0)
	if !strings.Contains("\n"+output, "\n"+pair+"\n") {
		t.Fatal("raw Unix environment name/value changed")
	}
}
func TestRealDaemonRawUnixDirectoryCannotAliasReplacementCharacter(t *testing.T) {
	f := daemonAcceptance(t)
	replacement := filepath.Join(f.root, "directory-\ufffd")
	if err := os.Mkdir(replacement, 0700); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(f.root, "directory-\xff")
	value := token()
	path, _ := f.gate.PayloadPath(value)
	if err := WriteJobPayload(path, Object{"token": value, "argv": []string{testShell, "-c", "printf forbidden > should-not-exist"}, "cwd": raw, "env": Object{}}); err != nil {
		t.Fatal(err)
	}
	added, err := f.gate.QueueControl("submit", Object{"token": value})
	if err != nil {
		t.Fatal(err)
	}
	id, ok := integer(added["id"])
	if !ok {
		t.Fatal("missing submission identity")
	}
	fixtureUntil(t, 8*time.Second, func() bool {
		task, err := f.gate.Task(id)
		if err != nil {
			t.Fatal(err)
		}
		name, details, err := TaskStatus(task)
		if err != nil {
			t.Fatal(err)
		}
		if name != "Done" {
			return false
		}
		code, err := ResultCode(details["result"])
		if err != nil || (code != 125 && code != 127) {
			t.Fatalf("raw directory must remain missing/inaccessible: code=%d err=%v", code, err)
		}
		return true
	})
	if _, err := os.Stat(filepath.Join(replacement, "should-not-exist")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("raw cwd aliased a Unicode replacement directory", err)
	}
}
