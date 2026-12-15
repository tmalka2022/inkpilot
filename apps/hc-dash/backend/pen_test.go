package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func ev(typ, code uint16, val int32) []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint16(b[8:], typ)
	binary.LittleEndian.PutUint16(b[10:], code)
	binary.LittleEndian.PutUint32(b[12:], uint32(val))
	return b
}

func TestPenToScreenMatchesTapMapping(t *testing.T) {
	// rm-tap.py: rawX = 20966 - sy*20966/1872, rawY = sx*15725/1404
	sx, sy := 300, 1400
	x, y := penToScreen(20966-sy*20966/1872, sx*15725/1404)
	if x < sx-1 || x > sx+1 || y < sy-1 || y > sy+1 {
		t.Fatalf("got %d,%d want %d,%d", x, y, sx, sy)
	}
}

func TestReadPenStroke(t *testing.T) {
	var in bytes.Buffer
	w := func(b []byte) { in.Write(b) }
	// Hover (no touch) produces nothing.
	w(ev(evAbs, absX, 10000))
	w(ev(evAbs, absY, 5000))
	w(ev(evSyn, 0, 0))
	w(ev(evKey, btnTouch, 1))
	w(ev(evSyn, 0, 0))
	w(ev(evAbs, absX, 9990))
	w(ev(evSyn, 0, 0))
	w(ev(evKey, btnTouch, 0))
	w(ev(evSyn, 0, 0))
	w(ev(evAbs, absX, 9000))
	w(ev(evSyn, 0, 0))
	out := make(chan penPoint, 16)
	readPen(&in, out)
	close(out)
	var kinds []int
	for p := range out {
		kinds = append(kinds, p.kind)
	}
	if len(kinds) != 3 || kinds[0] != penDown || kinds[1] != penMove || kinds[2] != penUp {
		t.Fatalf("kinds = %v", kinds)
	}
}

func penKinds(in *bytes.Buffer) []int {
	out := make(chan penPoint, 16)
	readPen(in, out)
	close(out)
	var kinds []int
	for p := range out {
		kinds = append(kinds, p.kind)
	}
	return kinds
}

func TestReadPenIgnoresEraserAndMissingPosition(t *testing.T) {
	var in bytes.Buffer
	// Touch before any ABS_X/ABS_Y is not a stroke.
	in.Write(ev(evKey, btnTouch, 1))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evKey, btnTouch, 0))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evAbs, absX, 10000))
	in.Write(ev(evAbs, absY, 5000))
	in.Write(ev(evKey, btnRubber, 1))
	in.Write(ev(evKey, btnTouch, 1))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evAbs, absX, 9990))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evKey, btnTouch, 0))
	in.Write(ev(evKey, btnRubber, 0))
	in.Write(ev(evSyn, 0, 0))
	if k := penKinds(&in); len(k) != 0 {
		t.Fatalf("kinds = %v", k)
	}
}

func TestReadPenSynDroppedEndsStroke(t *testing.T) {
	var in bytes.Buffer
	in.Write(ev(evAbs, absX, 10000))
	in.Write(ev(evAbs, absY, 5000))
	in.Write(ev(evKey, btnTouch, 1))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evSyn, synDropped, 0))
	in.Write(ev(evAbs, absX, 9000))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evAbs, absX, 8000))
	in.Write(ev(evSyn, 0, 0))
	k := penKinds(&in)
	if len(k) != 2 || k[0] != penDown || k[1] != penUp {
		t.Fatalf("kinds = %v", k)
	}
}

