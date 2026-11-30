package queue

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// copyTurn is a running turn in workspace ws's copy of folder ref, or on the
// folder itself when isolate is false.
func copyTurn(t *testing.T, q *Queue, r Runner, ws, ref string, isolate bool) Job {
	j, _ := copyTurnAt(t, q, r, ws, ref, isolate)
	return j
}

// copyTurnAt is copyTurn, with its attempt.
func copyTurnAt(t *testing.T, q *Queue, r Runner, ws, ref string, isolate bool) (Job, Attempt) {
	t.Helper()
	j, _, err := q.Create(DefaultTeam, KindTurn, "k-"+ws, Spec{Harness: "claude", FolderRef: ref,
		Isolate: isolate, Workspace: ids.WorkspaceID(ws), Prompt: "hi"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	return j, a
}

// The agent's asks are counted and heard on its attempt's answers, with the
// merge base read when the first was made. A turn not running, or one on
// the person's own folder, has nothing to update.
func TestAskUpdateIsHeard(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 4)
	queued := job(t, q, "k0")
	if err := q.AskUpdate(DefaultTeam, queued.Turn); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a queued turn: %v, want ErrNotFound", err)
	}
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	if err := q.AskUpdate(DefaultTeam, queued.Turn); !errors.Is(err, ErrNoCopy) {
		t.Fatalf("a turn on the person's folder: %v, want ErrNoCopy", err)
	}
	j, at := copyTurnAt(t, q, r, "w1", "fld_1", true)
	if u, err := q.AttemptUpdate(r.ID, at.ID, at.Number); err != nil || u != nil {
		t.Fatalf("before an ask: %+v, %v", u, err)
	}
	for i := 1; i <= 2; i++ {
		if err := q.AskUpdate(DefaultTeam, j.Turn); err != nil {
			t.Fatal(err)
		}
		if u, err := q.AttemptUpdate(r.ID, at.ID, at.Number); err != nil || u == nil || u.Asks != i || u.Base != "" {
			t.Fatalf("after ask %d: %+v, %v", i, u, err)
		}
	}
}

// An apply tells the turns running in other workspaces' copies of the same
// folder, and only those, with a note naming the files.
func TestFolderMovedNotesOtherCopies(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 8)
	applied := copyTurn(t, q, r, "w1", "fld_1", true)
	other := copyTurn(t, q, r, "w2", "fld_1", true)
	elsewhere := copyTurn(t, q, r, "w3", "fld_2", true)
	direct := copyTurn(t, q, r, "w4", "fld_1", false)
	apply := Job{Team: DefaultTeam, Kind: KindApply, Spec: Spec{Workspace: "w1"}}
	if err := q.FolderMoved(apply, []string{"a.go", "b.go", "c.go", "d.go"}, 4); err != nil {
		t.Fatal(err)
	}
	want := "Your folder changed: 4 files (a.go, b.go, c.go, ...). Call update_files when you are ready, to take the changes into your files."
	if got, _ := q.PendingNotes(DefaultTeam, other.Session); len(got) != 1 || got[0].Text != want {
		t.Fatalf("the other copy's turn got %+v, want %q", got, want)
	}
	for _, j := range []Job{applied, elsewhere, direct} {
		if got, _ := q.PendingNotes(DefaultTeam, j.Session); len(got) != 0 {
			t.Errorf("turn %s of workspace %s got %+v", j.Turn, j.Spec.Workspace, got)
		}
	}
	if got := folderMovedText([]string{"x.go"}, 1); got != "Your folder changed: 1 file (x.go). Call update_files when you are ready, to take the changes into your files." {
		t.Errorf("one file: %q", got)
	}
}
