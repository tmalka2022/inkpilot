package main

import (
	"bufio"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// chanRecords is a blocking recordConn: the test plays AppLoad.
type chanRecords struct {
	in chan []byte
	mu sync.Mutex
	ui []string
}

func (c *chanRecords) ReadRecord(buf []byte) (int, error) {
	rec, ok := <-c.in
	if !ok {
		return 0, nil
	}
	return copy(buf, rec), nil
}

func (c *chanRecords) WriteRecord(rec []byte) error {
	if len(rec) != headerSize || rec[0] != msgJSON {
		c.mu.Lock()
		c.ui = append(c.ui, string(rec))
		c.mu.Unlock()
	}
	return nil
}

func (c *chanRecords) Close() error { return nil }

func (c *chanRecords) send(typ int32, body string) {
	c.in <- encodeHeader(typ, len(body))
	c.in <- []byte(body)
}

// mark returns the count of UI lines so far; since returns the lines after a mark.
func (c *chanRecords) mark() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.ui)
}

func (c *chanRecords) since(mark int) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.ui[mark:]...)
}

func has(lines []string, parts ...string) bool {
	for _, l := range lines {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(l, p)
		}
		if ok {
			return true
		}
	}
	return false
}

// loopBridge is a fake bridge for the dialer: every dial gets a pipe that says hello_ok and a sessions line.
type loopBridge struct {
	mu    sync.Mutex
	dials int
	ended int      // links that the backend or the test closed
	got   []string // lines from the backend after the hello
	conn  net.Conn // far end of the live link
}

func (b *loopBridge) session(ch chan<- bridgeEvent) (bool, error) {
	near, far := net.Pipe()
	b.mu.Lock()
	b.dials++
	b.conn = far
	b.mu.Unlock()
	go func() {
		defer func() {
			far.Close()
			b.mu.Lock()
			b.ended++
			b.mu.Unlock()
		}()
		sc := bufio.NewScanner(far)
		if !sc.Scan() {
			return
		}
		io.WriteString(far, `{"t":"hello_ok","proto":1}`+"\n"+`{"t":"sessions","items":[],"seq":1}`+"\n")
		for sc.Scan() {
			b.mu.Lock()
			b.got = append(b.got, sc.Text())
			b.mu.Unlock()
		}
	}()
	return runSession(near, "usb", "token", ch)
}

func (b *loopBridge) count() (dials, ended int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dials, b.ended
}

func (b *loopBridge) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.got...)
}

func (b *loopBridge) push(line string) {
	b.mu.Lock()
	c := b.conn
	b.mu.Unlock()
	io.WriteString(c, line+"\n")
}

func TestRunGoesQuietWithoutAFrontend(t *testing.T) {
	rc := &chanRecords{in: make(chan []byte)}
	app := newApploadConn(rc)
	br := &loopBridge{}
	d := newDialer()
	d.min, d.max = 5*time.Millisecond, 5*time.Millisecond
	go d.loop(br.session)
	done := make(chan struct{})
	go func() {
		run(app, d, 80*time.Millisecond)
		close(done)
	}()

	// The app starts with a frontend: the link state and the sessions reach it without a sync.
	eventually(t, "no online link at the start", func() bool {
		l := rc.since(0)
		return has(l, `"t":"link"`, `"state":"online"`) && has(l, `"t":"sessions"`, `"seq":1`)
	})

	m := rc.mark()
	rc.send(msgJSON, `{"t":"sync"}`)
	eventually(t, "no replay after sync", func() bool {
		l := rc.since(m)
		return has(l, `"t":"link"`, `"state":"online"`, `"via":"usb"`) && has(l, `"t":"sessions"`) && has(l, `"t":"pencap"`, `"ok":true`) && has(l, `"t":"ts"`)
	})

	rc.send(msgJSON, `{"t":"open","addr":"w1/t1"}`)
	eventually(t, "open did not reach the bridge", func() bool { return has(br.lines(), `"t":"open"`, `"addr":"w1/t1"`) })

	// A hot-reloaded Dash sends sync: the page of the old Dash closes.
	rc.send(msgJSON, `{"t":"sync"}`)
	eventually(t, "sync did not close the page", func() bool { return has(br.lines(), `"t":"close"`) })
	rc.send(msgJSON, `{"t":"open","addr":"w1/t2"}`)
	eventually(t, "second open did not reach the bridge", func() bool { return has(br.lines(), `"addr":"w1/t2"`) })

	// The last UI unloads: the page closes, AppLoad gets no more writes, and the link closes after the idle time.
	closes := strings.Count(strings.Join(br.lines(), "\n"), `"t":"close"`)
	rc.send(msgLostCoordinator, "0")
	eventually(t, "the page stayed open after the UI unloaded", func() bool {
		return strings.Count(strings.Join(br.lines(), "\n"), `"t":"close"`) == closes+1
	})
	m = rc.mark()
	br.push(`{"t":"sessions","items":[],"seq":2}`)
	br.push(`{"t":"screen","addr":"w1/t2","text":"x","seq":3}`)
	eventually(t, "the link stayed open with no UI", func() bool {
		_, ended := br.count()
		return ended == 1
	})
	dials, _ := br.count()
	if dials != 1 {
		t.Fatalf("%d dials before the UI unloaded, want 1", dials)
	}
	time.Sleep(60 * time.Millisecond)
	if n, _ := br.count(); n != dials {
		t.Fatalf("%d dials with no UI", n-dials)
	}
	if l := rc.since(m); len(l) != 0 {
		t.Fatalf("writes to AppLoad with no UI: %q", l)
	}

	// The UI opens again: it gets the sessions cached while it was away, and the backend dials.
	rc.send(msgNewCoordinator, "1")
	rc.send(msgJSON, `{"t":"sync"}`)
	eventually(t, "no cached sessions for the new UI", func() bool {
		l := rc.since(m)
		return has(l, `"t":"link"`, `"state":"connecting"`) && has(l, `"t":"sessions"`, `"seq":2`) && !has(l, `"t":"screen"`)
	})
	eventually(t, "no dial after the UI came back", func() bool {
		n, _ := br.count()
		return n == dials+1 && has(rc.since(m), `"t":"link"`, `"state":"online"`)
	})
	if has(rc.since(m), `"state":"offline"`) {
		t.Fatalf("the parked link was shown as offline: %q", rc.since(m))
	}

	close(rc.in)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("run did not return when AppLoad closed the socket")
	}
	d.paused.Store(true)
}

// The UI can return just as the idle time ends; the dialer must not stay paused with no link.
func TestRunDialsWhenTheUIReturnsAsTheLinkParks(t *testing.T) {
	rc := &chanRecords{in: make(chan []byte)}
	app := newApploadConn(rc)
	br := &loopBridge{}
	d := newDialer()
	d.min, d.max = time.Hour, time.Hour
	go d.loop(br.session)
	const idleAfter = 3 * time.Millisecond
	go run(app, d, idleAfter)
	eventually(t, "no online link at the start", func() bool { return has(rc.since(0), `"state":"online"`) })

	for i := 0; i < 150; i++ {
		rc.send(msgLostCoordinator, "0")
		time.Sleep(idleAfter + time.Duration(i%5-2)*100*time.Microsecond)
		m := rc.mark()
		rc.send(msgNewCoordinator, "1")
		eventually(t, "no link after the UI came back", func() bool { return has(rc.since(m), `"state":"online"`) })
	}
	close(rc.in)
	d.paused.Store(true)
}
