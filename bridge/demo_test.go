package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock is a clock that a test moves by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestDemo() (*Demo, *fakeClock) {
	c := &fakeClock{t: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	return NewDemo(c.now), c
}

func sessionOf(t *testing.T, d *Demo, addr string) Session {
	t.Helper()
	for _, s := range d.Sessions() {
		if s.Addr == addr {
			return s
		}
	}
	t.Fatalf("no session %s", addr)
	return Session{}
}

func TestDemoAllStates(t *testing.T) {
	d, _ := newTestDemo()
	items := d.Sessions()
	if len(items) < 8 {
		t.Fatalf("want about 8 sessions, got %d", len(items))
	}
	seen := map[string]int{}
	machines := map[string]bool{}
	for _, s := range items {
		seen[s.Status+"/"+s.Kind]++
		machines[s.Machine] = true
		if s.Agent != "claude" || s.Where == "" || s.Cwd == "" || s.Turn == 0 {
			t.Errorf("incomplete session %+v", s)
		}
		if s.Status != "blocked" && s.Kind != "" {
			t.Errorf("%s: kind %q outside blocked", s.Addr, s.Kind)
		}
		screen, err := d.Read(context.Background(), s.Addr)
		if err != nil || !strings.Contains(screen, "Claude Code") && strings.Count(screen, "\n") < 20 {
			t.Errorf("%s: screen %q %v", s.Addr, screen, err)
		}
	}
	for _, want := range []string{"blocked/permission", "blocked/question", "error/", "idle/", "done/"} {
		if seen[want] == 0 {
			t.Errorf("no session in state %s: %v", want, seen)
		}
	}
	if seen["working/"] < 2 {
		t.Errorf("want several working sessions: %v", seen)
	}
	if !machines["laptop"] || !machines["build-box"] {
		t.Errorf("machines %v", machines)
	}
	if p := sessionOf(t, d, "laptop/t1"); p.Msg != "Allow Bash: npm test?" {
		t.Errorf("permission msg %q", p.Msg)
	}
	screen, _ := d.Read(context.Background(), "laptop/t1")
	if !strings.Contains(screen, "Do you want to proceed?") || !strings.Contains(screen, "❯ 1. Yes") {
		t.Errorf("permission screen:\n%s", screen)
	}
	if _, err := d.Read(context.Background(), "nope"); plainErr(err) != kindText["not_found"] {
		t.Errorf("unknown addr: %v", err)
	}
}

func TestDemoChangesOverTime(t *testing.T) {
	d, clock := newTestDemo()
	start := map[string]Session{}
	for _, s := range d.Sessions() {
		start[s.Addr] = s
	}
	working := "laptop/t2"
	before, _ := d.Read(context.Background(), working)
	clock.add(10 * time.Second)
	d.step()
	if after, _ := d.Read(context.Background(), working); after == before {
		t.Fatal("a working screen must change")
	}

	transitions := map[string]bool{}
	last := map[string]string{}
	for k, s := range start {
		last[k] = s.Status
	}
	for range 900 {
		clock.add(time.Second)
		d.step()
		for _, s := range d.Sessions() {
			if s.Status != last[s.Addr] {
				transitions[last[s.Addr]+">"+s.Status] = true
				last[s.Addr] = s.Status
			}
		}
	}
	for _, want := range []string{"working>done", "blocked>working", "error>working"} {
		if !transitions[want] {
			t.Errorf("no %s in 15 min: %v", want, transitions)
		}
	}
	if !transitions["done>working"] && !transitions["idle>working"] {
		t.Errorf("no session started new work: %v", transitions)
	}
	select {
	case <-d.SessionsChanged():
	default:
		t.Error("changes must signal SessionsChanged")
	}
}

func TestDemoSendAndKeys(t *testing.T) {
	d, clock := newTestDemo()
	ctx := context.Background()

	_, err := d.Send(ctx, "laptop/t1", "go on")
	if retry, _ := sendFailure(err); !retry || rpcKind(err) != "blocked" {
		t.Fatalf("send to a waiting dialog: %v", err)
	}
	if err := d.Keys(ctx, "laptop/t1", []string{"down", "up", "enter"}); err != nil {
		t.Fatal(err)
	}
	if s := sessionOf(t, d, "laptop/t1"); s.Status != "working" || s.Kind != "" {
		t.Fatalf("enter must approve: %+v", s)
	}
	if screen, _ := d.Read(ctx, "laptop/t1"); !strings.Contains(screen, "Tests: 128 passed") {
		t.Fatalf("approved command output missing:\n%s", screen)
	}

	d.Keys(ctx, "build-box/t3", []string{"2"})
	if s := sessionOf(t, d, "build-box/t3"); s.Status != "working" {
		t.Fatalf("2 must answer the question: %+v", s)
	}

	turn := sessionOf(t, d, "laptop/t7").Turn
	r, err := d.Send(ctx, "laptop/t7", "please add a changelog entry")
	if err != nil || r.Turn != turn+1 {
		t.Fatalf("send: %v %+v", err, r)
	}
	if s := sessionOf(t, d, "laptop/t7"); s.Status != "working" {
		t.Fatalf("send must start work: %+v", s)
	}
	if screen, _ := d.Read(ctx, "laptop/t7"); !strings.Contains(screen, "> please add a changelog entry") {
		t.Fatalf("user turn missing:\n%s", screen)
	}
	for range 30 {
		clock.add(time.Second)
		d.step()
	}
	if s := sessionOf(t, d, "laptop/t7"); s.Status != "done" {
		t.Fatalf("the short reply must end: %+v", s)
	}

	d.Keys(ctx, "laptop/t2", []string{"esc"})
	if s := sessionOf(t, d, "laptop/t2"); s.Status != "idle" {
		t.Fatalf("esc must interrupt: %+v", s)
	}
	if _, err := d.Send(ctx, "nope", "x"); rpcKind(err) != "not_found" {
		t.Fatalf("unknown addr: %v", err)
	}
}

func startDemoServer(t *testing.T, tr Transcriber) (string, *atomic.Int32) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var dials atomic.Int32
	src := newSource(ctx, true, func() (*rpcConn, error) {
		dials.Add(1)
		return nil, errors.New("demo must not dial herdr-core")
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer("secret", src, 50*time.Millisecond)
	if tr != nil {
		srv.transcribe = tr
	}
	go srv.Serve(ctx, ln)
	return ln.Addr().String(), &dials
}

func TestDemoServerNoDial(t *testing.T) {
	addr, dials := startDemoServer(t, nil)
	c := helloClient(t, addr)
	if m := c.waitFor(2*time.Second, isT("core")); m["up"] != true {
		t.Fatalf("core %v", m)
	}
	c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "sessions" && len(m["items"].([]any)) >= 8 })
	c.send(map[string]any{"t": "open", "addr": "laptop/t1"})
	if m := c.waitFor(2*time.Second, isT("screen")); !strings.Contains(str(m["text"]), "Bash command") {
		t.Fatalf("screen %v", m)
	}
	if n := dials.Load(); n != 0 {
		t.Fatalf("demo dialed herdr-core %d times", n)
	}
}

