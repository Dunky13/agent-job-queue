package backend

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// QueueDatabasePath is shared by the daemon and the installation health check.
func QueueDatabasePath(state string) string { return filepath.Join(state, "queue.sqlite3") }

var errInstallStoppedQueueUnfinished = errors.New("Managed setup requires a drained queue; stopped queue has unfinished jobs or attempts")

type queueStore struct {
	state, path string
	db          *sql.DB
}
type queueJob struct {
	id                    int
	token, attempt, phase string
	task, worker          Object
	outcome               sql.NullInt64
}

const queueSchema = `CREATE TABLE queue_settings(id INTEGER PRIMARY KEY CHECK(id=1),parallel_limit INTEGER NOT NULL CHECK(parallel_limit BETWEEN 1 AND 8),status TEXT NOT NULL CHECK(status IN ('Running','Paused')),dirty INTEGER NOT NULL,next_id INTEGER NOT NULL,imported INTEGER NOT NULL DEFAULT 0);
INSERT INTO queue_settings VALUES(1,1,'Running',0,0,0);
CREATE TABLE queue_jobs(id INTEGER PRIMARY KEY CHECK(id>=0),token TEXT NOT NULL UNIQUE,task TEXT NOT NULL,attempt TEXT NOT NULL DEFAULT '',phase TEXT NOT NULL CHECK(phase IN ('queued','starting','running','outcome','done')),worker TEXT,outcome INTEGER CHECK(outcome BETWEEN 0 AND 255));
` + queueSchemaV2

const queueUnfinishedIndex = "CREATE INDEX queue_jobs_unfinished ON queue_jobs(id) WHERE phase!='done'"
const queueSchemaV2 = queueUnfinishedIndex + "; PRAGMA user_version=2;"

// A finished job's end time. A malformed task has none, so it cannot block the
// index and still reaches readers.
const queueEnded = "CASE WHEN json_valid(task) THEN json_extract(task,'$.status.Done.end') END"

// Additive within version 2, because older builds reject any other version and a
// worker of one must still publish across an update. SQLite maintains the index
// for their writes too. Only the daemon adds it: workers and the installer may be
// newer than the daemon that owns the store.
const queueEndedIndex = "CREATE INDEX queue_jobs_ended ON queue_jobs(" + queueEnded + ") WHERE phase='done'"

// ensureQueueEndedIndex builds the index, or rebuilds one with another
// definition. It only speeds up reads, so a failure must not keep the daemon down.
func ensureQueueEndedIndex(db *sql.DB) {
	var index string
	err := db.QueryRow("SELECT sql FROM sqlite_schema WHERE type='index' AND name='queue_jobs_ended'").Scan(&index)
	if err == nil && index == queueEndedIndex {
		return
	}
	if _, err = db.Exec("DROP INDEX IF EXISTS queue_jobs_ended; " + queueEndedIndex); err != nil {
		fmt.Fprintln(os.Stderr, "Finished-job index was not built; snapshots stay slow:", err)
	}
}

func ensureQueueSchema(db *sql.DB, create bool) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 2 {
		return nil
	}
	if version != 1 && (version != 0 || !create) {
		return errors.New("Unsupported queue schema")
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	// Serialize migrations and recheck after obtaining the write lock: workers
	// and the daemon may open an existing queue concurrently during an upgrade.
	if _, err = conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	if err = conn.QueryRowContext(context.Background(), "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		if !create {
			return errors.New("Unsupported queue schema")
		}
		_, err = conn.ExecContext(context.Background(), queueSchema)
	case 1:
		_, err = conn.ExecContext(context.Background(), queueSchemaV2)
	case 2:
	default:
		return errors.New("Unsupported queue schema")
	}
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(context.Background(), "COMMIT")
	return err
}

func queuePrivateFiles(path string) error {
	return queuePrivateFilesInspect(path, lstat)
}

func awaitDirectoryUnlinks(dir string) {
	if d, err := os.Open(dir); err == nil {
		_, _ = d.Readdirnames(1)
		d.Close()
	}
}

