package backend

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"unicode"

	_ "modernc.org/sqlite"
)

const maxProfileRuns = 4096
const maxProfileEnvelopes = 2048
const maxProfileDecisions = 4096
const maxRegisteredFamilies = 8192
const maxRetainedEnvelopes = 8192

type ProfileStore struct {
	state, path     string
	readonly, empty bool
}
type profileSQL interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

var profileContext = context.Background()

// profileBusyTimeout is how long a store connection waits for another process to finish its write. The controller and
// the daemon write history with fsync, so a commit on a loaded disk outlasts a short wait, and a reader such as the
// status view would fail with a bare SQLITE_BUSY. It matches the queue database.
const profileBusyTimeout = "busy_timeout(5000)"

const profileBaseSchema = `CREATE TABLE runs (token TEXT PRIMARY KEY,family TEXT NOT NULL,variant TEXT NOT NULL,context TEXT NOT NULL,machine TEXT NOT NULL,memory INTEGER NOT NULL,cpu REAL NOT NULL,cpu_seconds REAL NOT NULL,duration REAL NOT NULL,sampled REAL NOT NULL,success INTEGER NOT NULL);
CREATE INDEX runs_profile ON runs(machine,family,variant,sampled);
CREATE TABLE envelopes (machine TEXT NOT NULL,family TEXT NOT NULL,variant TEXT NOT NULL,memory INTEGER NOT NULL,cpu REAL NOT NULL,duration REAL NOT NULL,sampled REAL NOT NULL,PRIMARY KEY(machine,family,variant));
CREATE TABLE floors (machine TEXT PRIMARY KEY,memory INTEGER NOT NULL,cpu REAL NOT NULL,sampled REAL NOT NULL);PRAGMA user_version=1;`
const profileDecisionSchema = `CREATE TABLE IF NOT EXISTS decisions (id INTEGER PRIMARY KEY,token TEXT NOT NULL,mode TEXT NOT NULL,memory INTEGER NOT NULL,cpu REAL NOT NULL,duration REAL,samples INTEGER NOT NULL,confidence TEXT NOT NULL,source TEXT NOT NULL,allowed INTEGER NOT NULL,reason TEXT NOT NULL,sampled REAL NOT NULL);CREATE INDEX IF NOT EXISTS decisions_token ON decisions(token,mode,id DESC);`
const profileLearningSchema = `CREATE TABLE IF NOT EXISTS learning_state (id INTEGER PRIMARY KEY CHECK(id=1),revision INTEGER NOT NULL);INSERT OR IGNORE INTO learning_state VALUES (1,0);
CREATE TABLE IF NOT EXISTS learning_profiles (id TEXT PRIMARY KEY,label TEXT,memory_floor INTEGER,cpu_floor REAL,pinned INTEGER NOT NULL,ignore_legacy INTEGER NOT NULL,updated REAL NOT NULL);
CREATE TABLE IF NOT EXISTS learning_members (family TEXT PRIMARY KEY,profile TEXT NOT NULL,title TEXT,project TEXT,executable TEXT,updated REAL NOT NULL);CREATE INDEX IF NOT EXISTS learning_member_profile ON learning_members(profile);
CREATE TABLE IF NOT EXISTS learning_resets (family TEXT PRIMARY KEY,sampled REAL NOT NULL);
CREATE TABLE IF NOT EXISTS learning_retained (machine TEXT NOT NULL,family TEXT NOT NULL,variant TEXT NOT NULL,memory INTEGER NOT NULL,cpu REAL NOT NULL,duration REAL NOT NULL,sampled REAL NOT NULL,PRIMARY KEY(machine,family,variant));
CREATE TABLE IF NOT EXISTS run_details (token TEXT PRIMARY KEY,features TEXT,created REAL,started REAL,code INTEGER);
CREATE TABLE IF NOT EXISTS learning_pins (profile TEXT NOT NULL,feature TEXT NOT NULL,significant INTEGER NOT NULL,PRIMARY KEY(profile,feature));
CREATE TABLE IF NOT EXISTS host_minutes (minute INTEGER PRIMARY KEY,available_min INTEGER NOT NULL,queue_memory_max INTEGER NOT NULL,busy_max REAL NOT NULL,pressure TEXT NOT NULL,brake INTEGER NOT NULL,occupied_max INTEGER NOT NULL,waiting_max INTEGER NOT NULL,parallel_limit INTEGER NOT NULL,mode TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS runs_family ON runs(family);
CREATE INDEX IF NOT EXISTS envelopes_family ON envelopes(family);
CREATE INDEX IF NOT EXISTS learning_retained_family ON learning_retained(family);`

