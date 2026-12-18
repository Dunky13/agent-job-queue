package remote

import (
	"errors"
	"runtime"

	"github.com/Dunky13/agent-job-queue/internal/backend"
	"github.com/Dunky13/agent-job-queue/internal/buildinfo"
)

// reexecImage replaces this process with the service's image; tests replace it, since a real
// exec would end the test.
var reexecImage = backend.ReexecInto

// serveBuild is the build serve reports. Only Linux probes, so the other platforms keep the record
// they always had and a rollback never meets a key it does not know.
func serveBuild() int {
	if runtime.GOOS == "linux" {
		return buildinfo.Number()
	}
	return 0
}

// probeService is ADR 0014's entry probe for this CLI against a running `agent-remote serve`
// (Linux only, as the daemon's is). Once, before anything changes, a CLI newer than the serve
// process re-executes the serve process's own image, so an old service is never driven by new
// code. Only the commands that change settings or services probe: status reads, serve and child
// are the service itself and never re-execute, and migrate is the installer replacing files.
// With no service running there is no build to disagree with.
func (c *controller) probeService(action string, own int, marked bool, marker int, args []string) error {
	// A marked image proves its build whatever it was asked to do.
	if !marked && action != "configure" && action != "enable" && action != "disable" {
		return nil
	}
	var record *generationRecord
	var lookup error
	skip := func() bool {
		record, lookup = c.generation()
		if lookup != nil {
			return false // fail closed: find reports it
		}
		if record == nil || record.Supervisor.Birth == "" {
			return true
		}
		boot, err := c.bootFn()
		if err != nil || boot != record.BootUUID {
			return err == nil // another boot cannot be running; an unreadable boot fails closed
		}
		birth, err := c.birthFn(record.Supervisor.PID)
		return err == nil && birth != record.Supervisor.Birth
	}
	return backend.ProbeEntry(action, own, marked, marker, args, skip, func() (backend.PeerImage, error) {
		if lookup != nil {
			return backend.PeerImage{}, lookup
		}
		if record == nil {
			return backend.PeerImage{}, errors.New("Cannot identify the phone-access service")
		}
		exe, err := backend.OpenProcessImage(record.Supervisor.PID, record.Supervisor.Birth, record.BootUUID)
		if err != nil {
			return backend.PeerImage{}, err
		}
		return backend.PeerImage{Build: record.Build, Exe: exe}, nil
	}, reexecImage)
}
