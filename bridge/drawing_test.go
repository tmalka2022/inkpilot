package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
)

func blackPixels(t *testing.T, strokes [][]float64, pen int) int {
	t.Helper()
	img, err := renderInk(strokes, pen)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range img.Pix {
		if p == 0 {
			n++
		}
	}
	return n
}

func TestRenderInkPen(t *testing.T) {
	s := [][]float64{{10, 10, 300, 10}}
	thin, wide := blackPixels(t, s, inkPen), blackPixels(t, s, drawPen)
	if wide <= thin || wide < 4*290 {
		t.Fatalf("pen %d: %d px, pen %d: %d px", inkPen, thin, drawPen, wide)
	}
	if n := blackPixels(t, [][]float64{{10, 10}}, drawPen); n != drawPen*drawPen {
		t.Fatalf("dot has %d pixels", n)
	}
}

func TestSketchName(t *testing.T) {
	for in, want := range map[string]string{
		"12-1734000000":            "sketch-12-1734000000.png",
		"../../etc/passwd":         "sketch-etcpasswd.png",
		"a b\x1b[31m;rm -rf\u202e": "sketch-ab31mrm-rf.png",
		"":                         "sketch.png",
		"/./":                      "sketch.png",
		strings.Repeat("x", 99):    "sketch-" + strings.Repeat("x", maxSketchIDLen) + ".png",
	} {
		if got := sketchName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestDrawingText(t *testing.T) {
	for _, p := range []string{"/tmp/hc/t1/sketch-a.png", `C:\Users\dev\put\sketch-a.png`, "/home/d/my sketches/é.png"} {
		got, err := drawingText(p)
		if err != nil || got != drawingPrefix+p {
			t.Errorf("%q: got %q, %v", p, got, err)
		}
	}
	for _, p := range []string{
		"", "sketch.png", "./sketch.png", "C:sketch.png", `\\server\share\x.png`,
		"/tmp/a\x1b[31m.png", "/tmp/\u202egnp.png", "/tmp/a\n.png", "/tmp/a\r.png", "/tmp/a\u200b.png", "/tmp/\xff.png",
		"/" + strings.Repeat("a", maxPathRunes),
	} {
		if got, err := drawingText(p); err == nil {
			t.Errorf("%q: want refusal, got %q", p, got)
		}
	}
	if _, err := drawingText("/" + strings.Repeat("a", maxPathRunes-1)); err != nil {
		t.Errorf("path at the limit: %v", err)
	}
}

func TestDrawNoTempFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	d, _ := newTestDemo()
	if _, _, err := prepareDrawing(context.Background(), d, "p1", "laptop/t7", [][]float64{{1, 1, 50, 50}}); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(tmp); len(ents) != 0 {
		t.Fatalf("drawing left files: %v", ents)
	}
}

func TestDrawTooLarge(t *testing.T) {
	old := drawMaxPNG
	t.Cleanup(func() { drawMaxPNG = old })
	drawMaxPNG = 64
	d, _ := newTestDemo()
	if _, _, err := prepareDrawing(context.Background(), d, "p1", "laptop/t7", [][]float64{{1, 1, 500, 300}}); err == nil || !strings.Contains(err.Error(), "draw less") {
		t.Fatalf("want a size refusal, got %v", err)
	}
	if n := len(d.find("laptop/t7").puts); n != 0 {
		t.Fatalf("a refused drawing was put: %d", n)
	}
}

func drawInk(c *testClient, addr, id string) {
	c.send(map[string]any{"t": "ink", "addr": addr, "id": id, "w": 1000, "h": 800, "strokes": hiStrokes, "mode": "drawing"})
}

func errOrSent(m map[string]any) bool {
	return m["t"] == "error" || m["t"] == "busy" || m["t"] == "sent"
}

func TestDrawPrepareAndSend(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	tr := func(ctx context.Context, path string) (string, error) {
		t.Error("a drawing must not be transcribed")
		return "", nil
	}
	c := openClient(t, startBridgeWith(t, f, tr), "t1")

	drawInk(c, "t1", "12-a")
	if m := c.waitFor(3*time.Second, isT("busy")); m["what"] != "uploading" || m["id"] != "12-a" || m["addr"] != "t1" {
		t.Fatalf("busy %v", m)
	}
	m := c.waitFor(3*time.Second, isT("transcript"))
	wantPath := "/tmp/hc-put/t1/sketch-12-a.png"
	if m["mode"] != "drawing" || m["path"] != wantPath || m["text"] != drawingPrefix+wantPath || m["id"] != "12-a" {
		t.Fatalf("transcript %v", m)
	}
	if n := f.count("terminal.send"); n != 0 {
		t.Fatalf("terminal.send before Send: %d", n)
	}
	f.mu.Lock()
	put := f.puts[0]
	f.mu.Unlock()
	raw, err := base64.StdEncoding.DecodeString(str(put["data"]))
	if err != nil || put["terminal"] != "t1" || put["name"] != "sketch-12-a.png" || len(put) != 3 {
		t.Fatalf("terminal.put %v %v", put, err)
	}
	if _, err := png.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatalf("put data is not a PNG: %v", err)
	}

	text := str(m["text"])
	for _, bad := range []map[string]any{
		{"t": "send", "addr": "t1", "id": "12-a", "text": text + " now"},
		{"t": "send", "addr": "t1", "id": "12-a", "text": wantPath},
		{"t": "send", "addr": "t1", "id": "12-b", "text": text},
	} {
		c.send(bad)
		if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" {
			t.Fatalf("%v: want refusal, got %v", bad, m)
		}
	}
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "12-a", "text": text})
	if m := c.waitFor(3*time.Second, isT("sent")); m["ok"] != true {
		t.Fatalf("sent %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "12-a", "text": text})
	if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" || !strings.Contains(str(m["msg"]), "already sent") {
		t.Fatalf("double send: %v", m)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sends) != 1 || f.sends[0]["text"] != text || f.sends[0]["terminal"] != "t1" || len(f.puts) != 1 {
		t.Fatalf("sends %v, puts %d", f.sends, len(f.puts))
	}
}

