package main

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func blackCount(t *testing.T, strokes [][]float64) (w, h, n int, firstX, lastX int) {
	t.Helper()
	img, err := renderInk(strokes, inkPen)
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	firstX, lastX = -1, -1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			switch img.GrayAt(x, y) {
			case color.Gray{}:
				n++
				if firstX < 0 || x < firstX {
					firstX = x
				}
				lastX = max(lastX, x)
			case color.Gray{Y: 0xff}:
			default:
				t.Fatalf("pixel %d,%d is gray: want black or white only", x, y)
			}
		}
	}
	return b.Dx(), b.Dy(), n, firstX, lastX
}

func TestRenderInkCrop(t *testing.T) {
	// A 100x50 box far from the pad origin: the PNG must hug it plus the margin.
	w, h, n, x0, x1 := blackCount(t, [][]float64{{500, 700, 600, 700, 600, 750}, {500, 700, 500, 750}})
	if w != 100+2*inkMargin+1 || h != 50+2*inkMargin+1 {
		t.Fatalf("size %dx%d", w, h)
	}
	if n < 3*180 {
		t.Fatalf("only %d black pixels", n)
	}
	if x0 != inkMargin-1 || x1 != inkMargin+100+1 {
		t.Fatalf("ink x range %d..%d", x0, x1)
	}
}

func TestRenderInkDownscale(t *testing.T) {
	w, h, n, _, _ := blackCount(t, [][]float64{{0, 0, 4000, 1000}})
	if max(w, h) > inkMaxSide || w < inkMaxSide-2 {
		t.Fatalf("size %dx%d, want longest side about %d", w, h, inkMaxSide)
	}
	if n == 0 {
		t.Fatal("no ink")
	}
}

func TestRenderInkDot(t *testing.T) {
	if _, _, n, _, _ := blackCount(t, [][]float64{{10, 10}}); n != inkPen*inkPen {
		t.Fatalf("dot has %d pixels", n)
	}
}

func TestRenderInkEmpty(t *testing.T) {
	for _, s := range [][][]float64{nil, {{}}, {{5}}, {{-1e308, 0, 1e308, 0}}} {
		if _, err := renderInk(s, inkPen); err == nil {
			t.Fatalf("%v: want error", s)
		}
	}
}

func TestLedger(t *testing.T) {
	var l ledger
	l.add("a", "t1", "fix the bug")
	for _, c := range []struct{ id, addr, text string }{
		{"b", "t1", "fix the bug"},
		{"a", "t2", "fix the bug"},
		{"a", "t1", "fix the bug!"},
		{"a", "t1", ""},
	} {
		if err := l.take(c.id, c.addr, c.text); err == nil {
			t.Fatalf("%+v: want refusal", c)
		}
	}
	if err := l.take("a", "t1", "fix the bug"); err != nil {
		t.Fatal(err)
	}
	if err := l.take("a", "t1", "fix the bug"); err == nil {
		t.Fatal("double send must be refused")
	}
	l.release("a")
	if err := l.take("a", "t1", "fix the bug"); err != nil {
		t.Fatalf("released id: %v", err)
	}
	l.add("a", "t1", "again")
	if err := l.take("a", "t1", "again"); err == nil {
		t.Fatal("a reused id must stay sent")
	}
	for i := range maxTranscripts {
		l.add(fmt.Sprint("k", i), "t1", "x")
	}
	l.add("k64", "t1", "x")
	if err := l.take("k0", "t1", "x"); err == nil || len(l.m) != maxTranscripts {
		t.Fatalf("oldest transcript must be dropped: %v, %d kept", err, len(l.m))
	}
	if err := l.take("k1", "t1", "x"); err != nil {
		t.Fatal(err)
	}
}

// fakeScript writes an executable shell script in a temp dir and returns its path.
func fakeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tr.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func helloClient(t *testing.T, addr string) *testClient {
	c := dialClient(t, addr)
	c.send(map[string]any{"t": "hello", "token": "secret", "proto": 1})
	c.waitFor(2*time.Second, isT("hello_ok"))
	return c
}

// openClient says hello and opens a session page, as the UI does before ink or send.
func openClient(t *testing.T, addr, page string) *testClient {
	c := helloClient(t, addr)
	c.send(map[string]any{"t": "open", "addr": page})
	c.waitFor(3*time.Second, isT("screen"))
	return c
}

var hiStrokes = [][]int{{0, 0, 0, 100}, {0, 50, 50, 50}, {50, 0, 50, 100}, {90, 0, 90, 100}}

