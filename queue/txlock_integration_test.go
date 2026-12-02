//go:build integration

package queue

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// Two processes on one queue file: a transaction that reads, then writes,
// waits for the other's write instead of failing with SQLITE_BUSY. Before
// every transaction took the write lock at its start, the read held only a
// snapshot, the other side's note committed past it, and the write that
// followed was refused at once, past busy_timeout (CI, 2026-12-02,
// TestXProcNoteAfterACompaction: "write note: database is locked").
func TestTwoOpenersOfOneQueueWaitForEachOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	q1, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q1.Close() })
	withRecord(t, q1)
	j := job(t, q1, "k1")
	q2, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q2.Close() })

	other := make(chan error, 1)
	err = q1.tx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM notes`).Scan(&n); err != nil {
			return err
		}
		// The other opener writes while this transaction is between its
		// read and its write.
		go func() {
			_, err := q2.AddNote(DefaultTeam, j.Turn, "from the other side")
			other <- err
		}()
		time.Sleep(300 * time.Millisecond)
		_, err := tx.Exec(`INSERT INTO notes(team, session, turn, text, created) VALUES(?,?,?,?,?)`,
			DefaultTeam, j.Session, j.Turn, "from this side", 1)
		return err
	})
	if err != nil {
		t.Fatalf("the transaction that read, then wrote: %v", err)
	}
	if err := <-other; err != nil {
		t.Fatalf("the other opener's note: %v", err)
	}
	if got, err := q1.PendingNotes(DefaultTeam, j.Session); err != nil || len(got) != 2 {
		t.Fatalf("pending notes %d %v, want both", len(got), err)
	}
}
