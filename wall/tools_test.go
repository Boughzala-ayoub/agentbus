package wall

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeBundle makes a tools bundle at a new root, with the wall's node and
// srt's library and CLI in it, puts it where the wall looks beside the
// binary, and locks this platform to it, until the test ends.
func fakeBundle(t *testing.T) string {
	t.Helper()
	root := filepath.Join(realTemp(t), BundleDir)
	for f, mode := range map[string]os.FileMode{
		bundleNode:                           0o755,
		filepath.Join(bundleSrt, "index.js"): 0o644,
		filepath.Join(bundleSrt, "cli.js"):   0o644,
		filepath.Join("node", "LICENSE"):     0o644,
		filepath.Join("srt", "package.json"): 0o644,
	} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), mode); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := Sum(root)
	if err != nil {
		t.Fatal(err)
	}
	was, wasBeside, wasTools := lock, beside, linuxTools
	lock = Lock{Bundle: was.Bundle, Node: was.Node, Srt: was.Srt, Sums: map[string]string{Platform(): sum}}
	beside = func() string { return root }
	linuxTools = false
	t.Cleanup(func() { lock, beside, linuxTools = was, wasBeside, wasTools })
	return root
}

// lookNothing finds nothing, as a PATH with neither srt nor node on it.
func lookNothing(string) (string, error) { return "", exec.ErrNotFound }

// The wall's node and srt are the bundle's when no node and no srt are on
// PATH.
func TestFindUsesTheBundleWithNothingOnPath(t *testing.T) {
	root := fakeBundle(t)
	w, err := Find(lookNothing)
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	want := Wall{Node: filepath.Join(root, "node", "bin", "node"), Lib: filepath.Join(root, bundleSrt, "index.js"),
		Root: root, cli: filepath.Join(root, bundleSrt, "cli.js")}
	if w.Node != want.Node || w.Lib != want.Lib || w.Root != want.Root || w.cli != want.cli || w.Tools != nil {
		t.Fatalf("Find: %+v, want %+v", w, want)
	}
}

