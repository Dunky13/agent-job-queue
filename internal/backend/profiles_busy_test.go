package backend

import (
	"context"
	"database/sql"
	"net/url"
	"testing"
	"time"
)

// A write that is still committing blocks readers, and the status view reads the history while the controller
// writes it. A reader must wait for the commit to end, not fail with a bare SQLITE_BUSY.
func TestProfileReadWaitsOutALongCommit(t *testing.T) {
	store := fixtureProfileStore(t)
	uriPath, e := sqlitePath(store.path)
	if e != nil {
		t.Fatal(e)
	}
	db, e := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: uriPath}).String())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	conn, e := db.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	if _, e = conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE"); e != nil {
		t.Fatal(e)
	}
	// Longer than the former 250ms wait, far shorter than the current one.
	release := time.AfterFunc(600*time.Millisecond, func() { conn.ExecContext(context.Background(), "COMMIT") })
	defer release.Stop()
	readonly, e := NewProfileStore(store.state, true)
	if e != nil {
		t.Fatalf("opening the history during a commit: %v", e)
	}
	if _, e = readonly.Revision(); e != nil {
		t.Fatalf("reading the history revision during a commit: %v", e)
	}
}
