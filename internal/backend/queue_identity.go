package backend

import (
	"database/sql"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"syscall"

	"github.com/Dunky13/agent-job-queue/internal/census"
)

// queueReadOnlySchema is the queue store version a read-only inspection accepts.
const queueReadOnlySchema = 2

var errQueueTransportUnavailable = errors.New("Queue daemon temporarily unavailable")

func queueTransportError(err error) error {
	var network net.Error
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &network) && network.Timeout() {
		return errors.Join(errQueueTransportUnavailable, err)
	}
	return err
}

type queueProcessIdentity struct {
	PID      int    `json:"pid"`
	PGID     int    `json:"pgid"`
	BootUUID string `json:"bootUUID"`
	Birth    string `json:"birth"`
}

func queueDaemonIdentity() (queueProcessIdentity, error) {
	boot, err := BootIdentity()
	if err != nil {
		return queueProcessIdentity{PID: os.Getpid(), PGID: processGroup()}, err
	}
	return queueDaemonIdentityBoot(boot)
}

func queueDaemonIdentityBoot(boot string) (queueProcessIdentity, error) {
	result := queueProcessIdentity{PID: os.Getpid(), PGID: processGroup(), BootUUID: boot}
	members, err := ProcessGroupMembers(result.PGID)
	if err != nil {
		return result, err
	}
	for _, member := range members {
		if pid, ok := integer(member["pid"]); ok && pid == result.PID {
			result.Birth = text(member["birth"])
			break
		}
	}
	if result.PID <= 1 || result.PGID <= 1 || result.Birth == "" {
		return result, errors.New("Cannot establish daemon process identity")
	}
	return result, nil
}

type queueProcesses struct {
	Boot      string
	Processes census.Table
}

var queueProcessCensusWording = census.Wording{
	Truncated:  "Incomplete daemon process snapshot",
	Invalid:    "Invalid daemon process snapshot",
	Ambiguous:  "Ambiguous daemon process snapshot",
	Incomplete: "Incomplete daemon process snapshot",
	Unreadable: "Cannot establish process identity; shared slot retained",
}

func queueProcessSnapshot() (queueProcesses, error) {
	result := queueProcesses{Processes: census.Table{}}
	boot, err := BootIdentity()
	if err != nil {
		return result, err
	}
	result.Boot = boot
	processes, err := identityCensus(queueProcessCensusWording)
	if err != nil {
		return result, err
	}
	result.Processes = processes
	return result, nil
}

func queueDatabaseIdentity(g *Gate) error {
	path := QueueDatabasePath(g.State)
	if err := queuePrivateFiles(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fileOwned(info, true) || linkCount(info) != 1 {
		return errors.New("Unsafe queue database identity")
	}
	return nil
}

// Read-only SQLite inspection deliberately does not run schema migrations or
// normalize queue settings while workers may still be alive.
func queueReadOnlyStore(g *Gate) (*queueStore, error) {
	if err := queueDatabaseIdentity(g); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: QueueDatabasePath(g.State)}
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(1000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != queueReadOnlySchema {
		db.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("Queue schema is incompatible with retained workers")
	}
	return &queueStore{state: g.State, path: QueueDatabasePath(g.State), db: db}, nil
}
