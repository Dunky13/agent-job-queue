package backend

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// finishedHistory builds a store holding count finished jobs of about 1 KB each,
// the size of a real command task.
func finishedHistory(tb testing.TB, count int) *queueStore {
	tb.Helper()
	state := tb.TempDir()
	if err := os.Chmod(state, 0700); err != nil {
		tb.Fatal(err)
	}
	s, err := openQueueStore(state, true)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(s.close)
	tx, err := s.db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	defer tx.Rollback()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for id := range count {
		value := fmt.Sprintf("%032d", id)
		at := start.Add(time.Duration(id) * time.Minute).Format(time.RFC3339Nano)
		task, err := queueJSON(Object{
			"label": "go test ./...", "token": value, "created_at": at, "priority": 0,
			"command": "go test -p 2 ./... " + strings.Repeat("./internal/backend ", 30), "path": "/tmp/project",
			"envs":   Object{"AGENT_HEAVY_TOKEN": value, "AGENT_HEAVY_LABEL": strings.Repeat("x", 120)},
			"status": Object{"Done": Object{"enqueued_at": at, "start": at, "end": at, "result": "Success"}},
		})
		if err != nil {
			tb.Fatal(err)
		}
		if _, err = tx.Exec("INSERT INTO queue_jobs(id,token,task,phase) VALUES(?,?,?,'done')", id, value, task); err != nil {
			tb.Fatal(err)
		}
	}
	if err = tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return s
}

func BenchmarkRecentSnapshot(b *testing.B) {
	s := finishedHistory(b, 10000)
	for name, filter := range map[string]string{"all": queueRecentJobs, "commands": queueRecentCommands} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				snapshot, err := s.snapshotOf(filter, recentDoneJobs)
				if err != nil || len(obj(snapshot["tasks"])) != recentDoneJobs {
					b.Fatal(len(obj(snapshot["tasks"])), err)
				}
			}
		})
	}
}
