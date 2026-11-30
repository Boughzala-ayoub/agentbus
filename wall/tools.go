package wall

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// The tools bundle is the wall's own Node.js and srt, pinned, in a folder
// beside the agentbus binary: <folder of the real binary>/../libexec/
// agentbus-tools, where the release tarball and the Homebrew formula put it
// (plans/DESIGN_own_tools.md in the notes). A person installs neither. The
// wall uses the bundle when it is there and never what is on PATH then; a
// bundle that is not the one tools.lock names is refused, never passed over.
// With no bundle there the wall finds srt and node on PATH, as before.
//
// tools.lock is compiled in. It names the bundle's number, the Node.js and
// srt it holds, the Node.js builds it is made from, and per platform the
// SHA-256 of the bundle unpacked (Sum). tools/pack-tools.sh builds the
// bundles from the same file.

//go:embed tools.lock
var lockText string

// BundleDir is the bundle's folder name, in libexec beside the binary.
const BundleDir = "agentbus-tools"

// Mismatch is the one line for a bundle that is not the one this build was
// made with: a file changed, added or taken away, or no bundle for this
// platform in the lock.
const Mismatch = "the tools beside agentbus are not the ones this build was made with: install AgentBus again"

// noRunBundle is the bundle's srt not running.
const noRunBundle = "srt in the tools beside agentbus did not run: install AgentBus again"

// Where in the bundle the wall's parts are.
var (
	bundleNode = filepath.Join("node", "bin", "node")
	bundleSrt  = filepath.Join("srt", "node_modules", "@anthropic-ai", "sandbox-runtime", "dist")
)

// Lock is tools.lock read.
type Lock struct {
	// Bundle is the bundle's own number, not AgentBus's version.
	Bundle int
	// Node and Srt are the versions the bundle holds.
	Node, Srt string
	// Sums are the bundle's Sum per platform, by "<os>_<arch>".
	Sums map[string]string
}

// lock is the compiled-in lock. A test sets its Sums.
var lock = mustLock(lockText)

var (
	platformShape = regexp.MustCompile(`^(darwin|linux)_(amd64|arm64)$`)
	sumShape      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ParseLock reads a lock file. Its lines are "bundle N", "node V", "srt V",
// "source FILE SHA256" (what tools/pack-tools.sh builds from; the wall reads
// none) and "<os>_<arch> SHA256". Blank lines and lines from # are left out.
func ParseLock(text string) (Lock, error) {
	l := Lock{Sums: map[string]string{}}
	for i, line := range strings.Split(text, "\n") {
		if c := strings.IndexByte(line, '#'); c >= 0 {
			line = line[:c]
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		bad := fmt.Errorf("tools.lock line %d: %q", i+1, line)
		switch {
		case f[0] == "bundle" && len(f) == 2:
			n, err := strconv.Atoi(f[1])
			if err != nil || n < 1 {
				return Lock{}, bad
			}
			l.Bundle = n
		case f[0] == "node" && len(f) == 2 && versionShape.MatchString(f[1]):
			l.Node = f[1]
		case f[0] == "srt" && len(f) == 2 && versionShape.MatchString(f[1]):
			l.Srt = f[1]
		case f[0] == "source" && len(f) == 3 && sumShape.MatchString(f[2]):
		case platformShape.MatchString(f[0]) && len(f) == 2 && sumShape.MatchString(f[1]):
			l.Sums[f[0]] = f[1]
		default:
			return Lock{}, bad
		}
	}
	if l.Bundle == 0 || l.Node == "" || l.Srt == "" {
		return Lock{}, errors.New("tools.lock: bundle, node and srt are each needed")
	}
	return l, nil
}

func mustLock(text string) Lock {
	l, err := ParseLock(text)
	if err != nil {
		panic(err)
	}
	// The probe accepts one srt; the bundle must hold that one.
	if l.Srt != Version {
		panic("tools.lock: srt " + l.Srt + ", but the wall is built for " + Version)
	}
	return l
}

// Platform is this build's key in the lock.
func Platform() string { return runtime.GOOS + "_" + runtime.GOARCH }

// beside is where the bundle is looked for: beside the real binary, links
// resolved (Homebrew's bin/agentbus is a link into its Cellar, whose libexec
// is the bundle's). "" when the binary's path is not known. A test sets it.
// The second place, the data folder that a source build fetches into, is
// the next step's (DESIGN_own_tools.md step 2), through FromBundle.
var beside = func() string {
	if selfErr != nil {
		return ""
	}
	exe, err := filepath.EvalSymlinks(self)
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "libexec", BundleDir)
}

// bundled is the wall's parts from the bundle beside the binary: there is
// false when no bundle is there, and err is Mismatch when one is there but
// not the locked one.
func bundled() (w Wall, there bool, err error) {
	root := beside()
	if root == "" {
		return Wall{}, false, nil
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return Wall{}, false, nil
	}
	w, err = FromBundle(root)
	return w, true, err
}

// FromBundle is the wall's parts from the bundle unpacked at root, checked
// against the lock first. Its error is Mismatch.
func FromBundle(root string) (Wall, error) {
	want, ok := lock.Sums[Platform()]
	if !ok {
		return Wall{}, errors.New(Mismatch)
	}
	if got, err := checked(root); err != nil || got != want {
		return Wall{}, errors.New(Mismatch)
	}
	dist := filepath.Join(root, bundleSrt)
	return Wall{
		Node: filepath.Join(root, bundleNode), Lib: filepath.Join(dist, "index.js"),
		cli: filepath.Join(dist, "cli.js"), Root: root,
	}, nil
}

// sums keeps each root's Sum with the print it had then, so a bundle that
// has not changed is hashed once a process, not on every turn.
var sums sync.Map // root -> checkedSum

type checkedSum struct{ print, sum string }

// checked is Sum(root), from sums while root's print is the same.
func checked(root string) (string, error) {
	p, err := mark(root)
	if err != nil {
		return "", err
	}
	if c, ok := sums.Load(root); ok && c.(checkedSum).print == p {
		return c.(checkedSum).sum, nil
	}
	s, err := Sum(root)
	if err != nil {
		return "", err
	}
	sums.Store(root, checkedSum{print: p, sum: s})
	return s, nil
}

// mark is a cheap mark of root's tree: each entry's path, mode, size and
// time, read without following links. Any write in the tree changes it.
func mark(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%v\x00%d\x00%d\n", p, fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Sum is the SHA-256, in hex, of a tools bundle unpacked at root: one line
// per file, in WalkDir's order (by name), "f PATH SHA256", with "x" in place
// of "f" when any execute bit is set; PATH is from root with forward
// slashes. Folders add no line: an archiver may leave an empty one out, and
// one holds nothing that runs. Only folders and files are allowed: a link or
// any other kind is an error, so a bundle points at nothing outside itself. tools/pack-tools.sh computes the lock's sums with
// it (go run ./tools/toolsum).
func Sum(root string) (string, error) {
	fi, err := os.Lstat(root)
	if err != nil || !fi.IsDir() {
		return "", errors.New("wall: the tools folder is not a folder")
	}
	h := sha256.New()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch t := d.Type(); {
		case t.IsDir():
		case t.IsRegular():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			kind := "f"
			if fi.Mode().Perm()&0o111 != 0 {
				kind = "x"
			}
			s, err := fileSum(p)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s %s %s\n", kind, rel, s)
		default:
			return errors.New("wall: the tools folder holds a link or a special file")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileSum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