func queuePrivateFilesInspect(path string, lstat func(string) (os.FileInfo, error)) error {
	bad, err := inspectPrivateFiles(path, lstat, func(info os.FileInfo) string {
		if !fileOwned(info, true) {
			return "is not owned by the current user"
		}
		return ""
	})
	if err != nil {
		return fmt.Errorf("Queue database unavailable: %w", err)
	}
	if bad != nil {
		return errors.New("Unsafe queue database or sidecar; work is held")
	}
	return nil
}

// unsafePrivateFile is the file of a database and its sidecars that failed, and why.
type unsafePrivateFile struct{ suffix, reason string }

// inspectPrivateFiles checks a SQLite database and its sidecars. judge says what is wrong with a file besides its link
// count, or "". A sidecar that is missing is skipped; any other failure to look at one is err.
func inspectPrivateFiles(path string, lstat func(string) (os.FileInfo, error), judge func(os.FileInfo) string) (*unsafePrivateFile, error) {
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		for attempt := 0; attempt < 3; attempt++ {
			info, err := lstat(path + suffix)
			if errors.Is(err, os.ErrNotExist) && suffix != "" {
				break
			}
			if err != nil {
				return nil, err
			}
			if reason := judge(info); reason != "" {
				return &unsafePrivateFile{suffix, reason}, nil
			}
			links := linkCount(info)
			if links == 1 {
				break
			}
			// SQLite retires its private journal after committing. A pathname
			// lookup can race that unlink and report the retired inode with no
			// links. Reinspect its name; only absence or a fresh safe inode can
			// pass. The main database and every other unsafe case still fail.
			if suffix == "" || links != 0 || attempt == 2 {
				return &unsafePrivateFile{suffix, fmt.Sprintf("has %d links", links)}, nil
			}
			// Linux drops the link count before it unhashes the name; a directory read waits for the unlink holding the directory lock.
			awaitDirectoryUnlinks(filepath.Dir(path))
		}
	}
	return nil, nil
}

// queueBusyTimeout is how long a connection to the queue database waits for another's lock before it returns SQLITE_BUSY;
// a variable so a test need not hold a lock for seconds. SQLite waits only when a wait can end: a connection that holds a
// read lock and asks for a write while another holds one is refused at once (sqlite3_busy_handler). No transaction here
// reads before its first write, so that case does not arise; the statements that read and then write (claimWorker) are
// separate autocommit statements, and hold no read lock between them.
var queueBusyTimeout = 5 * time.Second

