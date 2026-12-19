package backend

import "os"

// PeerImage is a long-running process's executable and the build it reported, for a CLI
// that is newer than that process (ADR 0014, decision 9).
type PeerImage struct {
	Build int
	Exe   *os.File
}

// TakeReexecMarker removes the marker a re-executed image carries as its first argument.
func TakeReexecMarker(args []string) (rest []string, build int, marked bool, err error) {
	return takeReexecMarker(args)
}

// ProbeEntry is the entry probe for another binary's CLI against its own service, which
// agent-remote uses with `agent-remote serve`. The caller has already decided that the
// service may be running, which skip says, and that command may change state; find names its image. The decision,
// the marker and the re-execution are the daemon probe's own.
func ProbeEntry(command string, own int, marked bool, marker int, args []string, skip func() bool, find func() (PeerImage, error), reexec func(PeerImage, []string) error) error {
	return runEntryProbe(command, skip, own, marked, marker, args,
		func() (daemonImage, error) {
			image, err := find()
			return daemonImage{build: image.Build, exe: image.Exe}, err
		}, func(image daemonImage, args []string) error {
			return reexec(PeerImage{Build: image.build, Exe: image.exe}, args)
		})
}

// ReexecInto replaces this process with the image, keeping argv[0] and putting the marker first.
func ReexecInto(image PeerImage, args []string) error {
	return reexecInto(daemonImage{build: image.Build, exe: image.Exe}, args)
}
