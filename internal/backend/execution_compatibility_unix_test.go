//go:build unix

package backend

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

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