func openQueueStore(state string, create bool) (*queueStore, error) {
	info, err := lstat(state)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 || !ownedByCurrentUser(info) {
		return nil, errors.New("Unsafe queue state directory")
	}
	path := QueueDatabasePath(state)
	if create {
		if e := createExclusive(path, true); e != nil && !errors.Is(e, os.ErrExist) {
			return nil, e
		}
	}
	if err = queuePrivateFiles(path); err != nil {
		return nil, err
	}
	uriPath, err := sqlitePath(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: uriPath}
	q := u.Query()
	q.Set("mode", "rw")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", queueBusyTimeout.Milliseconds()))
	q.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &queueStore{state: state, path: path, db: db}
	err = ensureQueueSchema(db, create)
	if err == nil && create {
		ensureQueueEndedIndex(db)
	}
	if err == nil {
		var index string
		err = db.QueryRow("SELECT sql FROM sqlite_schema WHERE type='index' AND name='queue_jobs_unfinished'").Scan(&index)
		if err == nil && index != queueUnfinishedIndex {
			err = errors.New("Invalid queue operational index")
		}
	}
	if err == nil {
		var check string
		err = db.QueryRow("PRAGMA quick_check").Scan(&check)
		if err == nil && check != "ok" {
			err = errors.New("Queue database integrity check failed")
		}
	}
	if err == nil {
		rows, e := db.Query("SELECT " + queueColumns + " FROM queue_jobs LIMIT 0")
		if e != nil {
			err = e
		} else {
			err = rows.Close()
		}
	}
	if err == nil {
		var limit, dirty, next, imported int
		var status string
		err = db.QueryRow("SELECT parallel_limit,status,dirty,next_id,imported FROM queue_settings WHERE id=1").Scan(&limit, &status, &dirty, &next, &imported)
		if err == nil && (ValidateLimit(limit) != nil || (status != "Running" && status != "Paused") || (dirty != 0 && dirty != 1) || (imported != 0 && imported != 1) || next < 0) {
			err = errors.New("Invalid persisted queue settings")
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *queueStore) close() { s.db.Close() }
func (s *queueStore) settings() (Object, error) {
	if e := queuePrivateFiles(s.path); e != nil {
		return nil, e
	}
	var limit, dirty, next, imported int
	var status string
	e := s.db.QueryRow("SELECT parallel_limit,status,dirty,next_id,imported FROM queue_settings WHERE id=1").Scan(&limit, &status, &dirty, &next, &imported)
	settings := Object{"parallel_tasks": limit, "status": status, "dirty": dirty, "next_id": next, "imported": imported}
	if e == nil && status == "Paused" {
		if _, err := os.Lstat(restartPausePath(s.state)); err == nil {
			settings["pausedByRestart"] = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return settings, e
}

// restartPausePath marks a pause the daemon chose itself after an unclean
// restart. Callers wait in such a queue; only a pause the operator chose lets
// them run outside it. Any pause or resume removes the mark.
func restartPausePath(state string) string { return filepath.Join(state, "restart-pause") }

// pausedByRestart reports whether a snapshot's default group is paused by an
// unclean restart rather than by the operator.
func pausedByRestart(group Object) bool {
	return group["status"] == "Paused" && group["pausedByRestart"] == true
}
func scanQueueJob(row interface{ Scan(...any) error }) (queueJob, error) {
	var j queueJob
	var task string
	var worker sql.NullString
	e := row.Scan(&j.id, &j.token, &task, &j.attempt, &j.phase, &worker, &j.outcome)
	if e != nil {
		return j, e
	}
	j.task, e = decodeObject([]byte(task))
	if e == nil && worker.Valid {
		j.worker, e = decodeObject([]byte(worker.String))
	}
	return j, e
}

const queueColumns = "id,token,task,attempt,phase,worker,outcome"

// Snapshot scopes. The recent ones order by end time the way their readers do: a
// job that waited long finishes after jobs with higher IDs. They also list every
// finished row with no end time, because its status may disagree with its phase
// and a reader that validates statuses must still see it.
// The scheduler counts only commands, so finished leases must not fill its window.
// Each arm reads an index and the rows are then fetched by ID: filtering the table
// itself would parse the JSON of all history.
const (
	queueOneJob         = " WHERE id=?"
	queueActiveJobs     = " WHERE phase!='done'"
	queueRecentJobs     = queueRecentFirst + queueRecentLast
	queueRecentCommands = queueRecentFirst + " AND json_extract(task,'$.kind') IS NOT 'lease'" + queueRecentLast
	queueRecentFirst    = " WHERE id IN (SELECT id FROM queue_jobs WHERE phase!='done'" +
		" UNION ALL SELECT id FROM queue_jobs WHERE phase='done' AND " + queueEnded + " IS NULL" +
		" UNION ALL SELECT id FROM (SELECT id FROM queue_jobs WHERE phase='done'"
	queueRecentLast = " ORDER BY " + queueEnded + " DESC, id DESC LIMIT ?))"
)

func (s *queueStore) jobs() ([]queueJob, error) {
	return s.readJobs("")
}

// unfinishedJobs retains outcomes until ownership-checked cleanup completes.
func (s *queueStore) unfinishedJobs() ([]queueJob, error) {
	return s.readJobs(queueActiveJobs)
}

func (s *queueStore) readJobs(filter string, args ...any) ([]queueJob, error) {
	if e := queuePrivateFiles(s.path); e != nil {
		return nil, e
	}
	rows, e := s.db.Query("SELECT "+queueColumns+" FROM queue_jobs"+filter+" ORDER BY id", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	jobs := []queueJob{}
	for rows.Next() {
		j, e := scanQueueJob(rows)
		if e != nil {
			return nil, e
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// settledAttempt re-reads j's row. The row is current, and settled reports that
// the same attempt and worker has published its outcome since j was read. A worker
// normally publishes before it exits. One that died first leaves the row unsettled
// until the daemon's wait on it finishes the job.
func (s *queueStore) settledAttempt(j queueJob) (current queueJob, settled bool, err error) {
	current, err = s.job(j.id)
	if err != nil {
		return j, false, err
	}
	same := current.token == j.token && current.attempt == j.attempt && jsonEqual(current.worker, j.worker)
	return current, same && (current.phase == "outcome" || current.phase == "done"), nil
}
func (s *queueStore) job(id int) (queueJob, error) {
	if e := queuePrivateFiles(s.path); e != nil {
		return queueJob{}, e
	}
	return scanQueueJob(s.db.QueryRow("SELECT "+queueColumns+" FROM queue_jobs WHERE id=?", id))
}

// stoppedQueueTasks reads a private copy of a stopped daemon's database, for a
// schema that openQueueStore would migrate. It refuses unfinished work.
func stoppedQueueTasks(ctx context.Context, db *sql.DB, path string) (Object, error) {
	var unfinished int
	if e := db.QueryRowContext(ctx, "SELECT count(*) FROM queue_jobs WHERE phase != 'done'").Scan(&unfinished); e != nil {
		return nil, e
	}
	if unfinished != 0 {
		return nil, errInstallStoppedQueueUnfinished
	}
	store := &queueStore{db: db, path: path}
	snapshot, e := store.snapshot()
	if e != nil {
		return nil, e
	}
	return obj(snapshot["tasks"]), nil
}
func (s *queueStore) snapshot() (Object, error) {
	return s.snapshotOf("")
}
func (s *queueStore) snapshotOf(filter string, args ...any) (Object, error) {
	settings, e := s.settings()
	if e != nil {
		return nil, e
	}
	jobs, e := s.readJobs(filter, args...)
	if e != nil {
		return nil, e
	}
	tasks := Object{}
	for _, j := range jobs {
		tasks[strconv.Itoa(j.id)] = j.task
	}
	return Object{"tasks": tasks, "groups": Object{"default": settings}}, nil
}
func queueJSON(v any) (string, error) { b, e := json.Marshal(v); return string(b), e }
func queueNow() string                { return time.Now().UTC().Format(time.RFC3339Nano) }
func queueResult(code int) any {
	if code == 0 {
		return "Success"
	}
	return Object{"Failed": code}
}

func queueHistoricalNext(state string, next int) (int, error) {
	for _, directory := range []string{"receipts", "cancelled", "resource-runs", "metadata"} {
		entries, e := os.ReadDir(filepath.Join(state, directory))
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return 0, e
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			base := strings.TrimSuffix(entry.Name(), ".json")
			if id, e := strconv.Atoi(base); e == nil && id >= 0 {
				if id == math.MaxInt {
					return 0, errors.New("Queue job ID space exhausted")
				}
				next = max(next, id+1)
			}
			value, e := ReadPrivate(filepath.Join(state, directory, entry.Name()))
			if e != nil {
				return 0, e
			}
			if id, ok := integer(value["task_id"]); ok && id >= 0 {
				if id == math.MaxInt {
					return 0, errors.New("Queue job ID space exhausted")
				}
				next = max(next, id+1)
			}
		}
	}
	return next, nil
}
func (s *queueStore) seedIDs() error {
	v, e := s.settings()
	// Older builds set imported after counting past the Pueue history they copied.
	if e != nil || v["imported"] == 1 {
		return e
	}
	next, _ := integer(v["next_id"])
	next, e = queueHistoricalNext(s.state, next)
	if e != nil {
		return e
	}
	_, e = s.db.Exec("UPDATE queue_settings SET next_id=max(next_id,?) WHERE id=1", next)
	return e
}
