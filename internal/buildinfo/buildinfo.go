// Package buildinfo is the build number a binary carries in its own image.
//
// The linker sets build (go build -ldflags '-X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=N').
// Unlike build-info.json on disk, which a package upgrade replaces under running
// processes, the embedded value always describes the code that is executing
// (ADR 0014, decision 9). An untracked build, as `go build` and `go test` make,
// has number 0.
package buildinfo

import "strconv"

// build and version are set at link time and read only through Number and Version.
var build, version string

// Version is the release version this binary was built for, or "" when it was not linked with one. The Linux build links it
// so the update check can say which release is installed; the build number stays the identity that is compared.
func Version() string { return version }

// Number is this binary's build number, or 0 when it was not linked with one or
// the value is not a positive decimal integer.
func Number() int { return parse(build) }

func parse(value string) int {
	number, err := strconv.Atoi(value)
	if err != nil || number < 1 {
		return 0
	}
	return number
}
