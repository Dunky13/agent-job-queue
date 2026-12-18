//go:build unix

package backend

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManagedSetupStopRetainsAcceptedMutation(t *testing.T) {
	m := managedTestFixture(t)
	i := m.installer
	stop := make(chan struct{})
	i.setupStop = stop
	manage := m.controller.manage
	requested := false
	m.controller.manage = func(ctx context.Context, app, action, service string) ([]byte, error) {
		if action == "register" {
			if !requested {
				close(stop)
				requested = true
			}
			// Yield to the cooperative stop receiver before checking the context.
			time.Sleep(5 * time.Millisecond)
			if err := ctx.Err(); err != nil {
				t.Fatal("a late stop request cancelled an accepted registration", err)
			}
		}
		return manage(ctx, app, action, service)
	}
	if err := i.repairAndExecute(context.Background()); err != nil {
		t.Fatal("accepted installation did not reach its original response", err)
	}
	if !requested {
		t.Fatal("fixture did not request stopping during mutation")
	}
	if _, err := installReadInfo(filepath.Join(i.root, "build-info.json")); err != nil {
		t.Fatal("accepted installation was not completed", err)
	}
}

func TestManagedSetupStopReachesNestedPendingDrainWait(t *testing.T) {
	m, _ := managedRelocationFixture(t, true)
	i := m.installer
	pending, err := installReadInfo(filepath.Join(i.root, "install-in-progress.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Recovery of the retained candidate waits inside its own nested loop for
	// running jobs; stopping must reach that wait.
	m.tasks["7"] = Object{"id": 7, "status": Object{"Running": Object{}}}
	stop := make(chan struct{})
	i.setupStop = stop
	requested := false
	snapshot := i.queueSnapshot
	i.queueSnapshot = func(ctx context.Context) (Object, error) {
		if !requested {
			requested = true
			close(stop)
		}
		return snapshot(ctx)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := i.repairAndExecute(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("stop did not reach the nested retained-candidate wait", err)
	}
	actual, err := installReadInfo(filepath.Join(i.root, "install-in-progress.json"))
	if err != nil || !actual.Equal(pending) {
		t.Fatal("stopping lost the original pending identity", actual, err)
	}
	if _, err := os.Stat(i.managedReceiptPath()); err != nil {
		t.Fatal("stopping lost original publication custody", err)
	}
}
