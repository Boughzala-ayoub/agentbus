//go:build integration

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// install.sh puts the release's tools bundle beside the binary's folder, as
// ../libexec/agentbus-tools from it, also when AGENTBUS_INSTALL_DIR is
// relative, and a second install replaces the first bundle whole.
func TestInstallToolsBesideTheBinary(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	fn := func(name string) string {
		i := strings.Index(s, name+"() {")
		j := strings.Index(s[i:], "\n}\n")
		if i < 0 || j < 0 {
			t.Fatalf("install.sh has no %s", name)
		}
		return s[i : i+j+3]
	}
	work, tmp := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	install := func(file string) {
		t.Helper()
		bundle := filepath.Join(tmp, "libexec", "agentbus-tools")
		if err := os.RemoveAll(bundle); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(bundle, "node", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundle, "node", "bin", file), nil, 0o755); err != nil {
			t.Fatal(err)
		}
		script := "set -eu\nversion=0\ntmp=" + tmp + "\n" + fn("say") + fn("install_tools") + `install_tools local/bin`
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "Installed the wall's tools") {
			t.Fatalf("%v: %s", err, out)
		}
	}
	installed := filepath.Join(work, "local", "libexec", "agentbus-tools", "node", "bin")
	install("node")
	if _, err := os.Stat(filepath.Join(installed, "node")); err != nil {
		t.Fatal(err)
	}
	install("node2")
	entries, err := os.ReadDir(installed)
	if err != nil || len(entries) != 1 || entries[0].Name() != "node2" {
		t.Fatalf("after the second install: %v %v", entries, err)
	}
	if left, _ := filepath.Glob(filepath.Join(work, "local", "libexec", ".agentbus-tools*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}