func TestInkTranscript(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "seen")
	script := fakeScript(t, `cp "$1" "`+seen+`.png" && echo "$1" > "`+seen+`" && printf '  fix the tests \n\n'`)
	f := &fakeHC{}
	f.set(fakeTerms, "")
	c := openClient(t, startBridgeWith(t, f, commandTranscriber(script)), "t1")

	c.send(map[string]any{"t": "ink", "addr": "t1", "id": "p1", "w": 1000, "h": 800, "strokes": hiStrokes})
	m := c.waitFor(3*time.Second, isT("busy"))
	if m["id"] != "p1" || m["addr"] != "t1" || m["what"] != "transcribing" {
		t.Fatalf("busy %v", m)
	}
	m = c.waitFor(5*time.Second, isT("transcript"))
	if m["id"] != "p1" || m["addr"] != "t1" || m["text"] != "fix the tests" {
		t.Fatalf("transcript %v", m)
	}
	path, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	p := strings.TrimSpace(string(path))
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("png %s not deleted: %v", p, err)
	}
	if st, err := os.Stat(seen + ".png"); err != nil || st.Size() < 100 {
		t.Fatalf("script did not get a png: %v", err)
	}
}

func TestInkError(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	c := openClient(t, startBridgeWith(t, f, commandTranscriber(fakeScript(t, "echo boom >&2; exit 3"))), "t1")
	c.send(map[string]any{"t": "ink", "addr": "t1", "id": "p1", "strokes": hiStrokes})
	m := c.waitFor(5*time.Second, isT("error"))
	if m["id"] != "p1" || !strings.Contains(str(m["msg"]), "boom") {
		t.Fatalf("error %v", m)
	}
	c.send(map[string]any{"t": "ink", "addr": "t1", "id": "p2", "strokes": [][]int{}})
	if m := c.waitFor(5*time.Second, isT("error")); m["id"] != "p2" {
		t.Fatalf("error %v", m)
	}
}

func TestInkCancelOnNewInk(t *testing.T) {
	dir := t.TempDir()
	// The first run blocks; later runs answer at once.
	script := fakeScript(t, `if mkdir "`+dir+`/first" 2>/dev/null; then sleep 30; echo old; else echo new; fi`)
	f := &fakeHC{}
	f.set(fakeTerms, "")
	c := openClient(t, startBridgeWith(t, f, commandTranscriber(script)), "t1")

	c.send(map[string]any{"t": "ink", "addr": "t1", "id": "a", "strokes": hiStrokes})
	c.waitFor(3*time.Second, isT("busy"))
	end := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(dir + "/first"); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("first run did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	c.send(map[string]any{"t": "ink", "addr": "t1", "id": "b", "strokes": hiStrokes})
	for {
		m, err := c.next(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if m["t"] == "error" || (m["t"] == "transcript" && m["id"] != "b") {
			t.Fatalf("cancelled job answered: %v", m)
		}
		if m["t"] == "transcript" {
			if m["text"] != "new" {
				t.Fatalf("transcript %v", m)
			}
			break
		}
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s", d)
	}
	if m, err := c.next(500 * time.Millisecond); err == nil {
		t.Fatalf("unexpected %v", m)
	}
}

func TestSendGuardAndDelivery(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	tr := func(ctx context.Context, path string) (string, error) { return "run the tests", nil }
	addr := startBridgeWith(t, f, tr)
	c := helloClient(t, addr)
	c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "sessions" && len(m["items"].([]any)) == 2 })
	refused := func(c *testClient, why string) {
		t.Helper()
		m := c.waitFor(2*time.Second, func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "busy" })
		if m["t"] != "error" || m["id"] != "p1" || !strings.Contains(str(m["msg"]), why) {
			t.Fatalf("want a refusal with %q, got %v", why, m)
		}
	}

	// With no page open, the bridge takes no ink and sends nothing.
	c.send(map[string]any{"t": "ink", "addr": "t1", "id": "p1", "strokes": hiStrokes})
	refused(c, errNotOpen)
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": "run the tests"})
	refused(c, errNotOpen)

	c.send(map[string]any{"t": "open", "addr": "t1"})
	c.waitFor(2*time.Second, isT("screen"))
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": "run the tests"})
	refused(c, "no transcript")

	c.send(map[string]any{"t": "ink", "addr": "t1", "id": "p1", "strokes": hiStrokes})
	c.waitFor(3*time.Second, isT("transcript"))

	// Another client never got this transcript.
	other := openClient(t, addr, "t1")
	other.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": "run the tests"})
	refused(other, "no transcript")

	// The transcript is for t1; another page must not send it, there or back to t1.
	c.send(map[string]any{"t": "open", "addr": "devbox/t9"})
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": "run the tests"})
	refused(c, errNotOpen)
	c.send(map[string]any{"t": "send", "addr": "devbox/t9", "id": "p1", "text": "run the tests"})
	refused(c, "addr does not match")
	c.send(map[string]any{"t": "open", "addr": "t1"})

	for _, bad := range []map[string]any{
		{"t": "send", "addr": "t1", "id": "p2", "text": "run the tests"},
		{"t": "send", "addr": "t1", "id": "p1", "text": "run the tests now"},
		{"t": "send", "addr": "devbox/t9", "id": "p1", "text": "run the tests"},
		{"t": "send", "addr": "", "id": "p1", "text": "run the tests"},
	} {
		c.send(bad)
		if m := c.waitFor(2*time.Second, func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "busy" }); m["t"] != "error" {
			t.Fatalf("%v: want refusal, got %v", bad, m)
		}
	}

	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": "run the tests"})
	m := c.waitFor(2*time.Second, func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "busy" })
	if m["t"] != "busy" || m["what"] != "sending" || m["id"] != "p1" {
		t.Fatalf("busy %v", m)
	}
	m = c.waitFor(3*time.Second, isT("sent"))
	if m["ok"] != true || m["id"] != "p1" || m["addr"] != "t1" || m["msg"] != "turn 42" {
		t.Fatalf("sent %v", m)
	}

	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": "run the tests"})
	if m := c.waitFor(2*time.Second, func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "busy" }); m["t"] != "error" {
		t.Fatalf("double send: %v", m)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sends) != 1 || f.sends[0]["terminal"] != "t1" || f.sends[0]["text"] != "run the tests" || len(f.sends[0]) != 2 {
		t.Fatalf("terminal.send calls %v", f.sends)
	}
}

