//go:build unix

package backend

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

const fixtureWorkerInterruptSwitch = "fixture-worker-interrupt-switch"

func init() {
	if len(os.Args) > 1 && os.Args[1] == fixtureWorkerInterruptSwitch {
		os.Exit(fixtureInterruptSwitch())
	}
}

// fixtureInterruptSwitch is a worker's SIGINT handling: it registers as the worker does,
// reports ready, then stops listening once told its command has ended.
func fixtureInterruptSwitch() int {
	ignoreInterruptsBeforeNotify()
	signal.Notify(make(chan os.Signal, 2), syscall.SIGINT)
	os.Stdout.WriteString("ready\n")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	ignoreInterruptsAfterCommand()
	return 0
}

// A cancel resends SIGINT until the job is done, so one can land while the worker stops
// listening for it. The runtime must drop it, not end the worker. The switch is a few
// microseconds wide, so many workers take it under a steady stream of signals.
func TestWorkerSurvivesSIGINTWhileItSwitchesToIgnoringIt(t *testing.T) {
	for i := 0; i < 60; i++ {
		helper := exec.Command(os.Args[0], fixtureWorkerInterruptSwitch)
		stdin, err := helper.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := helper.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr strings.Builder
		helper.Stderr = &stderr
		if err = helper.Start(); err != nil {
			t.Fatal(err)
		}
		if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
			t.Fatal("helper did not become ready:", line, stderr.String())
		}
		stop := make(chan struct{})
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case <-stop:
					return
				default:
					_ = helper.Process.Signal(syscall.SIGINT)
					time.Sleep(10 * time.Microsecond)
				}
			}
		}()
		time.Sleep(time.Millisecond)
		_, _ = io.WriteString(stdin, "go\n")
		err = helper.Wait()
		close(stop)
		<-stopped
		if err != nil {
			t.Fatal("the worker did not survive SIGINT:", err, stderr.String())
		}
	}
}
