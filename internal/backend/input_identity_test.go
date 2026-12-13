package backend

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFilesAndPipesAreNotTerminals(t *testing.T) {
	file, err := os.Create(filepath.Join(t.TempDir(), "input"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	for _, input := range []*os.File{file, read} {
		if isTerminal(int(input.Fd())) {
			t.Errorf("%s reported as a terminal", input.Name())
		}
	}
}
