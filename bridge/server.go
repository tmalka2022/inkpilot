package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"reflect"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	protoVersion = 1
	helloTimeout = 10 * time.Second
	// The backend pings every 15 s; silence for longer means a dead link.
	idleTimeout = 45 * time.Second

	defaultScreenInterval = 2 * time.Second
)

type Server struct {
	token    string
	src      Source
	interval time.Duration
	seq      atomic.Uint64
	// transcribe turns an ink PNG into text; tests replace it.
	transcribe Transcriber

	start sync.Once

	mu      sync.Mutex
	clients map[*client]struct{}
	last    []Session
	lastSeq uint64
	coreUp  bool
	coreMsg string
}

func NewServer(token string, src Source, interval time.Duration) *Server {
	return &Server{token: token, src: src, interval: interval, transcribe: commandTranscriber(""),
		clients: map[*client]struct{}{}, last: []Session{}}
}

// Start runs the broadcast loops once; every listener shares them.
func (s *Server) Start(ctx context.Context) {
	s.start.Do(func() {
		go s.broadcast(ctx)
		go s.coreWatch(ctx)
	})
}

func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.Start(ctx)
	return s.serveListener(ctx, ln)
}

// serveListener accepts clients from one listener until it fails for good; it closes ln.
func (s *Server) serveListener(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	defer ln.Close()
	pause := 5 * time.Millisecond
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var en syscall.Errno
			if !errors.As(err, &en) || !en.Temporary() {
				return err
			}
			// Out of file descriptors and the like: the listener is still good.
			log.Printf("accept on %s: %v; retry in %s", ln.Addr(), err, pause)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(pause):
			}
			pause = min(pause*2, time.Second)
			continue
		}
		pause = 5 * time.Millisecond
		go s.handle(ctx, conn)
	}
}

var listenRetryMin, listenRetryMax = 5 * time.Second, 30 * time.Second

// serveRetry keeps one listener up: it listens again after an error, so Tailscale may start late or restart.
func (s *Server) serveRetry(ctx context.Context, name string, listen func() (net.Listener, error)) {
	backoff, lastErr := listenRetryMin, ""
	for ctx.Err() == nil {
		ln, err := listen()
		if err == nil {
			log.Printf("hc-bridge listening on %s (%s)", ln.Addr(), name)
			lastErr = ""
			start := time.Now()
			err = s.serveListener(ctx, ln)
			if time.Since(start) > time.Minute {
				backoff = listenRetryMin
			}
		}
		if ctx.Err() != nil {
			return
		}
		if msg := fmt.Sprint(err); msg != lastErr {
			lastErr = msg
			log.Printf("%s listener: %v; the bridge tries again", name, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, listenRetryMax)
	}
}

// coreLocked refreshes the herdr-core state from the source and reports a change; the caller holds s.mu.
func (s *Server) coreLocked() (msg map[string]any, changed bool) {
	up, text := s.src.CoreState()
	changed = up != s.coreUp || text != s.coreMsg
	s.coreUp, s.coreMsg = up, text
	return map[string]any{"t": "core", "up": up, "msg": text}, changed
}

// coreWatch tells every client when herdr-core goes down or comes back, so old cards do not look live.
func (s *Server) coreWatch(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.src.CoreChanged():
		}
		s.mu.Lock()
		if m, changed := s.coreLocked(); changed {
			for c := range s.clients {
				c.send(m)
			}
		}
		s.mu.Unlock()
	}
}

// broadcast sends the session list after each change, at most once per second.
func (s *Server) broadcast(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.src.SessionsChanged():
		}
		items := s.src.Sessions()
		s.mu.Lock()
		if !reflect.DeepEqual(items, s.last) {
			s.last = items
			s.lastSeq = s.seq.Add(1)
			for c := range s.clients {
				c.send(map[string]any{"t": "sessions", "items": items, "seq": s.lastSeq})
			}
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

type inMsg struct {
	T       string      `json:"t"`
	Token   string      `json:"token"`
	Proto   int         `json:"proto"`
	Addr    string      `json:"addr"`
	ID      string      `json:"id"`
	Text    string      `json:"text"`
	Strokes [][]float64 `json:"strokes"`
	Key     string      `json:"key"`
	Mode    string      `json:"mode"`
}

type client struct {
	conn net.Conn
	out  chan []byte
	page chan string
	keyq chan inMsg
	done chan struct{}
	once sync.Once

	ink         inkJob
	transcripts ledger
	openAddr    string // touched only by the reader loop
}

func (c *client) close() {
	c.once.Do(func() {
		close(c.done)
		c.conn.Close()
	})
}

// send queues one message; a client that cannot keep up is dropped.
func (c *client) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case c.out <- append(b, '\n'):
	case <-c.done:
	default:
		log.Printf("client %s: too slow, dropping", c.conn.RemoteAddr())
		c.close()
	}
}