func TestDemoServerGuards(t *testing.T) {
	tr := func(ctx context.Context, path string) (string, error) { return "run the tests", nil }
	addr, dials := startDemoServer(t, tr)
	c := helloClient(t, addr)
	c.waitFor(3*time.Second, isT("sessions"))
	errOrBusy := func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "busy" }
	keyed := isT("keyed")

	c.send(map[string]any{"t": "key", "addr": "laptop/t1", "key": "1"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != false {
		t.Fatalf("key before open: %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": "run the tests"})
	if m := c.waitFor(2*time.Second, errOrBusy); m["t"] != "error" || !strings.Contains(str(m["msg"]), errNotOpen) {
		t.Fatalf("send before open: %v", m)
	}

	c.send(map[string]any{"t": "open", "addr": "laptop/t7"})
	c.waitFor(2*time.Second, isT("screen"))
	c.send(map[string]any{"t": "key", "addr": "laptop/t7", "key": "rm -rf"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != false {
		t.Fatalf("bad key: %v", m)
	}
	c.send(map[string]any{"t": "key", "addr": "laptop/t1", "key": "1"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != false {
		t.Fatalf("key to a page that is not open: %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": "run the tests"})
	if m := c.waitFor(2*time.Second, errOrBusy); m["t"] != "error" || !strings.Contains(str(m["msg"]), "no transcript") {
		t.Fatalf("send with no transcript: %v", m)
	}

	c.send(map[string]any{"t": "ink", "addr": "laptop/t7", "id": "p1", "strokes": hiStrokes})
	c.waitFor(3*time.Second, isT("transcript"))
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": "run the tests now"})
	if m := c.waitFor(2*time.Second, errOrBusy); m["t"] != "error" {
		t.Fatalf("edited text: %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": "run the tests"})
	if m := c.waitFor(3*time.Second, isT("sent")); m["ok"] != true {
		t.Fatalf("sent %v", m)
	}
	if m := c.waitFor(3*time.Second, func(m map[string]any) bool {
		return m["t"] == "screen" && strings.Contains(str(m["text"]), "> run the tests")
	}); m == nil {
		t.Fatal("no screen with the user turn")
	}
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": "run the tests"})
	if m := c.waitFor(2*time.Second, errOrBusy); m["t"] != "error" {
		t.Fatalf("double send: %v", m)
	}

	c.send(map[string]any{"t": "open", "addr": "laptop/t1"})
	c.send(map[string]any{"t": "key", "addr": "laptop/t1", "key": "1"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != true {
		t.Fatalf("good key: %v", m)
	}
	c.waitFor(3*time.Second, func(m map[string]any) bool {
		return m["t"] == "sessions" && itemStatus(m, "laptop/t1") == "working"
	})
	if n := dials.Load(); n != 0 {
		t.Fatalf("demo dialed herdr-core %d times", n)
	}
}