// With a bundle there, PATH is not asked for srt or node, even where it has
// both: the wall runs the tools it was tested with. On Linux srt's own tools
// (bwrap, socat, ripgrep) are still found through look.
func TestFindAsksNoPathForSrtOrNodeWithABundle(t *testing.T) {
	root := fakeBundle(t)
	pathDir := realTemp(t)
	for _, f := range []string{"srt", "index.js", "node"} {
		if err := os.WriteFile(filepath.Join(pathDir, f), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var asked []string
	look := func(name string) (string, error) {
		asked = append(asked, name)
		return filepath.Join(pathDir, name), nil
	}
	w, err := Find(look)
	if err != nil || w.Node != filepath.Join(root, bundleNode) || w.Root != root {
		t.Fatalf("Find: %+v %v, want the bundle's node", w, err)
	}
	if len(asked) != 0 {
		t.Fatalf("Find asked PATH for %v", asked)
	}
	withTools(t)
	if w, err = Find(look); err != nil || w.Node != filepath.Join(root, bundleNode) {
		t.Fatalf("Find on Linux: %+v %v", w, err)
	}
	if slices.Contains(asked, Engine) || slices.Contains(asked, "node") {
		t.Fatalf("Find on Linux asked PATH for %v", asked)
	}
}

// A bundle that is not the locked one is refused with the one fixed line,
// and PATH is not tried in its place: a file changed, a file added, a link,
// or no line for this platform in the lock. The probe says the same line.
func TestABundleNotLockedIsRefused(t *testing.T) {
	pathDir := realTemp(t)
	for _, f := range []string{"srt", "index.js", "node"} {
		if err := os.WriteFile(filepath.Join(pathDir, f), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	look := func(name string) (string, error) { return filepath.Join(pathDir, name), nil }
	for name, spoil := range map[string]func(t *testing.T, root string){
		"a file changed": func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, bundleNode), []byte("another node"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a file added": func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "srt", "extra.js"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"an execute bit taken away": func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, bundleNode), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a link": func(t *testing.T, root string) {
			if err := os.Symlink("/bin/sh", filepath.Join(root, "node", "bin", "sh")); err != nil {
				t.Fatal(err)
			}
		},
		"no line for this platform": func(t *testing.T, root string) {
			lock.Sums = map[string]string{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := fakeBundle(t)
			// Found once as locked, so a spoiled bundle is not passed on a
			// sum kept from before.
			if _, err := Find(look); err != nil {
				t.Fatal(err)
			}
			spoil(t, root)
			if w, err := Find(look); err == nil || err.Error() != Mismatch {
				t.Fatalf("Find: %+v %v, want %q", w, err, Mismatch)
			}
			if r := Probe(context.Background(), look, nil); r.Problem != Mismatch || len(r.Levels) != 0 {
				t.Fatalf("Probe: %+v, want %q", r, Mismatch)
			}
		})
	}
}

// No bundle there: srt and node are found on PATH, as before.
func TestFindWithNoBundleLooksOnPath(t *testing.T) {
	fakeBundle(t)
	beside = func() string { return filepath.Join(realTemp(t), BundleDir) }
	pathDir := realTemp(t)
	for _, f := range []string{"srt", "index.js", "node"} {
		if err := os.WriteFile(filepath.Join(pathDir, f), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w, err := Find(func(name string) (string, error) { return filepath.Join(pathDir, name), nil })
	if err != nil || w.Node != filepath.Join(pathDir, "node") || w.Root != "" {
		t.Fatalf("Find: %+v %v", w, err)
	}
	if _, err := Find(lookNothing); err == nil || err.Error() != NotInstalled {
		t.Fatalf("Find with nothing: %v, want %q", err, NotInstalled)
	}
}

// No process in the wall writes to the bundle its node and srt are from:
// what one turn wrote there would run outside the next turn's wall.
func TestCommandDeniesTheBundle(t *testing.T) {
	root := fakeBundle(t)
	w, err := Find(lookNothing)
	if err != nil {
		t.Fatal(err)
	}
	dir := realTemp(t)
	mkdirs(t, dir, "copy")
	args, _, err := w.Command(filepath.Join(dir, "wall"), Spec{Level: Copy, Dir: filepath.Join(dir, "copy")}, []string{"sh"})
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != filepath.Join(root, bundleNode) || args[2] != filepath.Join(root, bundleSrt, "index.js") {
		t.Fatalf("command line %v", args)
	}
	b, err := os.ReadFile(filepath.Join(dir, "wall", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Filesystem struct {
			DenyWrite []string `json:"denyWrite"`
		} `json:"filesystem"`
	}
	if err := json.Unmarshal(b, &set); err != nil || !slices.Contains(set.Filesystem.DenyWrite, root) {
		t.Fatalf("denyWrite %v %v, want %s in it", set.Filesystem.DenyWrite, err, root)
	}
}

// The compiled-in lock names a bundle for each release platform; a lock
// with a line it does not know is refused.
func TestToolsLock(t *testing.T) {
	l, err := ParseLock(lockText)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64"} {
		if !sumShape.MatchString(l.Sums[p]) {
			t.Errorf("tools.lock has no sum for %s", p)
		}
	}
	if l.Srt != Version || l.Bundle < 1 {
		t.Errorf("tools.lock: %+v", l)
	}
	for _, bad := range []string{
		"bundle 1\nnode 22.0.0\nsrt 0.0.83\nwindows_amd64 " + strings.Repeat("a", 64),
		"bundle 1\nnode 22.0.0\nsrt 0.0.83\ndarwin_arm64 abc",
		"bundle 1\nnode 22.0.0\nsrt 0.0.83\nnpm 10.0.0",
		"node 22.0.0\nsrt 0.0.83",
	} {
		if _, err := ParseLock(bad); err == nil {
			t.Errorf("ParseLock(%q) passed", bad)
		}
	}
}