// profileEvictionQuery picks the oldest family without history. Without the family indexes above it scans three tables
// per member, which took 30 s on a full registry and stalled the controller.
const profileEvictionQuery = `SELECT m.family,m.profile FROM learning_members m JOIN learning_profiles p ON p.id=m.profile WHERE p.pinned=0 AND NOT EXISTS(SELECT 1 FROM runs r WHERE r.family=m.family) AND NOT EXISTS(SELECT 1 FROM envelopes e WHERE e.family=m.family) AND NOT EXISTS(SELECT 1 FROM learning_retained e WHERE e.family=m.family) ORDER BY m.updated,m.family LIMIT 1`

// A week of minutes is what queue advice reads.
const maxHostMinutes = 7 * 24 * 60

// hostMinute is one controller observation, folded into its minute.
type hostMinute struct {
	sampled                  float64
	available, queueMemory   int64
	busy                     float64
	pressure, mode           string
	brake                    bool
	occupied, waiting, limit int
}

// write keeps each minute's least free memory and busiest values.
func (m hostMinute) write(c profileSQL) error {
	minute, brake := int64(m.sampled)/60, 0
	if m.brake {
		brake = 1
	}
	if e := profileExec(c, `INSERT INTO host_minutes VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT(minute) DO UPDATE SET available_min=MIN(available_min,excluded.available_min),queue_memory_max=MAX(queue_memory_max,excluded.queue_memory_max),busy_max=MAX(busy_max,excluded.busy_max),pressure=CASE WHEN pressure='normal' OR excluded.pressure='critical' THEN excluded.pressure ELSE pressure END,brake=MAX(brake,excluded.brake),occupied_max=MAX(occupied_max,excluded.occupied_max),waiting_max=MAX(waiting_max,excluded.waiting_max),parallel_limit=MAX(parallel_limit,excluded.parallel_limit),mode=excluded.mode`, minute, m.available, m.queueMemory, m.busy, m.pressure, brake, m.occupied, m.waiting, m.limit, m.mode); e != nil {
		return e
	}
	return profileExec(c, "DELETE FROM host_minutes WHERE minute<=?", minute-maxHostMinutes)
}

