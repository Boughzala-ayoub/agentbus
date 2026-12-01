package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// A turn whose workspace's copy is gone from its runner ends failed, and no
// copy is made in its place under the same id (#197): one made from the
// folder would carry the folder's differences from the old copy as the
// turn's work, and an apply would undo what earlier turns applied. After a
// close removed the copy, the next turn makes a fresh one.
func TestTurnWhoseCopyIsGoneMakesNoCopy(t *testing.T) {
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "one\n")
	control := &settings.RunnerSettings{Permissions: settings.DefaultPolicy(), PermissionsVersion: "v1",
		Instructions: settings.DefaultInstructions}
	const ws = "ws_0123456789abcdef"
	for _, kind := range []string{queue.WorkspaceCopy, queue.WorkspaceWorktree} {
		t.Run(kind, func(t *testing.T) {
			workdir := filepath.Join(t.TempDir(), "copies")
			r := &Runner{cfg: Config{Workdir: workdir, Logf: t.Logf}}
			spec := queue.Spec{Harness: "claude", Folder: folder, Isolate: true, Prompt: "hi", Workspace: ws}
			at := &attempt{settings: control, job: queue.Job{ID: "j2", Kind: queue.KindTurn, Spec: spec,
				Workspace: &queue.Workspace{Kind: kind, Space: ws, DiffFrom: "cp1"}}}
			res := r.prepare(context.Background(), at)
			if res == nil || res.Refused != copyGone {
				t.Fatalf("prepare: %+v, want the turn refused with copyGone", res)
			}
			if at.space != nil || at.ws != nil {
				t.Fatalf("a refused turn holds a copy: %+v %+v", at.space, at.ws)
			}
			if _, err := isolation.LoadID(workdir, ws); err == nil {
				t.Fatal("a copy was made in place of the one that is gone")
			}
			if entries, _ := os.ReadDir(workdir); len(entries) != 0 {
				t.Fatalf("the workdir holds %d entries, want none", len(entries))
			}
		})
	}

	// A copy whose record cannot be read may still hold work: it is never
	// taken as gone, whether the record holds it open or closed, and nothing
	// is made or removed in its place.
	for _, closed := range []bool{false, true} {
		t.Run(fmt.Sprintf("unreadable record, closed %v", closed), func(t *testing.T) {
			workdir := filepath.Join(t.TempDir(), "copies")
			b, _ := isolation.Get(isolation.Copy)
			s, err := b.Open(isolation.Request{ID: ws, Workdir: workdir, Folder: folder})
			if err != nil {
				t.Fatal(err)
			}
			defer isolation.Close(s)
			write(t, filepath.Join(s.Dir, "work.txt"), "unrecorded work\n")
			record := filepath.Join(workdir, ".isolation", ws, "space.json")
			if err := os.WriteFile(record, []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
			r := &Runner{cfg: Config{Workdir: workdir, Logf: t.Logf}}
			spec := queue.Spec{Harness: "claude", Folder: folder, Isolate: true, Prompt: "hi", Workspace: ws}
			at := &attempt{settings: control, job: queue.Job{ID: "j4", Kind: queue.KindTurn, Spec: spec,
				Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws, CopyClosed: closed}}}
			if res := r.prepare(context.Background(), at); res == nil || res.Refused != copyUnread {
				t.Fatalf("prepare: %+v, want the turn refused with copyUnread", res)
			}
			if b, err := os.ReadFile(filepath.Join(s.Dir, "work.txt")); err != nil || string(b) != "unrecorded work\n" {
				t.Fatalf("the copy's work after the refusal: %q %v", b, err)
			}
			if b, _ := os.ReadFile(record); string(b) != "{not json" {
				t.Fatalf("the copy's record was replaced: %q", b)
			}
		})
	}

	// A copy made after a close whose turn's finish control never recorded:
	// the record still says closed, but the copy is there, and the next turn
	// runs in it even when its source folder is gone.
	t.Run("closed, copy there, folder gone", func(t *testing.T) {
		src := filepath.Join(t.TempDir(), "person")
		write(t, filepath.Join(src, "a.txt"), "one\n")
		workdir := filepath.Join(t.TempDir(), "copies")
		b, _ := isolation.Get(isolation.Copy)
		s, err := b.Open(isolation.Request{ID: ws, Workdir: workdir, Folder: src})
		if err != nil {
			t.Fatal(err)
		}
		defer isolation.Close(s)
		write(t, filepath.Join(s.Dir, "work.txt"), "the lost turn's work\n")
		if err := os.RemoveAll(src); err != nil {
			t.Fatal(err)
		}
		r := &Runner{cfg: Config{Workdir: workdir, Logf: t.Logf}}
		spec := queue.Spec{Harness: "claude", Folder: src, Isolate: true, Prompt: "hi", Workspace: ws}
		at := &attempt{settings: control, job: queue.Job{ID: "j5", Kind: queue.KindTurn, Spec: spec,
			Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws, CopyClosed: true}}}
		if res := r.prepare(context.Background(), at); res != nil {
			t.Fatalf("prepare: %+v, want the turn to run in the copy that is there", res)
		}
		if at.space == nil || at.space.Root != s.Root {
			t.Fatalf("the turn runs in %+v, want the copy that is there", at.space)
		}
	})

	t.Run("after a close", func(t *testing.T) {
		workdir := filepath.Join(t.TempDir(), "copies")
		r := &Runner{cfg: Config{Workdir: workdir, Logf: t.Logf}}
		spec := queue.Spec{Harness: "claude", Folder: folder, Isolate: true, Prompt: "hi", Workspace: ws}
		at := &attempt{settings: control, job: queue.Job{ID: "j3", Kind: queue.KindTurn, Spec: spec,
			Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws, CopyClosed: true}}}
		if res := r.prepare(context.Background(), at); res != nil {
			t.Fatalf("prepare after a close: %+v, want a fresh copy", res)
		}
		if at.space == nil {
			t.Fatal("no copy was made after the close")
		}
		defer isolation.Close(at.space)
		if b, err := os.ReadFile(filepath.Join(at.space.Dir, "a.txt")); err != nil || string(b) != "one\n" {
			t.Fatalf("the fresh copy's a.txt: %q %v", b, err)
		}
	})
}