func TestDrawRetryKeepsPath(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	c := openClient(t, startBridge(t, f), "t1")
	drawInk(c, "t1", "p1")
	text := str(c.waitFor(3*time.Second, isT("transcript"))["text"])
	f.fail(rpcErr("blocked"), "", false)
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": text})
	if m := c.waitFor(3*time.Second, isT("sent")); m["retry"] != true {
		t.Fatalf("sent %v", m)
	}
	f.fail("", "", false)
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "p1", "text": text})
	if m := c.waitFor(3*time.Second, isT("sent")); m["ok"] != true {
		t.Fatalf("sent after retry %v", m)
	}
	if n := f.count("terminal.put"); n != 1 {
		t.Fatalf("a retry must not put again: %d puts", n)
	}
}

func TestDrawPutErrors(t *testing.T) {
	cases := []struct{ fail, want string }{
		{rpcErr("machine_unknown"), kindText["machine_unknown"]},
		{rpcErr("finished"), kindText["finished"]},
		{rpcErr("not_found"), kindText["not_found"]},
		{`{"code":-32602,"message":"invalid_params","data":{"kind":"invalid_params"}}`, "drawing upload refused by herdr-core"},
		{`{"code":-32601,"message":"Method not found"}`, errNoPut},
		{rpcErr("needs_update"), errNoPut},
		{rpcErr("a_new_kind"), "drawing upload failed"},
	}
	f := &fakeHC{}
	f.set(fakeTerms, "")
	c := openClient(t, startBridge(t, f), "t1")
	for i, k := range cases {
		f.mu.Lock()
		f.putErr = k.fail
		f.mu.Unlock()
		id := "e" + itoa(int64(i))
		drawInk(c, "t1", id)
		m := c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "transcript" })
		if m["t"] != "error" || m["id"] != id || m["addr"] != "t1" || !strings.Contains(str(m["msg"]), k.want) {
			t.Fatalf("%s: %v", k.fail, m)
		}
		c.send(map[string]any{"t": "send", "addr": "t1", "id": id, "text": drawingPrefix + "/tmp/hc-put/t1/sketch-" + id + ".png"})
		if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" || !strings.Contains(str(m["msg"]), "no transcript") {
			t.Fatalf("%s: send after a failed put: %v", k.fail, m)
		}
	}
	if n := f.count("terminal.send"); n != 0 {
		t.Fatalf("terminal.send calls: %d", n)
	}
}

func TestDrawBadPath(t *testing.T) {
	f := &fakeHC{putDir: "relative/"}
	f.set(fakeTerms, "")
	c := openClient(t, startBridge(t, f), "t1")
	drawInk(c, "t1", "p1")
	if m := c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "transcript" }); m["t"] != "error" {
		t.Fatalf("relative path: %v", m)
	}
	f.mu.Lock()
	f.putDir = "/tmp/\x1b[2J/"
	f.mu.Unlock()
	drawInk(c, "t1", "p2")
	if m := c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "error" || m["t"] == "transcript" }); m["t"] != "error" || !strings.Contains(str(m["msg"]), "hidden") {
		t.Fatalf("ESC in path: %v", m)
	}
}

func TestDrawNotOpen(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	c := openClient(t, startBridge(t, f), "t1")
	drawInk(c, "devbox/t9", "p1")
	if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" || !strings.Contains(str(m["msg"]), errNotOpen) {
		t.Fatalf("drawing for a closed page: %v", m)
	}
	c.send(map[string]any{"t": "close"})
	drawInk(c, "t1", "p2")
	if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" || !strings.Contains(str(m["msg"]), errNotOpen) {
		t.Fatalf("drawing after close: %v", m)
	}
	if n := f.count("terminal.put"); n != 0 {
		t.Fatalf("terminal.put calls: %d", n)
	}
}

