package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// fakeHC answers the herdr-core JSON-RPC methods the bridge uses, over io.Pipe.
type fakeHC struct {
	mu     sync.Mutex
	terms  string
	screen string
	subs   []chan []byte
	closes []func()
	dials  int
	sends  []map[string]any
	keys   []map[string]any
	calls  map[string]int
	// sendErr and readErr are JSON-RPC error objects returned for terminal.send and terminal.read.
	sendErr, readErr string
	// sendHang makes terminal.send never answer.
	sendHang bool
	puts     []map[string]any
	// putErr is a JSON-RPC error for terminal.put; putHang makes it never answer; putDir is where files land.
	putErr  string
	putHang bool
	putDir  string
}

func rpcErr(kind string) string {
	return `{"code":-32000,"message":"` + kind + `","data":{"kind":"` + kind + `"}}`
}

func (f *fakeHC) dial() (*rpcConn, error) {
	reqR, reqW := io.Pipe()
	respR, respW := io.Pipe()
	closer := func() { reqW.Close(); respW.Close() }
	f.mu.Lock()
	f.dials++
	f.closes = append(f.closes, closer)
	f.mu.Unlock()
	go f.serve(reqR, respW)
	return newRPCConn(respR, reqW, closer), nil
}

func (f *fakeHC) serve(r io.Reader, w io.Writer) {
	out := make(chan []byte, 100)
	go func() {
		for b := range out {
			if _, err := w.Write(b); err != nil {
				return
			}
		}
	}()
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		var req struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		json.Unmarshal(sc.Bytes(), &req)
		f.mu.Lock()
		if f.calls == nil {
			f.calls = map[string]int{}
		}
		f.calls[req.Method]++
		var result, fail string
		hang := false
		switch req.Method {
		case "hello":
			result = `{"core":{"id":"x","name":"fake"},"generation":1}`
		case "events.subscribe":
			result = `{"seq":10,"terminals":` + f.terms + `}`
			f.subs = append(f.subs, out)
		case "terminal.list":
			result = `{"terminals":` + f.terms + `,"hidden_finished":0,"machines":[]}`
		case "terminal.send":
			f.sends = append(f.sends, req.Params)
			result, fail, hang = `{"turn":42,"status":"idle","started":true}`, f.sendErr, f.sendHang
		case "terminal.keys":
			f.keys = append(f.keys, req.Params)
			result = `{}`
		case "terminal.put":
			f.puts = append(f.puts, req.Params)
			name, _ := req.Params["name"].(string)
			data, _ := req.Params["data"].(string)
			raw, _ := base64.StdEncoding.DecodeString(data)
			dir := f.putDir
			if dir == "" {
				dir = "/tmp/hc-put/" + str(req.Params["terminal"]) + "/"
			}
			b, _ := json.Marshal(map[string]any{"path": dir + name, "bytes": len(raw)})
			result, fail, hang = string(b), f.putErr, f.putHang
		case "terminal.read":
			b, _ := json.Marshal(map[string]any{"text": f.screen, "complete": true, "how": "screen"})
			result, fail = string(b), f.readErr
		default:
			result = `null`
		}
		f.mu.Unlock()
		switch {
		case hang:
		case fail != "":
			out <- []byte(`{"jsonrpc":"2.0","id":` + itoa(req.ID) + `,"error":` + fail + "}\n")
		default:
			out <- []byte(`{"jsonrpc":"2.0","id":` + itoa(req.ID) + `,"result":` + result + "}\n")
		}
	}
	close(out)
}

func itoa(i int64) string { b, _ := json.Marshal(i); return string(b) }

func (f *fakeHC) notify(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.subs {
		s <- []byte(line + "\n")
	}
}

func (f *fakeHC) killAll() {
	f.mu.Lock()
	cl := f.closes
	f.closes, f.subs = nil, nil
	f.mu.Unlock()
	for _, c := range cl {
		c()
	}
}

func (f *fakeHC) fail(sendErr, readErr string, sendHang bool) {
	f.mu.Lock()
	f.sendErr, f.readErr, f.sendHang = sendErr, readErr, sendHang
	f.mu.Unlock()
}

func (f *fakeHC) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

func (f *fakeHC) set(terms, screen string) {
	var buf bytes.Buffer
	json.Compact(&buf, []byte(terms))
	f.mu.Lock()
	f.terms, f.screen = buf.String(), screen
	f.mu.Unlock()
}

const fakeTerms = `[
 {"address":"t1","argv":["/bin/zsh"],"cwd":"/a","state":"live","turn":3,"cols":80,"rows":24,"foreground":{"name":"2.1","cwd":"/a"},
  "labels":{"where":"proj / 1"},"status":{"app":"claude-code","state":"working"}},
 {"address":"t2","argv":["/bin/zsh"],"cwd":"/a","state":"live","foreground":{"name":"zsh","cwd":"/a"}},
 {"address":"devbox/t9","argv":["sh"],"cwd":"/h","state":"live","turn":7,"foreground":{"name":"claude","cwd":"/h"},
  "labels":{"where":"remote / 1"},"status":{"app":"claude-code","state":"done"}}]`

