package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	tokenPath    = "/home/root/.config/hc-dash/token"
	bridgeAddr   = "127.0.0.1:8765"
	pingEvery    = 15 * time.Second
	readTimeout  = 45 * time.Second
	helloTimeout = 8 * time.Second // a dead USB tunnel accepts the dial but never answers
	usbSkip      = 60 * time.Second
	writeTimeout = 5 * time.Second
	minBackoff   = time.Second
	maxBackoff   = 10 * time.Second
	idleClose    = 30 * time.Second // the link stays this long after the last UI closed
	wakeGap      = 5 * time.Second
)

// dashFile is relative to the app root, which AppLoad uses as the working directory.
const dashFile = "ui/Dash.qml"

func mtime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "hc-dash-backend: "+format+"\n", args...)
}

type bridgeEvent struct {
	conn net.Conn // set on connect
	via  string   // set on connect: "usb" or "tailscale"
	line string   // set on a received line
	err  error    // set on disconnect or dial failure
}

// sayErr is an error whose text is fit for the header as it is.
type sayErr string

func (e sayErr) Error() string { return string(e) }

// linkErrText turns a link failure into words for the header; the raw error is in the log.
func linkErrText(err error) string {
	var say sayErr
	var ne net.Error
	switch {
	case errors.As(err, &say):
		return string(say)
	case errors.Is(err, net.ErrClosed):
		return "link closed"
	case errors.As(err, &ne) && ne.Timeout():
		return fmt.Sprintf("no answer from the bridge for %d s", int(readTimeout/time.Second))
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "the bridge closed the link"
	case errors.Is(err, bufio.ErrTooLong):
		return "a message from the bridge was too long"
	}
	return "link error"
}

// sleptBetween compares wall clocks, because the monotonic clock stops while the tablet sleeps.
func sleptBetween(last, now time.Time) bool {
	return now.Round(0).Sub(last.Round(0)) > wakeGap
}

type tsResult struct {
	st tsState
	ok bool
}

func main() {
	if len(os.Args) < 2 {
		logf("usage: entry <appload socket path>")
		os.Exit(2)
	}
	sp, err := dialSeqpacket(os.Args[1])
	if err != nil {
		logf("connect %s: %v", os.Args[1], err)
		os.Exit(1)
	}
	app := newApploadConn(sp)
	app.maxBody = sp.maxRecord()
	app.Dropped = func(typ int32, length int) {
		logf("AppLoad lost the body of a type %d message (%d bytes)", typ, length)
		app.Write(msgJSON, encode(map[string]string{"t": "error", "msg": fmt.Sprintf("a %d-byte message from the UI was lost", length)}))
	}
	logf("connected to AppLoad at %s (max record %d)", os.Args[1], app.maxBody)

	d := newDialer()
	go d.loop(session)
	run(app, d, idleClose)
	sp.Close()
}

