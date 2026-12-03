package jobs

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
)

// r3#6: a runner token control gives out, enrolled or signed in, is a known
// value from then on.
func TestRunnerTokenIsKnown(t *testing.T) {
	e := enroll(t, newServer(t), 1)
	if got := redact.Known.Hide("text " + e.Token); got != "text "+redact.Marker {
		t.Fatalf("an enrolled runner's token is not known: %q", got)
	}
	srv, _, _ := loginEnv(t, filepath.Join(t.TempDir(), "jobs.db"), newClock())
	l := startLogin(t, srv)
	if got := redact.Known.Hide("text " + l.Token); got != "text "+redact.Marker {
		t.Fatalf("a sign-in's token is not known: %q", got)
	}
}

// Codex round 5, #5: a runner's token control accepts is known from then on
// and never forgotten, though control did not mint it in this process (a
// runner enrolled before a restart): its first call teaches control the token.
func TestAcceptedRunnerTokenIsPinned(t *testing.T) {
	srv, q := newServerQ(t)
	// A new token each run: the known values are the process's, so a fixed
	// one would be known already on a second run (-count=2).
	tok := "abr_FAKEbeforeRestart" + queue.NewID("")
	if _, err := q.RegisterRunner(queue.DefaultTeam, "r", nil, 1, queue.HashToken(tok), nil); err != nil {
		t.Fatal(err)
	}
	if got := redact.Known.Hide(tok); got == redact.Marker {
		t.Fatal("known before any call: the test would prove nothing")
	}
	send(t, srv, tok, "POST", "/api/v0/runner/heartbeat", map[string]any{}, nil)
	for i := range 2 * redact.MaxKnownBytes / redact.MaxKnownLen {
		redact.Known.Remember(filler(i))
	}
	if got := redact.Known.Hide(tok); got != redact.Marker {
		t.Fatalf("the accepted token is not known, or was forgotten: %q", got)
	}
}

// filler is a distinct value of MaxKnownLen bytes, i below 17576.
func filler(i int) string {
	return string([]byte{byte('a' + i%26), byte('a' + i/26%26), byte('a' + i/676%26), '0'}) + strings.Repeat("Q", redact.MaxKnownLen-4)
}

// Codex round 4, #5: a sign-in control refuses adds nothing to the known
// values, so a caller with no token cannot grow them.
func TestRefusedLoginRemembersNothing(t *testing.T) {
	srv, _, _ := loginEnv(t, filepath.Join(t.TempDir(), "jobs.db"), newClock())
	for range queue.MaxPendingLogins {
		startLogin(t, srv)
	}
	before := redact.Known.Bytes()
	for range 50 {
		if code := send(t, srv, "", "POST", "/api/v0/runner/login", EnrollRequest{Name: "x", Capacity: 1, Protocol: ProtocolVersion}, nil); code != 429 {
			t.Fatalf("%d, want 429", code)
		}
	}
	if after := redact.Known.Bytes(); after != before {
		t.Fatalf("refused sign-ins added %d bytes", after-before)
	}
}
