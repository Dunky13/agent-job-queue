//go:build windows

package backend

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// A job's environment is the caller's, whose variables are spelled Path and PathExt on Windows: the search must find
// them, and must try the executable extensions, or a plain `ping` or `npm` is "not found" in a queue job.
func TestWindowsExecutableSearchFindsCommandsThroughPathAndPathext(t *testing.T) {
	environment := map[string]string{"Path": os.Getenv("PATH"), "PathExt": os.Getenv("PATHEXT"), "SystemRoot": os.Getenv("SystemRoot")}
	for _, argv := range [][]string{{"cmd", "/c", "exit", "0"}, {"ping", "-n", "1", "127.0.0.1"}} {
		var out bytes.Buffer
		if err := runExecutableObserved(argv, os.TempDir(), environment, &out, &out, nil); err != nil {
			t.Errorf("%v with Path and PathExt in the caller's spelling: %v\n%s", argv, err, out.String())
		}
	}
	// With no Path in the job's environment the process's own is used, not a Unix default.
	delete(environment, "Path")
	if err := runExecutableObserved([]string{"cmd", "/c", "exit", "0"}, os.TempDir(), environment, nil, nil, nil); err != nil {
		t.Errorf("a job with no Path: %v", err)
	}
	if err := runExecutableObserved([]string{"agent-queue-no-such-command"}, os.TempDir(), environment, nil, nil, nil); err == nil {
		t.Error("a missing command started")
	}
}

func TestWindowsExecutableSearchNamesFollowPathext(t *testing.T) {
	names := searchNames(map[string]string{"PathExt": ".EXE;.CMD"}, "tool")
	if len(names) != 3 || names[0] != "tool.EXE" || names[1] != "tool.CMD" || names[2] != "tool" {
		t.Fatalf("names %v", names)
	}
	if names := searchNames(map[string]string{"PathExt": ".EXE;.CMD"}, "tool.exe"); len(names) != 1 || names[0] != "tool.exe" {
		t.Fatalf("a command with an executable extension is tried as given: %v", names)
	}
}

// An empty Path entry is not the working directory: a checkout that plants a program must not win the lookup.
func TestWindowsExecutableSearchSkipsEmptyEntriesAndStripsQuotes(t *testing.T) {
	system := filepath.Join(os.Getenv("SystemRoot"), "System32")
	cmd, err := os.ReadFile(filepath.Join(system, "cmd.exe"))
	if err != nil {
		t.Fatal(err)
	}
	planted := t.TempDir()
	if err := os.WriteFile(filepath.Join(planted, "planted.exe"), cmd, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{";;", "", ";C:\\agent-queue-no-such-directory;", ".;"} {
		if err := runExecutableObserved([]string{"planted", "/c", "exit", "0"}, planted, map[string]string{"Path": path}, nil, nil, nil); err == nil {
			t.Errorf("Path %q ran a program from the working directory", path)
		}
	}
	// A quoted entry is a directory, and a path with a slash or a drive is a path, not a name to search for.
	if err := runExecutableObserved([]string{"cmd", "/c", "exit", "0"}, planted, map[string]string{"Path": `"` + system + `";`}, nil, nil, nil); err != nil {
		t.Errorf("a quoted Path entry: %v", err)
	}
	for _, name := range []string{`sub/tool`, `sub\tool`, `C:tool`, `C:\tool`} {
		if !hasPathSeparator(name) {
			t.Errorf("%q names a path", name)
		}
	}
	if hasPathSeparator("tool") {
		t.Error("a bare name is searched for")
	}
	if got := searchDirectories(` ;"C:\a b" ; C:\c;;`); len(got) != 2 || got[0] != `C:\a b` || got[1] != `C:\c` {
		t.Errorf("directories %q", got)
	}
}
