package census

import (
	"strconv"
	"strings"
)

// The app usage listing takes two runs, `ps -axwwo AppColumns` and
// `ps -axo NameColumns`, because both comm and ucomm hold spaces and so each
// has to be the last column of its own listing.
const (
	AppColumns  = "pid=,ppid=,pgid=,uid=,rss=,%cpu=,comm="
	NameColumns = "pid=,ucomm="
)

const appNumericColumns = 6

// AppProcess is one process's resource use. Command is ps's comm: usually the
// executable path or argv[0], but a process can rewrite it to hold arguments,
// so it is only for matching and must never be published. Name is the kernel's
// name for the executable, which carries no arguments.
type AppProcess struct {
	PID, PPID, PGID, UID int
	RSSBytes             int64
	CPUPercent           float64
	Command, Name        string
}

// Apps parses one listing of each kind. CPUPercent is ps's decaying average over
// up to a minute. A process missing from the name listing has no Name.
func Apps(listing, names string) ([]AppProcess, error) {
	kernelNames := map[int]string{}
	for _, line := range strings.Split(strings.TrimSpace(names), "\n") {
		id, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		pid, err := strconv.Atoi(id)
		if err != nil {
			return nil, ErrInvalid
		}
		kernelNames[pid] = strings.TrimSpace(name)
	}
	processes := []AppProcess{}
	for _, line := range strings.Split(strings.TrimSpace(listing), "\n") {
		rest := line
		var fields [appNumericColumns]string
		for i := range fields {
			rest = strings.TrimLeft(rest, " ")
			end := strings.IndexByte(rest, ' ')
			if end < 0 {
				end = len(rest)
			}
			fields[i], rest = rest[:end], rest[end:]
		}
		if fields[appNumericColumns-1] == "" {
			return nil, ErrTruncated
		}
		pid, pidErr := strconv.Atoi(fields[0])
		ppid, ppidErr := strconv.Atoi(fields[1])
		pgid, pgidErr := strconv.Atoi(fields[2])
		uid, uidErr := strconv.Atoi(fields[3])
		rss, rssErr := strconv.ParseInt(fields[4], 10, 64)
		cpu, cpuErr := strconv.ParseFloat(fields[5], 64)
		if pidErr != nil || ppidErr != nil || pgidErr != nil || uidErr != nil || rssErr != nil || cpuErr != nil || pid < 0 || ppid < 0 || pgid < 0 || rss < 0 || !(cpu >= 0) {
			return nil, ErrInvalid
		}
		processes = append(processes, AppProcess{PID: pid, PPID: ppid, PGID: pgid, UID: uid, RSSBytes: rss * 1024, CPUPercent: cpu, Command: strings.TrimSpace(rest), Name: kernelNames[pid]})
	}
	return processes, nil
}
