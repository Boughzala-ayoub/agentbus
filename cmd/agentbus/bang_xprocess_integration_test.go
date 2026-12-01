//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A person's "!" line, across processes, control and a separate runner, in
// Copy: the main token sends agent shell to a session that already has an
// agent's turn. It is a turn of that same session, in that session's copy: it
// sees the agent's edit, what it writes is the workspace's work to review and
// apply (and not yet in the person's folder), and its output and exit code are
// on its turn in control's record. The session's next agent turn runs after it.
// An agent's turn token gets none of this: asked for in another session, its
// shell turn is refused.
func TestXProcPersonsLineRunsInTheSessionsCopy(t *testing.T) {
	t.Setenv("AB_TEST_OR_KEY", "test-key-value-bang")
	folder, other := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	x := startServer(t)
	code, raw := x.post("/api/v0/agents", map[string]any{"name": "GLM", "harness": "opencode",
		"access": "openrouter", "model": "z-ai/glm-5.3-flash", "key_env": "AB_TEST_OR_KEY"})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("create the opencode agent: %d %s", code, raw)
	}
	// The agent's turn edits a.txt, and asks for a shell turn in a session
	// of another workspace, as a person's "!" would be sent.
	target := filepath.Join(t.TempDir(), "target-session")
	postOut := filepath.Join(t.TempDir(), "post-out")
	x.setAgentEnv("AGENTBUS_FAKE_WRITE=a.txt=by the agent\n",
		`AGENTBUS_FAKE_POST=/api/v0/turns {"session":"@session@","agent":"shell","prompt":"echo from-an-agent > agent.txt"}`,
		"AGENTBUS_FAKE_POST_SESSION="+target, "AGENTBUS_FAKE_POST_OUT="+postOut)
	x.addRunner("far", folder, other)
	x.waitFolders(2)
	newSession := func(path string) (ws, sess string) {
		t.Helper()
		var f xFolder
		for _, c := range x.folders() {
			if c.Name == filepath.Base(path) {
				f = c
			}
		}
		code, raw := x.post("/api/v0/workspaces", map[string]any{"machine": f.Machine, "folder_ref": f.Ref, "sandbox": true})
		var w struct {
			Workspace string `json:"workspace"`
		}
		if code != 201 || json.Unmarshal(raw, &w) != nil {
			t.Fatalf("workspace: %d %s", code, raw)
		}
		code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": w.Workspace})
		var s struct {
			Session string `json:"session"`
		}
		if code != 201 || json.Unmarshal(raw, &s) != nil {
			t.Fatalf("session: %d %s", code, raw)
		}
		return w.Workspace, s.Session
	}
	ws, sess := newSession(folder)
	_, elsewhere := newSession(other)
	if err := os.WriteFile(target, []byte(elsewhere), 0o644); err != nil {
		t.Fatal(err)
	}
	type turnView struct {
		Turn struct {
			Session     string `json:"session"`
			State       string `json:"state"`
			Agent       string `json:"agent"`
			ExitCode    *int   `json:"exit_code"`
			Output      string `json:"output"`
			OutputBytes int64  `json:"output_bytes"`
		} `json:"turn"`
	}
	ended := func(id string) turnView {
		t.Helper()
		var v turnView
		// A Copy turn waits for the runner's first wall probe, then starts
		// in the wall's stand-in: more than waitFor's five seconds.
		waitForN(t, "turn "+id+" to end", 30*time.Second, func() bool {
			code, raw := x.get("/api/v0/turns/" + id)
			v = turnView{}
			return code == 200 && json.Unmarshal(raw, &v) == nil &&
				(v.Turn.State == "finished" || v.Turn.State == "failed" || v.Turn.State == "stopped")
		})
		return v
	}
	code, first := x.startTurnX(map[string]any{"session": sess, "agent": ag.ID, "prompt": "edit"})
	if code != http.StatusAccepted {
		t.Fatalf("the agent's turn: %d %+v", code, first)
	}
	if v := ended(first.Turn); v.Turn.State != "finished" {
		t.Fatalf("the agent's turn: %+v", v)
	}
	// The agent's turn token could not start a shell turn in another session.
	b, err := os.ReadFile(postOut)
	if err != nil {
		t.Fatalf("the agent's POST left no answer: %v", err)
	}
	if status, _, _ := strings.Cut(string(b), " "); status != "403" {
		t.Fatalf("an agent's shell turn in another session: %s", b)
	}
	code, raw = x.get("/api/v0/turns?session=" + elsewhere)
	if code != 200 || strings.Contains(string(raw), `"agent":"shell"`) {
		t.Fatalf("the other session got a turn: %d %s", code, raw)
	}

	// The person's line, in the same session, with the main token.
	line := `cat a.txt; echo "agentbus vars: $(env | grep -c '^AGENTBUS_')"; echo made > b.txt`
	code, bang := x.startTurnX(map[string]any{"session": sess, "agent": "shell", "prompt": line})
	if code != http.StatusAccepted || bang.Session != sess || bang.State != "queued" {
		t.Fatalf("the person's line: %d %+v", code, bang)
	}
	v := ended(bang.Turn)
	if v.Turn.State != "finished" || v.Turn.Session != sess || v.Turn.Agent != "shell" || v.Turn.ExitCode == nil || *v.Turn.ExitCode != 0 {
		t.Fatalf("the person's line's turn: %+v", v)
	}
	// It ran in the session's copy, after the agent's edit, with no AgentBus
	// variable; its output is on the record.
	if !strings.Contains(v.Turn.Output, "by the agent") || !strings.Contains(v.Turn.Output, "agentbus vars: 0") ||
		v.Turn.OutputBytes != int64(len(v.Turn.Output)) {
		t.Fatalf("the person's line's output: %+v", v)
	}
	// What it wrote is the workspace's work, beside the agent's, and not in
	// the person's folder until an apply.
	code, raw = x.get("/api/v0/workspaces/" + ws + "/changes?fresh=true")
	if code != 200 || !strings.Contains(string(raw), "b.txt") || !strings.Contains(string(raw), "a.txt") {
		t.Fatalf("the workspace's changes: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(folder, "b.txt")); err == nil {
		t.Fatal("the line wrote the person's folder, not the copy")
	}
	// The session goes on with its agent after the line.
	code, next := x.startTurnX(map[string]any{"session": sess, "agent": ag.ID, "prompt": "go on"})
	if code != http.StatusAccepted {
		t.Fatalf("the next turn: %d %+v", code, next)
	}
	if v := ended(next.Turn); v.Turn.State != "finished" {
		t.Fatalf("the agent's turn after the line: %+v", v)
	}
	// The session's row names its agent, not the shell.
	code, raw = x.get("/api/v0/sessions")
	var rows struct {
		Sessions []struct {
			ID         string `json:"id"`
			Agent      string `json:"agent"`
			FirstAgent string `json:"first_agent"`
		} `json:"sessions"`
	}
	if code != 200 || json.Unmarshal(raw, &rows) != nil {
		t.Fatalf("sessions: %d %s", code, raw)
	}
	for _, s := range rows.Sessions {
		if s.ID == sess && (s.Agent != "opencode" || s.FirstAgent != "opencode") {
			t.Fatalf("the session's row after a line: %+v", s)
		}
	}

	// A line first, in a session with no turn yet: the agent's turn after it
	// is still the session's first, and starts.
	code, first2 := x.startTurnX(map[string]any{"session": elsewhere, "agent": "shell", "prompt": "echo first > first.txt"})
	if code != http.StatusAccepted {
		t.Fatalf("a line first: %d %+v", code, first2)
	}
	if v := ended(first2.Turn); v.Turn.State != "finished" {
		t.Fatalf("a line first: %+v", v)
	}
	code, after := x.startTurnX(map[string]any{"session": elsewhere, "agent": ag.ID, "prompt": "after the line"})
	if code != http.StatusAccepted {
		t.Fatalf("the agent's turn after a first line: %d %+v", code, after)
	}
	if v := ended(after.Turn); v.Turn.State != "finished" {
		t.Fatalf("the agent's turn after a first line: %+v", v)
	}
}
