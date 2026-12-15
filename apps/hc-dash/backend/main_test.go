package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestLinkErrText(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{&net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}, "link closed"},
		{&net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}, "no answer from the bridge for 45 s"},
		{&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, "the bridge closed the link"},
		{&net.OpError{Op: "write", Net: "tcp", Err: os.NewSyscallError("write", syscall.EPIPE)}, "the bridge closed the link"},
		{io.EOF, "the bridge closed the link"},
		{io.ErrUnexpectedEOF, "the bridge closed the link"},
		{bufio.ErrTooLong, "a message from the bridge was too long"},
		{sayErr("bridge unreachable (is the USB tunnel up?)"), "bridge unreachable (is the USB tunnel up?)"},
		{fmt.Errorf("dial: %w", sayErr("bridge.conf: addr needs socks")), "bridge.conf: addr needs socks"},
		{errors.New("read tcp 127.0.0.1:53422->127.0.0.1:8765: something new"), "link error"},
	}
	for _, c := range cases {
		if got := linkErrText(c.err); got != c.want {
			t.Errorf("%v: got %q, want %q", c.err, got, c.want)
		}
	}
}

func TestSleptBetween(t *testing.T) {
	start := time.Now()
	if sleptBetween(start, start.Add(time.Second)) {
		t.Fatal("a 1 s tick is not a sleep")
	}
	// After a sleep the wall clock is far ahead while the monotonic clock moved by one tick.
	woke := time.Unix(0, start.UnixNano()).Add(10 * time.Minute)
	if !sleptBetween(start, woke) {
		t.Fatal("a 10 min wall-clock gap is a sleep")
	}
	if sleptBetween(woke, start) {
		t.Fatal("a clock step back is not a sleep")
	}
}

// pipeBridge runs serve on the far end of a pipe, after it read the hello line.
func pipeBridge(t *testing.T, serve func(c net.Conn, hello map[string]any)) net.Conn {
	t.Helper()
	near, far := net.Pipe()
	go func() {
		defer far.Close()
		line, err := bufio.NewReader(far).ReadBytes('\n')
		if err != nil {
			return
		}
		var hello map[string]any
		json.Unmarshal(line, &hello)
		serve(far, hello)
	}()
	return near
}

func events(ch chan bridgeEvent) (conns int, lines []string) {
	close(ch)
	for ev := range ch {
		if ev.conn != nil {
			conns++
		} else {
			lines = append(lines, ev.line)
		}
	}
	return
}

func TestSessionBadToken(t *testing.T) {
	conn := pipeBridge(t, func(net.Conn, map[string]any) {})
	ch := make(chan bridgeEvent, 16)
	authed, err := runSession(conn, "usb", "wrong", ch)
	if authed || linkErrText(err) != "the bridge closed the link (bad token?)" {
		t.Fatalf("authed = %v, err = %v", authed, err)
	}
	if conns, lines := events(ch); conns != 1 || len(lines) != 0 {
		t.Fatalf("events: %d conns, lines %q", conns, lines)
	}
}

func TestSessionHelloOKThenBridgeCloses(t *testing.T) {
	var hello map[string]any
	conn := pipeBridge(t, func(c net.Conn, h map[string]any) {
		hello = h
		io.WriteString(c, `{"t":"hello_ok","proto":1,"core":"x"}`+"\n"+`{"t":"sessions","items":[],"seq":1}`+"\n")
	})
	ch := make(chan bridgeEvent, 16)
	authed, err := runSession(conn, "tailscale", "secret", ch)
	if !authed || linkErrText(err) != "the bridge closed the link" {
		t.Fatalf("authed = %v, err = %v", authed, err)
	}
	if hello["t"] != "hello" || hello["token"] != "secret" || hello["proto"] != float64(1) {
		t.Fatalf("hello = %v", hello)
	}
	conns, lines := events(ch)
	expect(t, "lines", lines, []string{`{"t":"hello_ok","proto":1,"core":"x"}`, `{"t":"sessions","items":[],"seq":1}`})
	if conns != 1 {
		t.Fatalf("conns = %d", conns)
	}
}

func TestSessionHelloNotTaken(t *testing.T) {
	near, far := net.Pipe()
	far.Close()
	ch := make(chan bridgeEvent, 16)
	authed, err := runSession(near, "usb", "secret", ch)
	if authed || linkErrText(err) != "the bridge did not take the data" {
		t.Fatalf("authed = %v, err = %v", authed, err)
	}
	if conns, _ := events(ch); conns != 0 {
		t.Fatal("a connection was reported before the hello left")
	}
}

// The backend closes its own TCP link when Tailscale stops; that must not read as a raw Go error.
func TestSessionClosedByTheBackend(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		bufio.NewReader(c).ReadBytes('\n')
		io.WriteString(c, `{"t":"hello_ok","proto":1}`+"\n")
		io.Copy(io.Discard, c)
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan bridgeEvent, 16)
	go func() {
		for ev := range ch {
			if ev.line != "" {
				conn.Close()
			}
		}
	}()
	authed, err := runSession(conn, "tailscale", "secret", ch)
	close(ch)
	if !authed || !errors.Is(err, net.ErrClosed) || linkErrText(err) != "link closed" {
		t.Fatalf("authed = %v, err = %v, text = %q", authed, err, linkErrText(err))
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal(what)
}

func TestDialerPauseAndKick(t *testing.T) {
	d := newDialer()
	d.min, d.max = time.Hour, time.Hour
	var calls atomic.Int32
	go func() {
		for range d.ch {
		}
	}()
	go d.loop(func(chan<- bridgeEvent) (bool, error) {
		calls.Add(1)
		return false, sayErr("bridge unreachable")
	})
	eventually(t, "no first dial", func() bool { return calls.Load() == 1 })

	// A kick ends the backoff wait.
	d.Kick()
	eventually(t, "a kick did not dial", func() bool { return calls.Load() == 2 })

	// Paused: a kick does not dial.
	d.paused.Store(true)
	d.Kick()
	eventually(t, "the kick was not taken", func() bool { return len(d.kick) == 0 })
	d.Kick()
	eventually(t, "the kick was not taken", func() bool { return len(d.kick) == 0 })
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d dials, want 2: a paused dialer dialed", n)
	}

	d.paused.Store(false)
	d.Kick()
	// Not ==: the loop can take this kick after it saw the pause end, and then dial twice.
	eventually(t, "no dial after the pause", func() bool { return calls.Load() >= 3 })
}
