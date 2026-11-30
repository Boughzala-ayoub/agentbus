package queue

// A running turn's own update (plans/DESIGN_one_writer.md, section 1). One
// writer per copy: control never writes into a copy, and while a turn runs
// there AgentBus writes the folder's changes in only when the agent asks.
//
//   - An Apply into a folder tells every other workspace's turn running on
//     it, by a note: "Your folder changed: N files (...). Call update_files
//     when you are ready." (FolderMoved). Nothing is written into a copy.
//   - The agent's update_files call records an ask here (AskUpdate), with
//     the checkpoint the folder last matched, the merge base. The turn's
//     runner hears it on its attempt's start and heartbeat answers
//     (AttemptUpdate), as it hears a note, and merges at the turn's next
//     main-thread model call, while the agent waits (runner/turnupdate.go).
//   - What the merges did rides on the turn's own end (Result.Updates):
//     control records each as a workspace.updated before the turn's
//     changes, so the next Apply writes only the turn's work against the
//     folder as the merge read it.

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const updateAsksSchema = `
-- A running turn's asks for an update (turnupdate.go): how many, and the
-- checkpoint the folder matched when the first was made.
CREATE TABLE IF NOT EXISTS update_asks (
	team TEXT NOT NULL REFERENCES teams(id),
	turn TEXT NOT NULL,
	asks INTEGER NOT NULL,
	base TEXT NOT NULL,
	PRIMARY KEY (team, turn)
);
`

// UpdateAsk is what a turn's runner hears of its agent's asks: how many it
// made, and the copy checkpoint the folder matched at the first, the first
// merge's base ("" for the copy's base). A later merge of the turn takes the
// earlier one's theirs as its base.
type UpdateAsk struct {
	Asks int    `json:"asks"`
	Base string `json:"base,omitempty"`
}

// ErrNoCopy: the turn runs on the person's own folder, where there is nothing
// to update.
var ErrNoCopy = errors.New("queue: the turn has no copy to update")

// AskUpdate records an ask of the running turn of team with this id, a turn
// job's, for its copy to take in the person's folder. ErrNotFound when no
// such turn runs; ErrNoCopy when it runs on the person's folder;
// ErrNotApplicable when the folder's baseline cannot be found.
func (q *Queue) AskUpdate(team, turn string) error {
	j, err := q.JobByTurn(team, turn)
	if err != nil {
		return err
	}
	if j.Kind != KindTurn || j.State != Running {
		return ErrNotFound
	}
	if !j.Spec.Isolate {
		return ErrNoCopy
	}
	rec, err := q.appliedState(CopyKey(j.Spec.Workspace, j.Session))
	if err != nil {
		return err
	}
	base := folderBaseCheckpoint(rec)
	if base == "" && rec.Mark >= 0 {
		return ErrNotApplicable
	}
	if _, err := q.db.Exec(`INSERT INTO update_asks(team, turn, asks, base) VALUES(?,?,1,?)
		ON CONFLICT(team, turn) DO UPDATE SET asks = asks + 1`, team, turn, base); err != nil {
		return fmt.Errorf("queue: write update ask: %w", err)
	}
	return nil
}

// attemptUpdate is the asks of a turn job's agent, nil when it made none.
func attemptUpdate(tx *sql.Tx, j Job) (*UpdateAsk, error) {
	if j.Kind != KindTurn || j.Turn == "" {
		return nil, nil
	}
	var u UpdateAsk
	err := tx.QueryRow(`SELECT asks, base FROM update_asks WHERE team = ? AND turn = ?`, j.Team, j.Turn).Scan(&u.Asks, &u.Base)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("queue: read update asks: %w", err)
	}
	return &u, nil
}

// AttemptUpdate is the asks of the current attempt's turn (attemptUpdate),
// for its start and heartbeat answers.
func (q *Queue) AttemptUpdate(runnerID, attemptID string, number int) (*UpdateAsk, error) {
	var out *UpdateAsk
	err := q.tx(func(tx *sql.Tx) error {
		_, j, err := current(tx, q.now(), runnerID, attemptID, number)
		if err != nil {
			return err
		}
		out, err = attemptUpdate(tx, j)
		return err
	})
	return out, err
}

// FolderMoved tells the turns running on the folder an apply job j wrote
// into, in every other workspace with a copy, that it changed: a note naming
// how many files and the first few. files are the files it wrote or removed,
// count how many. Nothing is written into any copy.
func (q *Queue) FolderMoved(j Job, files []string, count int) error {
	if count == 0 {
		return nil
	}
	// The folder is the workspace's, as its first turn names it: an apply
	// job names only the workspace.
	ws := CopyKey(j.Spec.Workspace, j.Session)
	first, err := q.firstSpec(j.Team, ws)
	if err != nil || first.FolderRef == "" {
		return err
	}
	rows, err := q.db.Query(`SELECT turn FROM jobs WHERE team = ? AND kind = ? AND state = ? AND COALESCE(turn, '') != ''
		AND json_extract(spec, '$.folder_ref') = ? AND COALESCE(json_extract(spec, '$.machine'), '') = ?
		AND COALESCE(json_extract(spec, '$.isolate'), 0) = 1 AND `+jobWorkspace+` != ?`,
		j.Team, KindTurn, Running, first.FolderRef, first.Machine, string(ws))
	if err != nil {
		return fmt.Errorf("queue: read turns of a folder: %w", err)
	}
	var turns []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read turns of a folder: %w", err)
		}
		turns = append(turns, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: read turns of a folder: %w", err)
	}
	text := folderMovedText(files, count)
	for _, t := range turns {
		if _, err := q.AddNote(j.Team, t, text); err != nil && !errors.Is(err, ErrNotesFull) {
			return err
		}
	}
	return nil
}

// folderMovedText is the note an apply gives the other turns on its folder.
func folderMovedText(files []string, count int) string {
	n := strconv.Itoa(count) + " files"
	if count == 1 {
		n = "1 file"
	}
	shown := files
	if len(shown) > 3 {
		shown = shown[:3]
	}
	list := strings.Join(shown, ", ")
	if count > len(shown) {
		list += ", ..."
	}
	return "Your folder changed: " + n + " (" + list + "). Call update_files when you are ready, to take the changes into your files."
}
