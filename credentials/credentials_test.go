package credentials

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A key not set names its variable, and an access with no source is never
// ready: control has none for a plan turn since 0.6.11.
func TestReady(t *testing.T) {
	p := Plug{AccessOpenRouter: Env{Getenv: func(string) string { return "" }}}
	if why := p.Ready(Need{Access: AccessOpenRouter, KeyEnv: "AB_UNSET"}); !strings.Contains(why, "AB_UNSET") {
		t.Fatalf("key not set: %q", why)
	}
	for _, n := range []Need{{Access: "api"}, {Access: AccessSubscription, Harness: "claude"}} {
		if why := p.Ready(n); why == "" {
			t.Fatalf("%+v: an access with no source is ready", n)
		}
	}
}

func TestEnvByName(t *testing.T) {
	e := Env{Getenv: func(k string) string {
		if k == "AB_KEY" {
			return "fake-key"
		}
		return ""
	}}
	p := Plug{AccessOpenRouter: e}
	if v, err := p.Credential(Need{Access: AccessOpenRouter, KeyEnv: "AB_KEY"}); err != nil || v.Token != "fake-key" {
		t.Fatalf("%q %v", v, err)
	}
	for _, name := range []string{"", "AB_UNSET", "1X", "A-B"} {
		if _, err := p.Credential(Need{Access: AccessOpenRouter, KeyEnv: name}); err == nil {
			t.Fatalf("%q gave a key", name)
		}
	}
	// Control adds no credential for a plan turn since 0.6.11: the turn
	// uses its tool's own login on its machine.
	if _, err := p.Credential(Need{Access: AccessSubscription, Harness: "claude"}); err == nil {
		t.Fatal("no source, a credential")
	}
}

// A token file a Connect left before 0.6.11 is listed by its harness and its
// time, read from the folder: never opened, and never removed (keep data).
// A file no one may read (mode 000) is listed all the same. A name that is
// not a harness's is refused.
func TestLeftTokenFileNeverOpened(t *testing.T) {
	dir := t.TempDir()
	s := &Subscriptions{Dir: dir}
	if _, ok := s.Left("claude"); ok {
		t.Fatal("no file, yet one is left")
	}
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	p := filepath.Join(dir, "claude.json")
	if err := os.WriteFile(p, []byte(`{"token":"FAKE-left-token-0123456789"}`), 0o000); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
	l, ok := s.Left("claude")
	if !ok || l.Harness != "claude" || !l.At.Equal(at) {
		t.Fatalf("left %+v %v, want claude at %v", l, ok, at)
	}
	if _, ok := s.Left("../x"); ok {
		t.Fatal("a path as a harness name was listed")
	}
}

// No code of this package removes a token file a Connect left: AgentBus
// keeps it for the person to remove (his call, 2026-12-03, with Connect's
// removal). The only removals are of a key's file and a write's temp file.
func TestNoTokenFileRemoved(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if ok && (sel.Sel.Name == "Remove" || sel.Sel.Name == "RemoveAll") {
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "os" && fn.Name.Name != "RemoveKey" && fn.Name.Name != "writeFile" {
						t.Errorf("%s: %s calls os.%s", name, fn.Name.Name, sel.Sel.Name)
					}
				}
				return true
			})
		}
	}
}

// openers are the calls that read a file's contents.
var openers = map[string]bool{"ReadFile": true, "Open": true, "OpenFile": true, "OpenRoot": true, "OpenInRoot": true}

// No code path of this package opens a stored token file (0.6.11): the only
// function that reads a file's contents is readKey, and it reads only a
// key's file (KeyFile), whose name no token file has. Before the switch,
// read, ownSignin and runOwnArgs opened token files.
func TestOnlyKeyFilesAreOpened(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !openers[sel.Sel.Name] {
					return true
				}
				if fn.Name.Name != "readKey" {
					t.Errorf("%s: %s calls %s: only readKey may open a file of the subscriptions folder", fset.Position(call.Pos()), fn.Name.Name, sel.Sel.Name)
				}
				return true
			})
		}
	}
}
