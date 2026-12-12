package backend

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// A job's exit usage is its lifetime measurement. The sampler sees a job only
// every couple of seconds, so a job shorter than that would otherwise leave no
// evidence. The worker writes the figures wait4 returned for its child, and the
// controller merges them with the sampled peaks when it records the run.

// shortJobSeconds is one controller interval: a job this short can pass between
// samples, and its exit usage is then all there is to measure.
const shortJobSeconds = float64(controllerInterval) / float64(time.Second)

func resourceUsagePath(g *Gate, value string) string {
	return filepath.Join(g.State, "resource-usage", value+".json")
}

// maxrssBytes converts ru_maxrss: macOS reports bytes, Linux kilobytes.
func maxrssBytes(raw int64, goos string) int64 {
	if goos == "darwin" {
		return raw
	}
	return raw * 1024
}

// writeResourceUsage keeps the child's peak resident memory and CPU time.
func writeResourceUsage(g *Gate, value string, usage *syscall.Rusage) error {
	if usage == nil {
		return nil
	}
	cpu := float64(usage.Utime.Sec) + float64(usage.Utime.Usec)/1e6 + float64(usage.Stime.Sec) + float64(usage.Stime.Usec)/1e6
	return WritePrivate(resourceUsagePath(g, value), Object{"peakMemoryBytes": maxrssBytes(usage.Maxrss, runtime.GOOS), "cpuSeconds": cpu})
}

// readResourceUsage returns the worker's exit usage, or nil when there is none.
func readResourceUsage(g *Gate, value string) (Object, error) {
	usage, e := ReadPrivate(resourceUsagePath(g, value))
	if e != nil {
		if os.IsNotExist(e) {
			return nil, nil
		}
		return nil, e
	}
	if !schedulingNumber(usage["peakMemoryBytes"], false) || !schedulingNumber(usage["cpuSeconds"], false) {
		return nil, nil
	}
	return usage, nil
}