func TestSendFailureClasses(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	tr := func(ctx context.Context, path string) (string, error) { return "run the tests", nil }
	c := openClient(t, startBridgeWith(t, f, tr), "t1")
	transcribe := func(id string) {
		t.Helper()
		c.send(map[string]any{"t": "ink", "addr": "t1", "id": id, "strokes": hiStrokes})
		c.waitFor(3*time.Second, isT("transcript"))
	}
	send := func(id string) map[string]any {
		t.Helper()
		c.send(map[string]any{"t": "send", "addr": "t1", "id": id, "text": "run the tests"})
		return c.waitFor(5*time.Second, func(m map[string]any) bool { return m["t"] == "sent" || m["t"] == "error" })
	}

	// A refusal by herdr-core frees the id: the user answers the dialog and taps Send again.
	transcribe("p1")
	f.fail(rpcErr("blocked"), "", false)
	if m := send("p1"); m["t"] != "sent" || m["ok"] != false || m["retry"] != true || m["unknown"] != nil || m["msg"] != sendRefused["blocked"] {
		t.Fatalf("blocked: %v", m)
	}
	f.fail("", "", false)
	if m := send("p1"); m["t"] != "sent" || m["ok"] != true || m["retry"] != nil || m["unknown"] != nil {
		t.Fatalf("send after a refusal: %v", m)
	}

	// An error that can come after the text was typed keeps the id used.
	transcribe("p2")
	f.fail(rpcErr("unavailable"), "", false)
	if m := send("p2"); m["t"] != "sent" || m["ok"] != false || m["unknown"] != true || m["retry"] != nil || m["msg"] == "" {
		t.Fatalf("unavailable: %v", m)
	}
	f.fail("", "", false)
	if m := send("p2"); m["t"] != "error" || !strings.Contains(str(m["msg"]), "already sent") {
		t.Fatalf("send after an unknown result: %v", m)
	}

	// herdr-core dies while it holds the send: the result is unknown.
	transcribe("p3")
	f.fail("", "", true)
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p3", "text": "run the tests"})
	for end := time.Now().Add(3 * time.Second); f.count("terminal.send") < 4; {
		if time.Now().After(end) {
			t.Fatal("the fake did not get the send")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.fail("", "", false)
	f.killAll()
	if m := c.waitFor(5*time.Second, isT("sent")); m["ok"] != false || m["unknown"] != true || m["retry"] != nil {
		t.Fatalf("dead connection: %v", m)
	}
	if m := send("p3"); m["t"] != "error" || !strings.Contains(str(m["msg"]), "already sent") {
		t.Fatalf("send after a dead connection: %v", m)
	}
	if n := f.count("terminal.send"); n != 4 {
		t.Fatalf("terminal.send calls: %d", n)
	}
}

func TestSendFailure(t *testing.T) {
	closed := errors.New("herdr-core connection closed")
	cases := []struct {
		err   error
		retry bool
	}{
		{errNotConnected, true},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"blocked"}`)}, true},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"finished"}`)}, true},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"not_found","hint":"see hc ls"}`)}, true},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"machine_unknown"}`)}, true},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"status_mismatch"}`)}, true},
		{&rpcError{Code: -32602, Data: []byte(`{"kind":"invalid_params"}`)}, true},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"unavailable"}`)}, false},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"cancelled"}`)}, false},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"config"}`)}, false},
		{&rpcError{Code: -32000, Data: []byte(`{"kind":"a_new_kind"}`)}, false},
		{&rpcError{Code: -32000, Message: "no data"}, false},
		{context.DeadlineExceeded, false},
		{fmt.Errorf("call: %w", context.DeadlineExceeded), false},
		{closed, false},
		{io.ErrClosedPipe, false},
		{&os.PathError{Op: "write", Path: "|1", Err: os.ErrClosed}, false},
	}
	for _, c := range cases {
		retry, msg := sendFailure(c.err)
		if retry != c.retry || msg == "" || strings.Contains(msg, "rpc error") || strings.Contains(msg, "pipe") || strings.Contains(msg, "|1") {
			t.Errorf("%v: retry=%v msg=%q, want retry=%v", c.err, retry, msg, c.retry)
		}
	}
}