type testClient struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
}

func dialClient(t *testing.T, addr string) *testClient {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &testClient{t, c, bufio.NewReader(c)}
}

func (c *testClient) send(v any) {
	b, _ := json.Marshal(v)
	if _, err := c.conn.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *testClient) next(timeout time.Duration) (map[string]any, error) {
	c.conn.SetReadDeadline(time.Now().Add(timeout))
	line, err := c.r.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(line, &m)
}

// waitFor reads until a message matches, failing after timeout.
func (c *testClient) waitFor(timeout time.Duration, match func(map[string]any) bool) map[string]any {
	c.t.Helper()
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		m, err := c.next(time.Until(end))
		if err != nil {
			c.t.Fatalf("waiting: %v", err)
		}
		if match(m) {
			return m
		}
	}
	c.t.Fatal("timeout")
	return nil
}

func isT(t string) func(map[string]any) bool {
	return func(m map[string]any) bool { return m["t"] == t }
}

func item(m map[string]any, addr string) map[string]any {
	items, _ := m["items"].([]any)
	for _, it := range items {
		if o := obj(it); o["addr"] == addr {
			return o
		}
	}
	return nil
}

func itemStatus(m map[string]any, addr string) string {
	if o := item(m, addr); o != nil {
		return str(o["status"])
	}
	return "<absent>"
}

func startBridge(t *testing.T, f *fakeHC) string {
	t.Helper()
	return startBridgeWith(t, f, nil)
}

func startBridgeWith(t *testing.T, f *fakeHC, tr Transcriber) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	store := NewStore()
	b := NewBridge(f.dial, store)
	go b.Run(ctx)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer("secret", b, 50*time.Millisecond)
	if tr != nil {
		srv.transcribe = tr
	}
	go srv.Serve(ctx, ln)
	return ln.Addr().String()
}

func TestBadTokenCloses(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	addr := startBridge(t, f)
	for _, hello := range []map[string]any{
		{"t": "hello", "token": "wrong", "proto": 1},
		{"t": "ping"},
	} {
		c := dialClient(t, addr)
		c.send(hello)
		if m, err := c.next(2 * time.Second); err == nil {
			t.Fatalf("want close, got %v", m)
		}
	}
}

func TestLineProtocol(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "line1\nline2\n\n\n")
	addr := startBridge(t, f)
	c := dialClient(t, addr)
	c.send(map[string]any{"t": "hello", "token": "secret", "proto": 1})

	m, err := c.next(2 * time.Second)
	if err != nil || m["t"] != "hello_ok" || m["proto"] != float64(1) {
		t.Fatalf("want hello_ok, got %v %v", m, err)
	}
	// The core state comes right after hello_ok, before the first sessions.
	m, err = c.next(2 * time.Second)
	if err != nil || m["t"] != "core" {
		t.Fatalf("want core, got %v %v", m, err)
	}
	// The core up message and the first full list come from two loops, in any order.
	up := m["up"] == true
	var list map[string]any
	for !up || list == nil {
		m := c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "core" || m["t"] == "sessions" })
		if m["t"] == "core" {
			up = m["up"] == true
		} else if len(m["items"].([]any)) == 2 {
			list = m
		}
	}
	m = list
	if o := item(m, "t1"); o["kind"] != "" || o["msg"] != "" {
		t.Fatalf("t1 kind and msg must be empty strings: %v", o)
	}
	if s := itemStatus(m, "devbox/t9"); s != "done" {
		t.Fatalf("devbox/t9 status %q", s)
	}
	if s := itemStatus(m, "t2"); s != "<absent>" {
		t.Fatal("shell t2 must be filtered")
	}

	c.send(map[string]any{"t": "ping"})
	c.waitFor(2*time.Second, isT("pong"))

	f.notify(`{"jsonrpc":"2.0","method":"event","params":{"seq":11,"terminal":"t1","type":"status","data":{"status":{"app":"claude-code","state":"idle"},"records":{}}}}`)
	c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "sessions" && itemStatus(m, "t1") == "idle" })

	f.notify(`{"jsonrpc":"2.0","method":"event","params":{"seq":12,"terminal":"t1","type":"status","data":{"status":{"app":"claude-code","state":"blocked","kind":"permission","msg":"Bash: rm -rf build"},"records":{}}}}`)
	m = c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "sessions" && itemStatus(m, "t1") == "blocked" })
	if o := item(m, "t1"); o["kind"] != "permission" || o["msg"] != "Bash: rm -rf build" {
		t.Fatalf("blocked item %v", o)
	}

	// A real turn event has `state` = the status word; it must not replace Terminal.state and hide the session.
	f.notify(`{"jsonrpc":"2.0","method":"event","params":{"seq":13,"terminal":"t1","type":"turn","data":{"state":"blocked","turn":14}}}`)
	m = c.waitFor(3*time.Second, isT("sessions"))
	if o := item(m, "t1"); o == nil || o["turn"] != float64(14) || o["status"] != "blocked" {
		t.Fatalf("after the turn event: %v", m)
	}

	// Events at or below the snapshot seq are stale.
	f.notify(`{"jsonrpc":"2.0","method":"event","params":{"seq":5,"terminal":"t1","type":"status","data":{"status":{"state":"error"}}}}`)

	c.send(map[string]any{"t": "open", "addr": "t1"})
	m = c.waitFor(2*time.Second, isT("screen"))
	if m["addr"] != "t1" || m["text"] != "line1\nline2" {
		t.Fatalf("screen %v", m)
	}
	// Unchanged text must not repeat.
	if m, err := c.next(300 * time.Millisecond); err == nil {
		t.Fatalf("unexpected %v", m)
	}
	f.set(fakeTerms, "line1\nline3")
	m = c.waitFor(2*time.Second, isT("screen"))
	if m["text"] != "line1\nline3" {
		t.Fatalf("screen %v", m)
	}
	c.send(map[string]any{"t": "close"})
	time.Sleep(100 * time.Millisecond)
	f.set(fakeTerms, "changed after close")
	if m, err := c.next(300 * time.Millisecond); err == nil {
		t.Fatalf("unexpected after close %v", m)
	}

	// An unknown event type forces a terminal.list resnapshot.
	f.set(`[]`, "")
	f.notify(`{"jsonrpc":"2.0","method":"event","params":{"seq":14,"terminal":"t1","type":"removed","data":{}}}`)
	c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "sessions" && len(m["items"].([]any)) == 0 })

	// t1 has cols in the Store, so the screen polls did not ask terminal.get.
	if n := f.count("terminal.get"); n != 0 {
		t.Fatalf("terminal.get calls: %d", n)
	}

	// If herdr-core dies, the bridge says so, reconnects, says so and resnapshots.
	f.set(fakeTerms, "")
	f.killAll()
	down, back, relisted := false, false, false
	for !back || !relisted {
		m, err := c.next(5 * time.Second)
		if err != nil {
			t.Fatalf("after kill: down=%v back=%v relisted=%v: %v", down, back, relisted, err)
		}
		switch {
		case m["t"] == "core" && m["up"] == false:
			if back || m["msg"] == "" {
				t.Fatalf("core down %v after back=%v", m, back)
			}
			down = true
		case m["t"] == "core":
			if !down {
				t.Fatal("core up with no core down before it")
			}
			back = true
		case m["t"] == "sessions" && len(m["items"].([]any)) == 2:
			relisted = true
		}
	}
	f.mu.Lock()
	dials := f.dials
	f.mu.Unlock()
	if dials < 4 {
		t.Fatalf("want a redial, dials=%d", dials)
	}
}