// run is the event loop; it returns when AppLoad closes the socket or asks the backend to stop.
func run(app *apploadConn, d *dialer, idleAfter time.Duration) {
	uiCh := make(chan message, 16)
	go func() {
		for {
			m, err := app.Read()
			if err != nil {
				if err != io.EOF {
					logf("appload read: %v", err)
				}
				close(uiCh)
				return
			}
			uiCh <- m
		}
	}()

	var conn net.Conn
	closeWhy := "" // why the backend itself closed the link; shown in place of the raw error
	toUI := func(s string) {
		if err := app.Write(msgJSON, s); err != nil {
			logf("appload write: %v", err)
		}
	}
	toBridge := func(s string) bool {
		if conn == nil {
			return false
		}
		conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if _, err := io.WriteString(conn, s+"\n"); err != nil {
			logf("bridge write: %v", err)
			closeWhy = "the bridge did not take the data"
			conn.Close()
			conn = nil
			return false
		}
		return true
	}
	// drop closes the link at once, so that nothing writes to it and a returning UI dials again.
	drop := func(why string) {
		if conn != nil {
			closeWhy = why
			conn.Close()
			conn = nil
		}
	}
	r := newRelay(toUI, toBridge)
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	watch := time.NewTicker(time.Second)
	defer watch.Stop()
	lastTick := time.Now()
	dashMtime := mtime(dashFile)

	// Tailscale: poll its state, and run up/down when the UI asks.
	tsCh := make(chan tsResult, 4)
	tsDone := make(chan string, 1)
	ts := &tsTracker{}
	tsPoll := time.NewTimer(0)
	defer tsPoll.Stop()
	doTS := func(a tsAct) {
		if a.send {
			r.UI(ts.Line())
		}
		if a.closeLink && conn != nil {
			logf("tailscale is %s; closing the tailnet bridge link", ts.st.State)
			drop("Tailscale is off")
		}
		if a.dial {
			d.Kick()
		}
		if a.poll {
			go func() {
				st, ok := tsStatus(context.Background())
				tsCh <- tsResult{st, ok}
			}()
		}
	}

	// The digitizer is open only while a session page is open; it reports hover at 540 Hz.
	pb := &penBatcher{out: r.UI}
	var pen *penSource
	var penCh <-chan penPoint
	var penFlush <-chan time.Time
	penWant, penOK := false, true
	penCap := func() { r.UI(encode(map[string]any{"t": "pencap", "ok": penOK})) }
	setPen := func(want bool) {
		if want == penWant {
			return
		}
		penWant = want
		if !want {
			if pen != nil {
				pen.Close()
			}
			pen, penCh, penFlush = nil, nil, nil
			pb.Reset()
			return
		}
		p, err := openPen(penDevice)
		if err != nil {
			logf("pen: %v; the UI keeps mouse input", err)
		} else {
			pen, penCh = p, p.ch
		}
		if ok := err == nil; ok != penOK {
			penOK = ok
			penCap()
		}
	}

	r.onSync = func() {
		penCap()
		r.UI(ts.Line())
	}
	r.onLocal = func(t string) bool {
		if t != "ts_up" && t != "ts_down" {
			return false
		}
		if ts.Start() {
			r.UI(ts.Line())
			go func() { tsDone <- tsRun(context.Background(), t == "ts_up") }()
		}
		return true
	}

	// With no UI the backend goes quiet: no pen, no polls, and after idleAfter no bridge link.
	idle := time.NewTimer(idleAfter)
	idle.Stop()
	defer idle.Stop()
	active, parked := true, false
	settle := func() {
		setPen(r.openAddr != "")
		if r.frontend == active {
			return
		}
		active = r.frontend
		if !active {
			logf("no UI; the bridge link closes in %s", idleAfter)
			idle.Reset(idleAfter)
			return
		}
		idle.Stop()
		if parked {
			logf("the UI is back; dialing the bridge")
			parked = false
			d.paused.Store(false)
			ping.Reset(pingEvery)
			watch.Reset(time.Second)
			lastTick = time.Now()
		}
		if conn == nil {
			d.Kick()
		}
		dashMtime = mtime(dashFile)
		tsPoll.Reset(0)
	}

	for {
		select {
		case m, ok := <-uiCh:
			if !ok || m.Type == msgTerminate {
				logf("AppLoad closed; exiting")
				if conn != nil {
					conn.Close()
				}
				setPen(false)
				return
			}
			switch m.Type {
			case msgJSON:
				r.FromUI(m.Body)
			case msgNewCoordinator:
				r.NewFrontend()
			case msgLostCoordinator:
				if m.Body == "0" {
					r.NoFrontends()
				}
			}
			settle()
		case ev := <-d.ch:
			switch {
			case ev.conn != nil && parked:
				// This dial started before the link was parked.
				ev.conn.Close()
			case ev.conn != nil:
				conn, closeWhy = ev.conn, ""
				r.via = ev.via
				r.Connecting("authenticating via " + ev.via)
			case ev.err != nil:
				conn = nil
				why := closeWhy
				closeWhy = ""
				if why == "" {
					why = linkErrText(ev.err)
				}
				if parked {
					r.Connecting("")
				} else {
					r.Offline(why)
				}
			default:
				r.FromBridge(ev.line)
			}
		case p, ok := <-penCh:
			if !ok {
				// The reader failed; the next page open tries the device again.
				pen, penCh, penOK = nil, nil, false
				penCap()
				continue
			}
			if pb.Add(p) {
				penFlush = time.After(penBatchEvery)
			}
		case <-penFlush:
			pb.Flush()
		case <-tsPoll.C:
			doTS(tsAct{poll: ts.Poll()})
		case res := <-tsCh:
			act := ts.OnStatus(res.st, res.ok, r.via, conn != nil)
			if act.send {
				logf("tailscale: %s %s", ts.st.State, ts.st.IP)
			}
			doTS(act)
			if r.frontend {
				tsPoll.Reset(tsPollIdle)
			}
		case msg := <-tsDone:
			doTS(ts.OnDone(msg))
		case <-idle.C:
			if r.frontend || parked {
				continue
			}
			logf("no UI for %s; closing the bridge link", idleAfter)
			parked = true
			d.paused.Store(true)
			drop("")
			r.Connecting("")
			ping.Stop()
			watch.Stop()
		case <-ping.C:
			toBridge(`{"t":"ping"}`)
		case <-watch.C:
			// Not the time in the tick: a tick from before a stop can be old.
			now := time.Now()
			slept := sleptBetween(lastTick, now)
			lastTick = now
			if slept && !parked {
				logf("the tablet slept; dialing the bridge again")
				drop("the tablet slept")
				d.Kick()
			}
			if !r.frontend {
				continue
			}
			if t := mtime(dashFile); !t.Equal(dashMtime) {
				dashMtime = t
				logf("%s changed; asking the UI to reload", dashFile)
				r.UI(`{"t":"reload"}`)
			}
		}
	}
}