func (c *client) setPage(addr string) {
	select {
	case <-c.page:
	default:
	}
	c.page <- addr
}

func (c *client) writer() {
	for {
		select {
		case <-c.done:
			return
		case b := <-c.out:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := c.conn.Write(b); err != nil {
				c.close()
				return
			}
		}
	}
}

func (s *Server) handle(ctx context.Context, conn net.Conn) {
	c := &client{conn: conn, out: make(chan []byte, 256), page: make(chan string, 1), keyq: make(chan inMsg, 16), done: make(chan struct{})}
	defer c.close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 4096), 4<<20)

	conn.SetReadDeadline(time.Now().Add(helloTimeout))
	if !sc.Scan() {
		return
	}
	var hello inMsg
	if json.Unmarshal(sc.Bytes(), &hello) != nil || hello.T != "hello" || !tokenOK(s.token, hello.Token) {
		log.Printf("client %s: bad hello, closing", conn.RemoteAddr())
		return
	}
	go c.writer()
	if hello.Proto != protoVersion {
		c.send(map[string]any{"t": "error", "msg": "unsupported proto"})
		time.Sleep(100 * time.Millisecond)
		return
	}
	log.Printf("client %s: connected", conn.RemoteAddr())
	defer log.Printf("client %s: gone", conn.RemoteAddr())

	c.send(map[string]any{"t": "hello_ok", "proto": protoVersion, "core": s.src.CoreName()})
	s.mu.Lock()
	s.clients[c] = struct{}{}
	core, changed := s.coreLocked()
	for cl := range s.clients {
		if changed || cl == c {
			cl.send(core)
		}
	}
	c.send(map[string]any{"t": "sessions", "items": s.last, "seq": s.lastSeq})
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, c)
		s.mu.Unlock()
	}()
	go s.pager(ctx, c)
	go s.keyWorker(ctx, c)
	defer c.ink.stop()

	for {
		conn.SetReadDeadline(time.Now().Add(idleTimeout))
		if !sc.Scan() {
			return
		}
		var m inMsg
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			c.send(map[string]any{"t": "error", "msg": "bad json"})
			continue
		}
		switch m.T {
		case "open":
			if m.Addr != c.openAddr {
				dropKeys(c)
			}
			c.openAddr = m.Addr
			c.setPage(m.Addr)
		case "close":
			dropKeys(c)
			c.openAddr = ""
			c.setPage("")
		case "ping":
			c.send(map[string]any{"t": "pong"})
		case "ink":
			s.handleInk(ctx, c, m)
		case "send":
			s.handleSend(ctx, c, m)
		case "key":
			s.handleKey(c, m)
		default:
			c.send(map[string]any{"t": "error", "msg": "unknown type: " + m.T})
		}
	}
}

// pager polls terminal.read for the open page and sends screen only on change.
func (s *Server) pager(ctx context.Context, c *client) {
	tick := time.NewTicker(s.interval)
	defer tick.Stop()
	var addr, lastText, lastErr string
	sent := false
	poll := func() {
		if addr == "" {
			return
		}
		text, err := s.src.Read(ctx, addr)
		if err != nil {
			// The next good read must send a screen again, because that clears the error on the page.
			sent = false
			if msg := plainErr(err); msg != lastErr {
				lastErr = msg
				log.Printf("client %s: read %s: %v", c.conn.RemoteAddr(), addr, err)
				c.send(map[string]any{"t": "error", "what": "screen", "addr": addr, "msg": msg})
			}
			return
		}
		lastErr = ""
		if sent && text == lastText {
			return
		}
		lastText, sent = text, true
		c.send(map[string]any{"t": "screen", "addr": addr, "text": text, "seq": s.seq.Add(1)})
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case addr = <-c.page:
			lastText, lastErr, sent = "", "", false
			poll()
		case <-tick.C:
			poll()
		}
	}
}
