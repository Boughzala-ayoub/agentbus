package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// outboxWorld is a runner's store, outbox and finishes on disk, which a
// runner and the one after it share, as the runners of one machine do.
type outboxWorld struct {
	st               *store.Store
	outbox, finishes string
	now              time.Time
}

func newOutboxWorld(t *testing.T) *outboxWorld {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &outboxWorld{st: st, outbox: t.TempDir(), finishes: t.TempDir(), now: time.Now().UTC()}
}

// record writes the turn's events to the runner's own store.
func (w *outboxWorld) record(t *testing.T, ids ...string) {
	t.Helper()
	for _, id := range ids {
		e := event.Event{ID: id, Kind: event.ModelResponded, Exchange: "x-" + id, Time: w.now, Session: "s1", Turn: "t_1"}
		if _, _, err := w.st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
}

func (w *outboxWorld) runner(t *testing.T, control http.Handler, settled func(string, string) bool) *Runner {
	t.Helper()
	srv := httptest.NewServer(control)
	t.Cleanup(srv.Close)
	return &Runner{cfg: Config{Queue: srv.URL, Store: w.st, Forward: true, NoSecrets: true, Finishes: w.finishes, Outbox: w.outbox,
		Settled: settled, Logf: t.Logf}, short: srv.Client(), token: "tok", heartbeat: time.Hour, attempts: map[string]*attempt{}}
}

// ownAttempt is the own-login turn t_1's attempt on r, as work starts it.
func ownAttempt(r *Runner) *attempt {
	at := &attempt{r: r, session: "s1", cancel: make(chan struct{}), stale: make(chan struct{})}
	at.job = queue.Job{ID: "job_1", Kind: queue.KindTurn, Turn: "t_1", Session: "s1"}
	at.a.ID, at.a.Number, at.a.OwnLogin = "att_1", 1, true
	return at
}

func (w *outboxWorld) entries(t *testing.T) int {
	t.Helper()
	d, _ := os.ReadDir(w.outbox)
	return len(d)
}

// A runner stopped mid-turn, before its finish was saved, with control away:
// the calls its gateway recorded are in its store only. The next runner of
// the machine sends them when it starts, and the attempt leaves the outbox
// (review t_ad2720335c4db144 P1: only a saved finish was sent again, so
// these calls never reached control).
func TestOutboxSendsARunnersCallsAfterItStoppedMidTurn(t *testing.T) {
	w := newOutboxWorld(t)
	first := w.runner(t, http.NotFoundHandler(), nil)
	at := ownAttempt(first)
	first.registerAttempt(at)
	first.openOutbox(at)
	w.record(t, "call-1", "call-2")
	// Control is away: the live forward is not taken, and the runner is
	// gone with no end kept.
	at.forward(context.Background(), "s1", false)

	control := &fakeControl{events: map[string]bool{}}
	second := w.runner(t, control, nil)
	second.drainOutbox(context.Background())
	control.mu.Lock()
	got := len(control.events)
	control.mu.Unlock()
	if got != 2 {
		t.Fatalf("control got %d of the stopped runner's 2 calls", got)
	}
	if n := w.entries(t); n != 0 {
		t.Fatalf("%d attempts still in the outbox", n)
	}
}

// A call that outlasts the settle's time limit still reaches control: the
// limit only marks the turn unsettled, and the attempt stays in the outbox
// until the call is recorded and sent (review t_ad2720335c4db144 P1: its
// events arrived after the last forward, and control missed the call).
func TestOutboxSendsACallThatOutlastedTheSettle(t *testing.T) {
	w := newOutboxWorld(t)
	var settled atomic.Bool
	control := &fakeControl{events: map[string]bool{}}
	r := w.runner(t, control, func(string, string) bool { return settled.Load() })
	at := ownAttempt(r)
	r.registerAttempt(at)
	r.openOutbox(at)
	w.record(t, "call-1")
	// The turn's end: its record goes, control has it, the work is done.
	if took, _ := at.forward(context.Background(), "s1", true); !took {
		t.Fatal("the turn's record was not taken")
	}
	r.endOutbox(context.Background(), at)
	r.unregisterAttempt(at)
	if n := w.entries(t); n != 1 {
		t.Fatalf("%d attempts in the outbox while a call is still open, want 1", n)
	}
	// The call that outlasted the settle is recorded now.
	w.record(t, "late-call")
	settled.Store(true)
	r.drainOutbox(context.Background())
	control.mu.Lock()
	late := control.events["late-call"]
	control.mu.Unlock()
	if !late {
		t.Fatal("the call that outlasted the settle never reached control")
	}
	if n := w.entries(t); n != 0 {
		t.Fatalf("%d attempts still in the outbox", n)
	}
}

// The cursor moves only when control took a batch: what control took is not
// sent again by the next runner, and what it did not take is.
func TestOutboxCursorMovesOnlyOnWhatControlTook(t *testing.T) {
	w := newOutboxWorld(t)
	control := &fakeControl{events: map[string]bool{}}
	first := w.runner(t, control, nil)
	at := ownAttempt(first)
	first.registerAttempt(at)
	first.openOutbox(at)
	w.record(t, "taken")
	at.forward(context.Background(), "s1", false)

	w.record(t, "not-taken")
	next := &fakeControl{events: map[string]bool{}}
	second := w.runner(t, next, nil)
	second.drainOutbox(context.Background())
	next.mu.Lock()
	defer next.mu.Unlock()
	if next.events["taken"] || !next.events["not-taken"] || len(next.events) != 1 {
		t.Fatalf("the next runner sent %v, want only what control had not taken", next.events)
	}
}

// An attempt this runner works on sends its own record, and one whose end is
// kept sends it with the end (pending.go): the drain leaves both alone.
func TestOutboxLeavesLiveAndKeptAttempts(t *testing.T) {
	w := newOutboxWorld(t)
	control := &fakeControl{events: map[string]bool{}}
	r := w.runner(t, control, nil)
	at := ownAttempt(r)
	r.registerAttempt(at)
	r.openOutbox(at)
	w.record(t, "call-1")
	r.drainOutbox(context.Background())
	if len(control.events) != 0 || w.entries(t) != 1 {
		t.Fatalf("the drain sent a live attempt's record: %v", control.events)
	}
	r.unregisterAttempt(at)
	r.keep(at, queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
	r.drainOutbox(context.Background())
	if len(control.events) != 0 || w.entries(t) != 1 {
		t.Fatalf("the drain sent a kept attempt's record: %v", control.events)
	}
}

// Only control's answer lets an attempt leave the outbox: a refused batch is
// one, the runner's own store failing to read is not (CodeRabbit,
// 2026-12-03: a local read error dropped the entry as a refusal).
func TestOutboxLeavesOnlyOnControlsAnswer(t *testing.T) {
	w := newOutboxWorld(t)
	first := w.runner(t, http.NotFoundHandler(), nil)
	at := ownAttempt(first)
	first.registerAttempt(at)
	first.openOutbox(at)
	w.record(t, "call-1")

	// The next runner's store cannot be read.
	broken, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	broken.Close()
	control := &fakeControl{events: map[string]bool{}}
	second := w.runner(t, control, nil)
	second.cfg.Store = broken
	second.drainOutbox(context.Background())
	if n := w.entries(t); n != 1 {
		t.Fatalf("%d attempts in the outbox after the store failed to read, want 1", n)
	}

	// Control refuses the batch: its answer, so the attempt leaves.
	refusing := w.runner(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadRequest) }), nil)
	refusing.drainOutbox(context.Background())
	if n := w.entries(t); n != 0 {
		t.Fatalf("%d attempts in the outbox after control refused the record, want 0", n)
	}
}

// A turn whose place in the outbox cannot be kept on disk does not start
// (CodeRabbit, 2026-12-03: it ran with no entry, so a runner stopped then
// left its record to nobody).
func TestOutboxOpenFailsWithoutDisk(t *testing.T) {
	w := newOutboxWorld(t)
	r := w.runner(t, http.NotFoundHandler(), nil)
	// A file where the outbox's folder must be.
	r.cfg.Outbox = filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(r.cfg.Outbox, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r.openOutbox(ownAttempt(r)) {
		t.Fatal("the outbox said it holds the turn with no place on disk")
	}
}
