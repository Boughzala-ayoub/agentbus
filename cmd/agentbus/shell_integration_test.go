//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	engine "github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A shell turn runs its own line and nothing else. Continuing a session with
// an earlier turn on another harness, the engine once handed it the earlier
// conversation as context (review P1, 2026-11-28: the shell ran an earlier
// prompt as commands and exited 2). A turn with no model now takes no part in
// the conversation (continuity none): it reads none, and the session's next
// turn continues from the turn before it, so a person's "!" line between two
// turns of an agent leaves its replay as it was.
func TestShellTurnRunsOnlyItsOwnPrompt(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, launch, folder, data := realTemp(t), realTemp(t), realTemp(t), realTemp(t)
	environ := []string{"PATH=/usr/bin:/bin", "HOME=" + home, launchDirEnv + "=" + launch}
	getenv := func(k string) string { return "" }
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787",
		Wire:     runWire(getenv, func() []string { return environ }, func(string) (string, error) { return self, nil }),
		Settings: settings.NewFiles(data), Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	first, err := eng.Start(engine.Request{Harness: "claude", NewSession: "s1", Turn: "t_1", Folder: folder,
		Prompt: "echo from-the-earlier-turn; exit 7"})
	if err != nil {
		t.Fatal(err)
	}
	<-first.Done()
	tn, err := eng.Start(engine.Request{Session: "s1", Turn: "t_2", Harness: "shell", Access: "none", Prompt: "echo only-this"})
	if err != nil {
		t.Fatal(err)
	}
	end := tn.Ended()
	if end.ExitCode != 0 || end.Output != "only-this\n" {
		t.Fatalf("the shell turn ran more than its own line: exit %d, output %q", end.ExitCode, end.Output)
	}
	recs, err := st.After(0, store.Filter{Turn: "t_2"}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var started, runStarted, ended *event.Event
	for _, r := range recs {
		var ev event.Event
		if json.Unmarshal(r.Data, &ev) != nil {
			continue
		}
		switch ev.Kind {
		case event.TurnStarted:
			started = &ev
		case event.RunStarted:
			runStarted = &ev
		case event.RunEnded:
			ended = &ev
		}
	}
	if started == nil || runStarted == nil || ended == nil {
		t.Fatalf("the shell turn's record: %+v %+v %+v", started, runStarted, ended)
	}
	if started.Context != "" || started.Continuity != engine.ByNone || runStarted.Continuity != engine.ByNone {
		t.Fatalf("the shell turn took part in the conversation: context %q, continuity %q and %q",
			started.Context, started.Continuity, runStarted.Continuity)
	}
	// Its output is on the record, where a screen reads it.
	if ended.Output != "only-this\n" || ended.OutputBytes != int64(len("only-this\n")) {
		t.Fatalf("the shell turn's run.ended output: %q %d", ended.Output, ended.OutputBytes)
	}
	// The session's next turn continues from the turn before it.
	c, err := st.Continuation("s1")
	if err != nil {
		t.Fatal(err)
	}
	if c.Harness != "claude" || !c.Ran {
		t.Fatalf("the session's continuation after a shell turn: %+v", c)
	}
	if h, err := st.SessionHarness("s1"); err != nil || h != "claude" {
		t.Fatalf("the session's agent after a shell turn: %q %v", h, err)
	}
	turns, err := st.SessionTurns("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0] != "t_1" {
		t.Fatalf("the turns own replay chains: %v", turns)
	}
	// The list carries how much it wrote; the single turn, what.
	list, err := st.Turns(store.TurnQuery{Session: "s1", Turn: "t_2", Limit: 1})
	if err != nil || len(list.Turns) != 1 || list.Turns[0].OutputBytes != int64(len("only-this\n")) {
		t.Fatalf("the shell turn as the API lists it: %+v %v", list, err)
	}
	if out, err := st.TurnOutput("s1", "t_2"); err != nil || out != "only-this\n" {
		t.Fatalf("the shell turn's output: %q %v", out, err)
	}
}

// A session whose only turns had no model has not run: its next turn on an
// agent is its first, with no conversation to continue.
func TestShellTurnsAloneLeaveASessionUnrun(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, launch, folder, data := realTemp(t), realTemp(t), realTemp(t), realTemp(t)
	environ := []string{"PATH=/usr/bin:/bin", "HOME=" + home, launchDirEnv + "=" + launch}
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787",
		Wire:     runWire(func(string) string { return "" }, func() []string { return environ }, func(string) (string, error) { return self, nil }),
		Settings: settings.NewFiles(data), Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	tn, err := eng.Start(engine.Request{Harness: "shell", Access: "none", NewSession: "s1", Turn: "t_1", Folder: folder, Prompt: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	<-tn.Done()
	c, err := st.Continuation("s1")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Known || c.Ran || c.Harness != "" {
		t.Fatalf("a session with only a shell turn: %+v", c)
	}
}

// A shell turn's end is the end of all it started: a process its line left
// running is ended with it, as a command AgentBus ran always was (review P2,
// 2026-11-28: a descendant wrote a file after its shell turn had ended).
func TestShellTurnEndsWhatItStarted(t *testing.T) {
	launch, folder, data := realTemp(t), realTemp(t), realTemp(t)
	environ := []string{"PATH=/usr/bin:/bin", "HOME=" + realTemp(t), launchDirEnv + "=" + launch}
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787", RunGrace: time.Second,
		Wire:     runWire(func(string) string { return "" }, func() []string { return environ }, nil),
		Settings: settings.NewFiles(data), Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.StopAll)
	late := filepath.Join(folder, "late.txt")
	tn, err := eng.Start(engine.Request{Harness: "shell", Access: "none", NewSession: "s1", Turn: "t_1", Folder: folder,
		Prompt: "(sleep 2; echo late > late.txt) >/dev/null 2>&1 & echo started"})
	if err != nil {
		t.Fatal(err)
	}
	if end := tn.Ended(); end.ExitCode != 0 || end.Output != "started\n" {
		t.Fatalf("the shell turn: exit %d, output %q", end.ExitCode, end.Output)
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(late); err == nil {
		t.Fatal("a process the shell turn left running wrote after the turn ended")
	}
}
