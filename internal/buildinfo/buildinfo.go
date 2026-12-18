// Package buildinfo is the build number a binary carries in its own image.
//
// The linker sets build (go build -ldflags '-X github.com/Dunky13/agent-job-queue/internal/buildinfo.build=N').
// Unlike build-info.json on disk, which a package upgrade replaces under running
// processes, the embedded value always describes the code that is executing
// (ADR 0014, decision 9). An untracked build, as `go build` and `go test` make,
// has number 0.
package buildinfo

import "strconv"

// build is set at link time and read only through Number.
var build string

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