// dialer runs the bridge link; main pauses it while no UI is open, and kicks it to dial at once.
type dialer struct {
	ch       chan bridgeEvent
	kick     chan struct{}
	paused   atomic.Bool
	min, max time.Duration
}

func newDialer() *dialer {
	return &dialer{ch: make(chan bridgeEvent, 64), kick: make(chan struct{}, 1), min: minBackoff, max: maxBackoff}
}

func (d *dialer) Kick() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

// loop dials the bridge forever and reports connections, lines and failures.
func (d *dialer) loop(session func(chan<- bridgeEvent) (bool, error)) {
	backoff := d.min
	for {
		for d.paused.Load() {
			<-d.kick
		}
		authed, err := session(d.ch)
		if authed {
			backoff = d.min
		}
		d.ch <- bridgeEvent{err: err}
		if d.paused.Load() {
			logf("bridge: %v; no dial while no UI is open", err)
			continue
		}
		logf("bridge: %v; retry in %s", err, backoff)
		select {
		case <-time.After(backoff):
			if !authed {
				backoff = min(backoff*2, d.max)
			}
		case <-d.kick:
			backoff = d.min
		}
	}
}

// session runs one bridge connection and reports whether the bridge accepted the hello.
func session(ch chan<- bridgeEvent) (bool, error) {
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		logf("token: %v", err)
		return false, sayErr("no token on the tablet")
	}
	conn, via, err := dialBridge()
	if err != nil {
		return false, err
	}
	authed, err := runSession(conn, via, strings.TrimSpace(string(raw)), ch)
	if !authed && via == "usb" && errors.Is(err, os.ErrDeadlineExceeded) {
		logf("no hello answer over USB; using the tailnet for %s", usbSkip)
		skipUSBUntil.Store(time.Now().Add(usbSkip).UnixNano())
	}
	return authed, err
}

func runSession(conn net.Conn, via, token string, ch chan<- bridgeEvent) (bool, error) {
	defer conn.Close()
	hello, _ := json.Marshal(map[string]any{"t": "hello", "token": token, "proto": 1})
	conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := conn.Write(append(hello, '\n')); err != nil {
		logf("bridge hello: %v", err)
		return false, sayErr("the bridge did not take the data")
	}
	ch <- bridgeEvent{conn: conn, via: via}

	authed := false
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for {
		if authed {
			conn.SetReadDeadline(time.Now().Add(readTimeout))
		} else {
			conn.SetReadDeadline(time.Now().Add(helloTimeout))
		}
		if !sc.Scan() {
			break
		}
		line := sc.Text()
		if !authed && msgType(line) == "hello_ok" {
			authed = true
		}
		ch <- bridgeEvent{line: line}
	}
	if err := sc.Err(); err != nil {
		return authed, err
	}
	if !authed {
		return false, sayErr("the bridge closed the link (bad token?)")
	}
	return true, sayErr("the bridge closed the link")
}
