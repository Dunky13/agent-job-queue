//go:build unix

package lifeline

import (
	"os"
	"os/exec"
)

// Parent is the supervisor's side of a lifeline: the write end of the pipe whose read end
// the helper inherits as descriptor 3.
type Parent struct{ read, write *os.File }

// Attach prepares cmd, before it starts, to inherit the read end as descriptor 3 and to name
// it in Env. The write end stays with the caller, close-on-exec (os.Pipe), so no child holds
// it open and the helper reads EOF only when the caller closes it or dies.
func Attach(cmd *exec.Cmd) (*Parent, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, Env+"=3")
	// Descriptor 3 is the first extra file, so nothing earlier may have been added.
	cmd.ExtraFiles = append([]*os.File{read}, cmd.ExtraFiles...)
	return &Parent{read, write}, nil
}

// Started closes the parent's copy of the read end once the helper has started, so it does not
// leak. The helper reads EOF when the write end closes, whatever happens to the read end.
func (p *Parent) Started() {
	if p.read != nil {
		_ = p.read.Close()
		p.read = nil
	}
}

// Close ends the lifeline: the helper reads EOF and shuts down. Dying has the same effect.
func (p *Parent) Close() {
	p.Started()
	_ = p.write.Close()
}