func TestDrawCancel(t *testing.T) {
	f := &fakeHC{putHang: true}
	f.set(fakeTerms, "")
	c := openClient(t, startBridge(t, f), "t1")
	drawInk(c, "t1", "a")
	c.waitFor(3*time.Second, isT("busy"))
	for end := time.Now().Add(3 * time.Second); f.count("terminal.put") < 1; {
		if time.Now().After(end) {
			t.Fatal("the fake did not get the put")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	f.putHang = false
	f.mu.Unlock()
	drawInk(c, "t1", "b")
	for {
		m, err := c.next(5 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if (m["t"] == "error" || m["t"] == "transcript") && m["id"] != "b" {
			t.Fatalf("cancelled job answered: %v", m)
		}
		if m["t"] == "transcript" {
			break
		}
	}
	if m, err := c.next(500 * time.Millisecond); err == nil {
		t.Fatalf("unexpected %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "t1", "id": "a", "text": drawingPrefix + "/tmp/hc-put/t1/sketch-a.png"})
	if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" {
		t.Fatalf("send of a cancelled drawing: %v", m)
	}
}

func TestInkBadMode(t *testing.T) {
	f := &fakeHC{}
	f.set(fakeTerms, "")
	c := openClient(t, startBridge(t, f), "t1")
	for _, mode := range []string{"x", "Drawing", "drawing "} {
		c.send(map[string]any{"t": "ink", "addr": "t1", "id": "p1", "strokes": hiStrokes, "mode": mode})
		if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" || m["id"] != "p1" || !strings.Contains(str(m["msg"]), "unknown mode") {
			t.Fatalf("mode %q: %v", mode, m)
		}
	}
	if n := f.count("terminal.put"); n != 0 {
		t.Fatalf("terminal.put calls: %d", n)
	}
}

func TestPutNotConnected(t *testing.T) {
	b := NewBridge(nil, NewStore())
	_, err := b.Put(context.Background(), "t1", "sketch.png", []byte("x"))
	if err != errNotConnected || !strings.Contains(putFailure(err), "not connected") {
		t.Fatalf("%v: %q", err, putFailure(err))
	}
	if msg := putFailure(context.DeadlineExceeded); !strings.Contains(msg, "30 s") {
		t.Fatalf("timeout: %q", msg)
	}
}

func TestDemoDrawing(t *testing.T) {
	d, clock := newTestDemo()
	ctx := context.Background()
	text, path, err := prepareDrawing(ctx, d, "p1", "laptop/t7", [][]float64{{1, 1, 50, 50}})
	if err != nil || path != "/tmp/hc-demo/t7/sketch-p1.png" || text != drawingPrefix+path {
		t.Fatalf("%q %q %v", text, path, err)
	}
	if _, p2, _ := prepareDrawing(ctx, d, "p1", "laptop/t7", [][]float64{{1, 1, 50, 50}}); p2 != "/tmp/hc-demo/t7/sketch-p1-2.png" {
		t.Fatalf("taken name: %q", p2)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("demo wrote %s: %v", path, err)
	}
	if _, err := d.Send(ctx, "laptop/t7", text); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		clock.add(3 * time.Second)
		d.step()
	}
	screen, _ := d.Read(ctx, "laptop/t7")
	if !strings.Contains(screen, "● Read("+path+")") || !strings.Contains(screen, "Read image (") || !strings.Contains(screen, "I see a") {
		t.Fatalf("sketch reply missing:\n%s", screen)
	}

	_, _, err = prepareDrawing(ctx, d, "p2", "build-box/t6", [][]float64{{1, 1, 50, 50}})
	if err == nil || err.Error() != errNoPut {
		t.Fatalf("build-box: %v", err)
	}
	if _, _, err := prepareDrawing(ctx, d, "p3", "nope/t1", [][]float64{{1, 1, 50, 50}}); err == nil || err.Error() != kindText["not_found"] {
		t.Fatalf("unknown addr: %v", err)
	}
}

func TestDemoServerDrawing(t *testing.T) {
	addr, dials := startDemoServer(t, nil)
	c := openClient(t, addr, "laptop/t7")
	drawInk(c, "laptop/t7", "p1")
	m := c.waitFor(3*time.Second, isT("transcript"))
	text := str(m["text"])
	if m["mode"] != "drawing" || m["path"] != "/tmp/hc-demo/t7/sketch-p1.png" {
		t.Fatalf("transcript %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": text + "x"})
	if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" {
		t.Fatalf("edited text: %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": text})
	if m := c.waitFor(3*time.Second, isT("sent")); m["ok"] != true {
		t.Fatalf("sent %v", m)
	}
	c.send(map[string]any{"t": "send", "addr": "laptop/t7", "id": "p1", "text": text})
	if m := c.waitFor(2*time.Second, errOrSent); m["t"] != "error" {
		t.Fatalf("double send: %v", m)
	}

	c.send(map[string]any{"t": "open", "addr": "build-box/t6"})
	c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "screen" && m["addr"] == "build-box/t6" })
	drawInk(c, "build-box/t6", "p2")
	if m := c.waitFor(3*time.Second, func(m map[string]any) bool { return m["t"] == "error" && m["id"] == "p2" }); m["msg"] != errNoPut {
		t.Fatalf("build-box: %v", m)
	}
	if n := dials.Load(); n != 0 {
		t.Fatalf("demo dialed herdr-core %d times", n)
	}
}
