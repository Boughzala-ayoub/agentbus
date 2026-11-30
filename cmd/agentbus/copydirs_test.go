package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/wall"
)

// New copies go beside the data folder, never in it, so a Copy turn's wall
// denies the data folder whole; the folders earlier builds made copies in
// are still read, so an open copy is found where it is and never moved.
func TestCopyDirsBesideTheDataFolder(t *testing.T) {
	home := filepath.Join(t.TempDir(), "agentbus")
	workdir, old := copyDirs(home + "/")
	if workdir != home+"-copies" {
		t.Fatalf("new copies go to %s, want %s-copies", workdir, home)
	}
	if strings.HasPrefix(workdir, home+"/") {
		t.Fatalf("new copies %s are inside the data folder %s", workdir, home)
	}
	want := []string{filepath.Join(home, "sessions"), filepath.Join(home, "worktrees")}
	if len(old) != 2 || old[0] != want[0] || old[1] != want[1] {
		t.Fatalf("older copy folders %q, want %q", old, want)
	}
}

// Sessions' homes an earlier build kept in the data folder move beside the
// copies once, with what is in them: the wall hides the data folder whole, so
// a home left there could not be used (found in review 2026-11-30). A start
// with nothing to move, or with homes there already, moves nothing.
func TestMoveHomes(t *testing.T) {
	home := t.TempDir()
	quiet := func(string, ...any) {}
	// Made at start, before any turn could make it, or a link in its place.
	if got := moveHomes(home, quiet); got != filepath.Join(home+copiesSuffix, ".homes") {
		t.Fatalf("homes %q, want beside the copies", got)
	} else if fi, err := os.Lstat(got); err != nil || !fi.IsDir() {
		t.Fatalf("the homes folder was not made at start: %v", err)
	}
	if err := os.Remove(filepath.Join(home+copiesSuffix, ".homes")); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(home, "homes", "s_a")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, ".gitconfig"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	homes := moveHomes(home, quiet)
	if b, err := os.ReadFile(filepath.Join(homes, "s_a", ".gitconfig")); err != nil || string(b) != "kept" {
		t.Fatalf("the session's home did not move: %q %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(home, "homes")); !os.IsNotExist(err) {
		t.Fatalf("the old homes are still in the data folder: %v", err)
	}
	// A link where the homes go, as a turn of an earlier build could make, is
	// replaced by a folder; what it points to is left as it was.
	if err := os.RemoveAll(homes); err != nil {
		t.Fatal(err)
	}
	theirs := t.TempDir()
	if err := os.Symlink(theirs, homes); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, ".gitconfig"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	moveHomes(home, quiet)
	if fi, err := os.Lstat(homes); err != nil || !fi.IsDir() {
		t.Fatalf("the link where the homes go was not replaced by a folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(homes, "s_a")); err != nil {
		t.Fatalf("the old homes were not moved past the link: %v", err)
	}
	if entries, _ := os.ReadDir(theirs); len(entries) != 0 {
		t.Fatalf("homes were written through the link: %v", entries)
	}
	// Homes in both places: the ones beside the copies are never replaced.
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	moveHomes(home, quiet)
	if _, err := os.Stat(filepath.Join(homes, "s_a", ".gitconfig")); err != nil {
		t.Fatalf("the homes beside the copies were replaced: %v", err)
	}
}

// A copy the settings upgrade of an earlier build made beside the data
// folder, whole or .partial, is moved into it: it holds the token, and a Copy
// turn's wall hides the data folder whole, never what is beside it (found in
// review 2026-11-30). Other folders beside it stay. A turn can write beside
// it: a folder it plants read-only is moved all the same, and a link is left,
// so neither stops the start. A name taken inside stops it, naming both.
func TestMoveCopiesIn(t *testing.T) {
	parent := t.TempDir()
	home := filepath.Join(parent, "agentbus")
	put := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("owner-token"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(home, "token"))
	moved := []string{"agentbus-2026-11-12-before-settings-db", "agentbus-2026-11-13-before-settings-db.partial", "agentbus-2026-11-14-before-settings-db"}
	others := []string{"agentbus-copies", "agentbus-notes-before-settings-db", "other-2026-11-12-before-settings-db"}
	for _, name := range append(append([]string{}, moved...), others...) {
		put(filepath.Join(parent, name, "token"))
	}
	if err := os.Chmod(filepath.Join(parent, moved[2]), 0o500); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "agentbus-2026-11-15-before-settings-db")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if err := moveCopiesIn(home); err != nil {
		t.Fatal(err)
	}
	for _, name := range moved {
		if _, err := os.Stat(filepath.Join(home, name, "token")); err != nil {
			t.Errorf("%s was not moved in: %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(parent, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still beside the data folder: %v", name, err)
		}
	}
	for _, name := range others {
		if _, err := os.Stat(filepath.Join(parent, name, "token")); err != nil {
			t.Errorf("%s was moved: %v", name, err)
		}
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was moved: %v", err)
	}
	again := filepath.Join(parent, moved[0])
	put(filepath.Join(again, "token"))
	if err := moveCopiesIn(home); err == nil || !strings.Contains(err.Error(), again) {
		t.Fatalf("a copy whose name is taken inside: %v, want an error naming %s", err, again)
	}
}

// A wall refused for a copy in the data folder says what to do, in fixed
// words; any other refusal keeps its own.
func TestWallErrorNamesACopyInTheDataFolder(t *testing.T) {
	if got := wallError(fmt.Errorf("built: %w", wall.ErrInData)).Error(); !strings.Contains(got, "close the session and start a new one") {
		t.Errorf("a copy in the data folder: %q", got)
	}
	if got := wallError(errors.New("anything")).Error(); got != "its settings could not be written" {
		t.Errorf("another refusal: %q", got)
	}
}