func TestInkNoTextMarker(t *testing.T) {
	tr := func(ctx context.Context, path string) (string, error) { return noTextMarker, nil }
	if _, err := transcribeInk(context.Background(), tr, [][]float64{{1, 1, 50, 50}}); err == nil || !strings.Contains(err.Error(), "no readable text") {
		t.Fatalf("want no-text error, got %v", err)
	}
}

func TestInkJoinsLines(t *testing.T) {
	tr := func(ctx context.Context, path string) (string, error) {
		return "I want to test it\nBefore  you continue\n", nil
	}
	got, err := transcribeInk(context.Background(), tr, [][]float64{{1, 1, 50, 50}})
	if err != nil || got != "I want to test it Before you continue" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestInkHiddenAndLong(t *testing.T) {
	cases := []struct {
		name, out, want string
	}{
		{"esc", "fix \x1b[31mthe bug", "hidden"},
		{"paste end", "ls\x1b[201~ rm -rf x", "hidden"},
		{"ctrl+c", "stop\x03", "hidden"},
		{"bidi override", "run \u202egnp.exe", "hidden"},
		{"zero width", "git\u200b push", "hidden"},
		{"byte order mark", "\ufeffhello", "hidden"},
		{"bad utf-8", "hel\xfflo", "hidden"},
		{"too long", strings.Repeat("ab ", 700), "longer"},
		{"tab and newline are white space", "a\tb\r\nc", ""},
		{"non-ASCII text", "héllo → wörld ✓", ""},
		{"at the limit", strings.Repeat("a", maxTranscriptRunes), ""},
	}
	for _, c := range cases {
		tr := func(ctx context.Context, path string) (string, error) { return c.out, nil }
		got, err := transcribeInk(context.Background(), tr, [][]float64{{1, 1, 50, 50}})
		switch {
		case c.want == "" && (err != nil || got == ""):
			t.Errorf("%s: got %q, %v", c.name, got, err)
		case c.want != "" && (err == nil || got != "" || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: want a %q error, got %q, %v", c.name, c.want, got, err)
		}
	}
}

func TestQuickKeys(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	addr := startBridgeWith(t, f, nil)
	c := helloClient(t, addr)
	c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "sessions" })

	keyed := func(m map[string]any) bool { return m["t"] == "keyed" }
	c.send(map[string]any{"t": "key", "addr": "t1", "key": "esc"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != false {
		t.Fatalf("key before open: %v", m)
	}
	c.send(map[string]any{"t": "open", "addr": "t1"})
	c.send(map[string]any{"t": "key", "addr": "t1", "key": "rm -rf"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != false {
		t.Fatalf("bad key: %v", m)
	}
	c.send(map[string]any{"t": "key", "addr": "t2", "key": "enter"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != false {
		t.Fatalf("other addr: %v", m)
	}
	c.send(map[string]any{"t": "key", "addr": "t1", "key": "shift+tab"})
	if m := c.waitFor(2*time.Second, keyed); m["ok"] != true {
		t.Fatalf("good key: %v", m)
	}
	for _, k := range []string{"down", "down", "enter"} {
		c.send(map[string]any{"t": "key", "addr": "t1", "key": k})
	}
	for range 3 {
		if m := c.waitFor(2*time.Second, keyed); m["ok"] != true {
			t.Fatalf("burst key: %v", m)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.keys) != 4 || f.keys[0]["terminal"] != "t1" {
		t.Fatalf("fake got %v", f.keys)
	}
	for i, k := range []string{"shift+tab", "down", "down", "enter"} {
		if got := f.keys[i]["keys"].([]any)[0]; got != k {
			t.Fatalf("key %d: got %v, want %s", i, got, k)
		}
	}
}