func TestReadPenToolPenClearsStaleRubber(t *testing.T) {
	var in bytes.Buffer
	in.Write(ev(evAbs, absX, 10000))
	in.Write(ev(evAbs, absY, 5000))
	in.Write(ev(evKey, btnRubber, 1))
	in.Write(ev(evSyn, 0, 0))
	// The rubber release is lost in the drop.
	in.Write(ev(evSyn, synDropped, 0))
	in.Write(ev(evKey, btnRubber, 0))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evKey, btnToolPen, 1))
	in.Write(ev(evKey, btnTouch, 1))
	in.Write(ev(evSyn, 0, 0))
	in.Write(ev(evKey, btnTouch, 0))
	in.Write(ev(evSyn, 0, 0))
	k := penKinds(&in)
	if len(k) != 2 || k[0] != penDown || k[1] != penUp {
		t.Fatalf("kinds = %v", k)
	}
}

func TestPenBatcher(t *testing.T) {
	var out []string
	b := &penBatcher{out: func(s string) { out = append(out, s) }}
	if b.Add(penPoint{penDown, 1, 2}) {
		t.Fatal("a pen-down needs no timer")
	}
	if len(out) != 1 || out[0] != `{"s":[[0,1,2]],"t":"pen"}` {
		t.Fatalf("pen-down not sent at once: %q", out)
	}
	if !b.Add(penPoint{penMove, 3, 4}) {
		t.Fatal("the first move must arm the timer")
	}
	if b.Add(penPoint{penMove, 5, 6}) {
		t.Fatal("the timer was armed twice")
	}
	if len(out) != 1 {
		t.Fatalf("moves sent before the flush: %q", out)
	}
	b.Flush()
	if len(out) != 2 || out[1] != `{"s":[[1,3,4],[1,5,6]],"t":"pen"}` {
		t.Fatalf("flush = %q", out)
	}
	b.Flush()
	if len(out) != 2 {
		t.Fatalf("an empty flush wrote: %q", out)
	}
	// A pen-up carries the moves before it and leaves no timer wanted.
	if !b.Add(penPoint{penMove, 7, 8}) || b.Add(penPoint{penUp, 7, 8}) {
		t.Fatal("wrong timer requests around a pen-up")
	}
	if len(out) != 3 || out[2] != `{"s":[[1,7,8],[2,7,8]],"t":"pen"}` {
		t.Fatalf("pen-up = %q", out)
	}
	if !b.Add(penPoint{penMove, 9, 9}) {
		t.Fatal("a move after a pen-up must arm the timer again")
	}
	b.Reset()
	b.Flush()
	if len(out) != 3 {
		t.Fatalf("points of a closed page were sent: %q", out)
	}
	// A pen-down flushes moves that wait.
	b.Add(penPoint{penMove, 1, 1})
	b.Add(penPoint{penDown, 2, 2})
	if len(out) != 5 || out[3] != `{"s":[[1,1,1]],"t":"pen"}` || out[4] != `{"s":[[0,2,2]],"t":"pen"}` {
		t.Fatalf("pen-down after moves = %q", out)
	}
}

func TestPenSourceCloseEndsTheReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "event1")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip(err)
	}
	// Read-write, so that neither open waits for the other end.
	w, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	p, err := openPen(path)
	if err != nil {
		t.Fatal(err)
	}
	var in bytes.Buffer
	in.Write(ev(evAbs, absX, 10000))
	in.Write(ev(evAbs, absY, 5000))
	in.Write(ev(evKey, btnTouch, 1))
	in.Write(ev(evSyn, 0, 0))
	// More moves than the channel holds: the reader then waits on the channel, not on the device.
	for i := 0; i < cap(p.ch)+50; i++ {
		in.Write(ev(evAbs, absX, int32(9000-i)))
		in.Write(ev(evSyn, 0, 0))
	}
	if _, err := w.Write(in.Bytes()); err != nil {
		t.Fatal(err)
	}
	if got := <-p.ch; got.kind != penDown {
		t.Fatalf("first point = %+v", got)
	}
	p.Close()
	// A blocking read (a FIFO on macOS) returns on the next event; the evdev read returns at once.
	w.Write(ev(evSyn, 0, 0))
	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-p.ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("the reader did not stop after Close")
		}
	}
}

func TestOpenPenMissingDevice(t *testing.T) {
	if _, err := openPen(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("expected an error")
	}
}
