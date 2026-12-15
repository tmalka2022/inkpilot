package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
)

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message) }

type rpcMsg struct {
	ID     *int64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type notification struct {
	Method string
	Params json.RawMessage
}

// rpcConn speaks line-delimited JSON-RPC 2.0 to one `herdr-core connect`.
type rpcConn struct {
	w      io.Writer
	wmu    sync.Mutex
	nextID atomic.Int64
	mu     sync.Mutex
	pend   map[int64]chan rpcMsg
	notes  chan notification
	// overflow is set when a notification was dropped; the reader must resnapshot.
	overflow atomic.Bool
	done     chan struct{}
	err      error
	closer   func()
}

func newRPCConn(r io.Reader, w io.Writer, closer func()) *rpcConn {
	c := &rpcConn{
		w:      w,
		pend:   map[int64]chan rpcMsg{},
		notes:  make(chan notification, 4096),
		done:   make(chan struct{}),
		closer: closer,
	}
	go c.readLoop(r)
	return c
}

func (c *rpcConn) readLoop(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<16)
	var err error
	for {
		var line []byte
		line, err = br.ReadBytes('\n')
		if len(line) > 0 {
			var m rpcMsg
			if json.Unmarshal(line, &m) == nil {
				c.dispatch(m)
			}
		}
		if err != nil {
			break
		}
	}
	if err == io.EOF {
		err = errors.New("herdr-core connection closed")
	}
	c.mu.Lock()
	c.err = err
	for id, ch := range c.pend {
		close(ch)
		delete(c.pend, id)
	}
	c.mu.Unlock()
	close(c.done)
}

func (c *rpcConn) dispatch(m rpcMsg) {
	if m.ID == nil {
		select {
		case c.notes <- notification{m.Method, m.Params}:
		default:
			c.overflow.Store(true)
		}
		return
	}
	c.mu.Lock()
	ch := c.pend[*m.ID]
	delete(c.pend, *m.ID)
	c.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}

func (c *rpcConn) Done() <-chan struct{} { return c.done }

func (c *rpcConn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *rpcConn) Close() {
	if c.closer != nil {
		c.closer()
	}
}

func (c *rpcConn) Call(ctx context.Context, method string, params, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan rpcMsg, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return c.err
	}
	c.pend[id] = ch
	c.mu.Unlock()

	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	c.wmu.Lock()
	_, err = c.w.Write(append(b, '\n'))
	c.wmu.Unlock()
	if err != nil {
		c.mu.Lock()
		delete(c.pend, id)
		c.mu.Unlock()
		return err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return c.Err()
		}
		if m.Error != nil {
			return m.Error
		}
		if out != nil {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pend, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// spawnHC starts `<path> connect` and wraps its stdio.
func spawnHC(path string) (*rpcConn, error) {
	cmd := exec.Command(path, "connect")
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var once sync.Once
	closer := func() {
		once.Do(func() {
			stdin.Close()
			cmd.Process.Kill()
		})
	}
	c := newRPCConn(stdout, stdin, closer)
	go func() {
		<-c.done
		closer()
		cmd.Wait()
	}()
	return c, nil
}