func NewProfileStore(state string, readonly bool) (*ProfileStore, error) {
	s := &ProfileStore{state: state, path: filepath.Join(state, "resource-history.sqlite3"), readonly: readonly}
	if !readonly {
		_, statError := os.Lstat(state)
		if e := os.MkdirAll(state, 0700); e != nil {
			return nil, fmt.Errorf("Cannot safely open resource history")
		}
		// A directory made now is made owner-only on Windows too, which ignores the mode. An existing one is left as it is, so
		// the checks below still refuse a public directory instead of repairing it.
		if os.IsNotExist(statError) {
			if e := protectDirectory(state); e != nil {
				return nil, fmt.Errorf("Cannot safely open resource history")
			}
		}
	}
	info, e := lstat(state)
	if readonly && os.IsNotExist(e) {
		s.empty = true
		return s, nil
	}
	if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("Unsafe resource history directory")
	}
	if !ownedByCurrentUser(info) {
		return nil, fmt.Errorf("Unsafe resource history directory")
	}
	if !readonly {
		if e := createExclusive(s.path, false); e != nil && !os.IsExist(e) {
			return nil, fmt.Errorf("Cannot safely open resource history")
		}
	} else if _, e := os.Lstat(s.path); os.IsNotExist(e) {
		s.empty = true
		return s, nil
	}
	e = s.connection(!readonly, func(c profileSQL) error {
		var version int
		if e := c.QueryRowContext(profileContext, "PRAGMA user_version").Scan(&version); e != nil {
			return e
		}
		if version == 0 && !readonly {
			if _, e := c.ExecContext(profileContext, profileBaseSchema); e != nil {
				return e
			}
		} else if version != 1 {
			return fmt.Errorf("Unsupported resource history schema")
		}
		if !readonly {
			if _, e := c.ExecContext(profileContext, profileDecisionSchema+profileLearningSchema+profileSimilaritySchema+profileClassificationSchema); e != nil {
				return e
			}
		}
		var check string
		if e := c.QueryRowContext(profileContext, "PRAGMA quick_check").Scan(&check); e != nil {
			return e
		}
		if check != "ok" {
			return fmt.Errorf("Resource history integrity check failed")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return s, nil
}
func (s *ProfileStore) checkFiles() error {
	bad, e := inspectPrivateFiles(s.path, lstat, unsafeHistoryFile)
	if e != nil {
		return fmt.Errorf("Resource history is missing")
	}
	if bad != nil {
		// Which file and which property, because the check races the other processes' own journal files.
		return fmt.Errorf("Unsafe resource history file: %s %s", filepath.Base(s.path+bad.suffix), bad.reason)
	}
	return nil
}

// unsafeHistoryFile names the first property besides its link count that makes a history file unsafe, or "".
func unsafeHistoryFile(info os.FileInfo) string {
	switch {
	case !info.Mode().IsRegular():
		return fmt.Sprintf("is not a regular file (mode %v)", info.Mode())
	case !ownedByCurrentUser(info):
		return "is not owned by the current user"
	case info.Mode().Perm()&0077 != 0:
		return fmt.Sprintf("is open to others (mode %v)", info.Mode().Perm())
	}
	return ""
}
func (s *ProfileStore) connection(write bool, fn func(profileSQL) error) error {
	if write && s.readonly {
		return fmt.Errorf("Resource history was opened read-only")
	}
	if s.empty {
		return fmt.Errorf("Resource history is missing")
	}
	if e := s.checkFiles(); e != nil {
		return e
	}
	mode := "ro"
	if write {
		mode = "rw"
	}
	uriPath, e := sqlitePath(s.path)
	if e != nil {
		return fmt.Errorf("Cannot safely access resource history: %w", e)
	}
	u := url.URL{Scheme: "file", Path: uriPath}
	query := u.Query()
	query.Set("mode", mode)
	query.Add("_pragma", profileBusyTimeout)
	u.RawQuery = query.Encode()
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		return fmt.Errorf("Cannot safely access resource history")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	conn, e := db.Conn(profileContext)
	if e != nil {
		return fmt.Errorf("Cannot safely access resource history")
	}
	defer conn.Close()
	if write {
		if _, e = conn.ExecContext(profileContext, "PRAGMA journal_mode=DELETE;PRAGMA synchronous=FULL;BEGIN IMMEDIATE"); e != nil {
			return fmt.Errorf("Cannot safely access resource history: %w", e)
		}
	} else {
		if _, e = conn.ExecContext(profileContext, "PRAGMA query_only=ON;BEGIN"); e != nil {
			return fmt.Errorf("Cannot safely access resource history")
		}
	}
	defer conn.ExecContext(profileContext, "ROLLBACK")
	if e = fn(conn); e != nil {
		return e
	}
	if write {
		_, e = conn.ExecContext(profileContext, "COMMIT")
	}
	return e
}
func profileRows(c profileSQL, query string, args ...any) ([]Object, error) {
	rows, e := c.QueryContext(profileContext, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	names, e := rows.Columns()
	if e != nil {
		return nil, e
	}
	result := []Object{}
	for rows.Next() {
		values := make([]any, len(names))
		pointers := make([]any, len(names))
		for i := range values {
			pointers[i] = &values[i]
		}
		if e := rows.Scan(pointers...); e != nil {
			return nil, e
		}
		row := Object{}
		for i, name := range names {
			row[name] = values[i]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
func profileRow(c profileSQL, query string, args ...any) (Object, error) {
	rows, e := profileRows(c, query, args...)
	if e != nil {
		return nil, e
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}
func profileExec(c profileSQL, query string, args ...any) error {
	_, e := c.ExecContext(profileContext, query, args...)
	return e
}
func hasProfileLearning(c profileSQL) (bool, error) {
	row, e := profileRow(c, "SELECT 1 FROM sqlite_master WHERE type='table' AND name='learning_state'")
	return row != nil, e
}
func profileRevision(c profileSQL) (int, error) {
	has, e := hasProfileLearning(c)
	if e != nil {
		return 0, e
	}
	if !has {
		return 0, nil
	}
	row, e := profileRow(c, "SELECT revision FROM learning_state WHERE id=1")
	if e != nil {
		return 0, e
	}
	revision, ok := integer(row["revision"])
	if !ok || revision < 0 {
		return 0, fmt.Errorf("Invalid learning revision")
	}
	return revision, nil
}
func (s *ProfileStore) Revision() (revision int, e error) {
	if s.empty {
		return 0, nil
	}
	e = s.connection(false, func(c profileSQL) error { var err error; revision, err = profileRevision(c); return err })
	return
}
func (s *ProfileStore) Close() {}
func profileNumber(value any, name string) (float64, error) {
	n, ok := number(value)
	if !ok || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("Invalid resource metric: %s", name)
	}
	return n, nil
}
func profileID(value string) error {
	if !profileHash.MatchString(value) {
		return fmt.Errorf("Invalid workload profile identity")
	}
	return nil
}
func profileText(value any, name string, optional bool, maximum int, basename bool) (any, error) {
	if optional && value == nil {
		return nil, nil
	}
	v, ok := value.(string)
	if !ok || len([]rune(v)) < 1 || len([]rune(v)) > maximum || strings.TrimSpace(v) != v || !profilePrintable(v) || (basename && (strings.ContainsAny(v, "/\\") || v == "." || v == "..")) {
		return nil, fmt.Errorf("Invalid workload %s", name)
	}
	return v, nil
}
func profilePrintable(value string) bool {
	for _, r := range value {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// profileDecisionWrite validates a decision and returns the statement that
// records it, so a caller can write many in one transaction.
func profileDecisionWrite(token, mode string, prediction Object, allowed bool, reason string, sampledAt float64) (func(profileSQL) error, error) {
	if token == "" || (mode != "fixed" && mode != "adaptive") {
		return nil, fmt.Errorf("Invalid resource decision identity or mode")
	}
	if len([]rune(reason)) < 1 || len([]rune(reason)) > 256 || !profilePrintable(reason) || strings.TrimSpace(reason) != reason {
		return nil, fmt.Errorf("Invalid resource decision reason")
	}
	memory, ok := integer(prediction["memoryBytes"])
	samples, good := integer(prediction["samples"])
	if !ok || !good || memory < 0 || samples < 0 {
		return nil, fmt.Errorf("Invalid resource decision memory or sample count")
	}
	cpu, e := profileNumber(prediction["cpuCores"], "cpuCores")
	if e != nil {
		return nil, e
	}
	var duration any
	if prediction["durationSeconds"] != nil {
		duration, e = profileNumber(prediction["durationSeconds"], "durationSeconds")
		if e != nil {
			return nil, e
		}
	}
	confidence, source := text(prediction["confidence"]), text(prediction["source"])
	if confidence == "" {
		confidence = "unknown"
	}
	if source == "" {
		source = "prior"
	}
	if !containsString([]string{"unknown", "low", "medium", "high"}, confidence) || !containsString([]string{"prior", "family", "variant"}, source) {
		return nil, fmt.Errorf("Invalid resource decision confidence or source")
	}
	if sampledAt < 0 || math.IsInf(sampledAt, 0) || math.IsNaN(sampledAt) || sampledAt > resourceNow()+300 {
		return nil, fmt.Errorf("Resource decision timestamp is out of range")
	}
	hashed := profileDigest([]any{"run-v1", token})
	allow := 0
	if allowed {
		allow = 1
	}
	values := []any{int64(memory), cpu, duration, int64(samples), confidence, source, int64(allow), reason}
	return func(c profileSQL) error {
		row, e := profileRow(c, "SELECT memory,cpu,duration,samples,confidence,source,allowed,reason FROM decisions WHERE token=? AND mode=? ORDER BY id DESC LIMIT 1", hashed, mode)
		if e != nil {
			return e
		}
		if row != nil {
			old := []any{row["memory"], row["cpu"], row["duration"], row["samples"], row["confidence"], row["source"], row["allowed"], row["reason"]}
			if reflect.DeepEqual(old, values) {
				return nil
			}
		}
		args := append([]any{hashed, mode}, values...)
		args = append(args, sampledAt)
		if e = profileExec(c, "INSERT INTO decisions (token,mode,memory,cpu,duration,samples,confidence,source,allowed,reason,sampled) VALUES (?,?,?,?,?,?,?,?,?,?,?)", args...); e != nil {
			return e
		}
		return profileExec(c, "DELETE FROM decisions WHERE id IN (SELECT id FROM decisions ORDER BY sampled DESC,id DESC LIMIT -1 OFFSET ?)", maxProfileDecisions)
	}, nil
}
func profileRegistrySlot(c profileSQL) (bool, error) {
	var count int
	if e := c.QueryRowContext(profileContext, "SELECT COUNT(*) FROM learning_members").Scan(&count); e != nil {
		return false, e
	}
	if count < maxRegisteredFamilies {
		return true, nil
	}
	candidate, e := profileRow(c, profileEvictionQuery)
	if e != nil || candidate == nil {
		return false, e
	}
	if e = profileExec(c, "DELETE FROM learning_members WHERE family=?", candidate["family"]); e != nil {
		return false, e
	}
	for _, table := range []string{"learning_similarity", "learning_classification"} {
		if e = profileExec(c, "DELETE FROM "+table+" WHERE family=?", candidate["family"]); e != nil {
			return false, e
		}
	}
	e = profileExec(c, "DELETE FROM learning_profiles WHERE id=? AND NOT EXISTS(SELECT 1 FROM learning_members WHERE profile=?)", candidate["profile"], candidate["profile"])
	return e == nil, e
}
func profileRegister(c profileSQL, family string, description Object, required bool) (Object, error) {
	member, e := profileRow(c, "SELECT * FROM learning_members WHERE family=?", family)
	if e != nil || member != nil {
		return member, e
	}
	slot, e := profileRegistrySlot(c)
	if e != nil {
		return nil, e
	}
	if !slot {
		if required {
			return nil, fmt.Errorf("Learning registry is full; existing operator corrections were preserved")
		}
		return nil, nil
	}
	if description == nil {
		description = Object{}
	}
	id := family
	existing, e := profileRow(c, "SELECT 1 FROM learning_profiles WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	if existing != nil {
		id = profileDigest([]any{"profile-v1", family, token()})
	}
	now := resourceNow()
	if e = profileExec(c, "INSERT INTO learning_profiles VALUES (?,?,NULL,NULL,0,0,?)", id, nil, now); e != nil {
		return nil, e
	}
	if e = profileExec(c, "INSERT INTO learning_members VALUES (?,?,?,?,?,?)", family, id, description["title"], description["project"], description["executable"], now); e != nil {
		return nil, e
	}
	return Object{"family": family, "profile": id, "title": description["title"], "project": description["project"], "executable": description["executable"], "updated": now}, nil
}
func profileDescription(identity, description Object) (Object, error) {
	if description == nil {
		return nil, fmt.Errorf("Invalid safe workload description")
	}
	if !validProfileIdentity(identity) {
		return nil, fmt.Errorf("Invalid workload identity")
	}
	for key := range description {
		if !containsString([]string{"title", "project", "executable", "learningScope", "learningKind", "learningRepository", "learningTool", "learningOperation", "learningFeatures"}, key) {
			return nil, fmt.Errorf("Invalid safe workload description")
		}
	}
	clean := Object{}
	for _, key := range []string{"title", "project", "executable"} {
		maximum := 80
		if key == "title" {
			maximum = 120
		}
		value, e := profileText(description[key], key, true, maximum, key != "title")
		if e != nil {
			return nil, e
		}
		clean[key] = value
	}
	return clean, profileValidateSimilarityDescription(clean, description)
}
func profileDescriptionChanged(prior, clean Object) bool {
	if prior == nil {
		return true
	}
	for _, key := range []string{"title", "project", "executable"} {
		if clean[key] != nil && !reflect.DeepEqual(clean[key], prior[key]) {
			return true
		}
	}
	// A family without a stored classification, or with an unknown repository
	// that is now verified, needs one observation.
	for _, key := range []string{"learningScope", "learningTool", "learningRepository"} {
		if prior[key] == nil && clean[key] != nil {
			return true
		}
	}
	return false
}
func profileObserve(c profileSQL, family string, clean Object) error {
	prior, e := profileMember(c, family)
	if e != nil {
		return e
	}
	if prior == nil {
		prior, e = profileRegister(c, family, clean, false)
		if e != nil || prior == nil {
			return e
		}
	} else if profileDescriptionChanged(prior, clean) {
		for _, key := range []string{"title", "project", "executable"} {
			if clean[key] == nil {
				clean[key] = prior[key]
			}
		}
		if e = profileExec(c, "UPDATE learning_members SET title=?,project=?,executable=?,updated=? WHERE family=?", clean["title"], clean["project"], clean["executable"], resourceNow(), family); e != nil {
			return e
		}
	}
	changed, e := profileRememberSimilarity(c, family, clean)
	if e != nil || !changed {
		return e
	}
	return profileChanged(c)
}
func profileLabel(family string, member Object) string {
	for _, key := range []string{"title", "project", "executable"} {
		if v := text(member[key]); v != "" {
			return v
		}
	}
	return "Workload " + family[:min(12, len(family))]
}
func profileGroupLabel(profile Object, members []Object) string {
	if value := text(profile["label"]); value != "" {
		return value
	}
	var chosen Object
	for _, member := range members {
		if chosen == nil || text(member["family"]) == text(profile["id"]) || (text(chosen["family"]) != text(profile["id"]) && text(member["family"]) < text(chosen["family"])) {
			chosen = member
		}
	}
	return profileLabel(text(chosen["family"]), chosen)
}
