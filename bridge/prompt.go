package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
)

const maxTranscripts = 64

const errNotOpen = "that session is not open"

type transcriptEntry struct {
	addr, text string
	used       bool
}

// ledger remembers the transcripts one client got, so only a shown, unedited transcript can be sent, once.
type ledger struct {
	mu    sync.Mutex
	m     map[string]*transcriptEntry
	order []string
}

func (l *ledger) add(id, addr, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]*transcriptEntry{}
	}
	old, ok := l.m[id]
	if !ok {
		l.order = append(l.order, id)
	}
	// A sent id stays sent, even if the UI reuses it.
	l.m[id] = &transcriptEntry{addr: addr, text: text, used: ok && old.used}
	for len(l.order) > maxTranscripts {
		delete(l.m, l.order[0])
		l.order = l.order[1:]
	}
}

// take marks the transcript as sent; it fails unless id, addr and text match an unsent transcript.
func (l *ledger) take(id, addr, text string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.m[id]
	switch {
	case text == "":
		return errors.New("empty text")
	case e == nil:
		return errors.New("no transcript with this id")
	case e.used:
		return errors.New("this transcript was already sent")
	case e.addr != addr:
		return errors.New("addr does not match the transcript")
	case e.text != text:
		return errors.New("text does not match the transcript")
	}
	e.used = true
	return nil
}

// release makes id sendable again; call it only when the text surely did not reach the terminal.
func (l *ledger) release(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.m[id]; e != nil {
		e.used = false
	}
}

// inkJob tracks the one transcription a client may run.
type inkJob struct {
	mu     sync.Mutex
	gen    uint64
	cancel context.CancelFunc
}

// start cancels the running job and returns a context and generation for the new one.
func (j *inkJob) start(parent context.Context) (context.Context, uint64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cancel != nil {
		j.cancel()
	}
	ctx, cancel := context.WithCancel(parent)
	j.gen++
	j.cancel = cancel
	return ctx, j.gen
}

// finish releases the job; it reports false if a newer job replaced it.
func (j *inkJob) finish(gen uint64) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if gen != j.gen {
		return false
	}
	j.cancel()
	j.cancel = nil
	return true
}

func (j *inkJob) stop() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cancel != nil {
		j.cancel()
		j.cancel = nil
	}
	j.gen++
}

func (s *Server) handleInk(ctx context.Context, c *client, m inMsg) {
	if m.Addr == "" || m.ID == "" {
		c.send(map[string]any{"t": "error", "addr": m.Addr, "id": m.ID, "msg": "ink: addr and id are required"})
		return
	}
	if m.Addr != c.openAddr {
		c.send(map[string]any{"t": "error", "addr": m.Addr, "id": m.ID, "msg": "ink refused: " + errNotOpen})
		return
	}
	switch m.Mode {
	case "", "text":
	case "drawing":
		s.handleDrawing(ctx, c, m)
		return
	default:
		c.send(map[string]any{"t": "error", "addr": m.Addr, "id": m.ID, "msg": "ink refused: unknown mode"})
		return
	}
	jctx, gen := c.ink.start(ctx)
	c.send(map[string]any{"t": "busy", "addr": m.Addr, "id": m.ID, "what": "transcribing"})
	go func() {
		text, err := transcribeInk(jctx, s.transcribe, m.Strokes)
		if !c.ink.finish(gen) {
			return
		}
		if err != nil {
			log.Printf("client %s: ink %s: %v", c.conn.RemoteAddr(), m.ID, err)
			c.send(map[string]any{"t": "error", "addr": m.Addr, "id": m.ID, "msg": err.Error()})
			return
		}
		c.transcripts.add(m.ID, m.Addr, text)
		c.send(map[string]any{"t": "transcript", "addr": m.Addr, "id": m.ID, "text": text})
	}()
}

func (s *Server) handleSend(ctx context.Context, c *client, m inMsg) {
	if m.Addr == "" || m.Addr != c.openAddr {
		c.send(map[string]any{"t": "error", "addr": m.Addr, "id": m.ID, "msg": fmt.Sprintf("send %s refused: %s", m.ID, errNotOpen)})
		return
	}
	if err := c.transcripts.take(m.ID, m.Addr, m.Text); err != nil {
		c.send(map[string]any{"t": "error", "addr": m.Addr, "id": m.ID, "msg": fmt.Sprintf("send %s refused: %v", m.ID, err)})
		return
	}
	c.send(map[string]any{"t": "busy", "addr": m.Addr, "id": m.ID, "what": "sending"})
	go func() {
		r, err := s.src.Send(ctx, m.Addr, m.Text)
		out := map[string]any{"t": "sent", "addr": m.Addr, "id": m.ID, "ok": err == nil}
		if err == nil {
			out["msg"] = fmt.Sprintf("turn %d", r.Turn)
		} else if retry, msg := sendFailure(err); retry {
			c.transcripts.release(m.ID)
			out["retry"], out["msg"] = true, msg
		} else {
			out["unknown"], out["msg"] = true, msg
		}
		log.Printf("client %s: send %s to %s: ok=%v %v (%v)", c.conn.RemoteAddr(), m.ID, m.Addr, err == nil, out["msg"], err)
		c.send(out)
	}()
}