func TestMultipleClients(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	addr := startBridge(t, f)
	for range 2 {
		c := dialClient(t, addr)
		c.send(map[string]any{"t": "hello", "token": "secret", "proto": 1})
		c.waitFor(2*time.Second, isT("hello_ok"))
		c.waitFor(3*time.Second, func(m map[string]any) bool {
			return m["t"] == "sessions" && len(m["items"].([]any)) == 2
		})
	}
}

func TestCoreDownAtHello(t *testing.T) {
	// A bridge that never reached herdr-core must say so, or the tablet shows "No agent sessions".
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	store := NewStore()
	b := NewBridge(func() (*rpcConn, error) { return nil, io.ErrUnexpectedEOF }, store)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go NewServer("secret", b, 50*time.Millisecond).Serve(ctx, ln)
	c := helloClient(t, ln.Addr().String())
	if m := c.waitFor(2*time.Second, isT("core")); m["up"] != false || m["msg"] == "" {
		t.Fatalf("core %v", m)
	}
}

func TestScreenError(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "line1")
	f.fail("", rpcErr("not_found"), false)
	c := helloClient(t, startBridge(t, f))
	c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "sessions" && len(m["items"].([]any)) == 2 })

	c.send(map[string]any{"t": "open", "addr": "t1"})
	m := c.waitFor(2*time.Second, isT("error"))
	if m["what"] != "screen" || m["addr"] != "t1" || m["msg"] != kindText["not_found"] || m["id"] != nil {
		t.Fatalf("screen error %v", m)
	}
	// The same error must not repeat on each poll.
	if m, err := c.next(300 * time.Millisecond); err == nil {
		t.Fatalf("unexpected %v", m)
	}
	// The first good read sends a screen, also when the text is the one sent before the error.
	f.fail("", "", false)
	if m := c.waitFor(2*time.Second, isT("screen")); m["addr"] != "t1" || m["text"] != "line1" {
		t.Fatalf("screen %v", m)
	}
	f.fail("", rpcErr("unavailable"), false)
	c.waitFor(2*time.Second, func(m map[string]any) bool { return m["t"] == "error" && m["what"] == "screen" })
	f.fail("", "", false)
	if m := c.waitFor(2*time.Second, isT("screen")); m["text"] != "line1" {
		t.Fatalf("screen after the second error %v", m)
	}
}
