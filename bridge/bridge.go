package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const relistEvery = 30 * time.Second

// Bridge keeps the herdr-core connections alive and the Store current.
type Bridge struct {
	dial  func() (*rpcConn, error)
	store *Store
	rpc   atomic.Pointer[rpcConn]
	core  atomic.Value

	upMu    sync.Mutex
	up      bool
	downMsg string
	// coreChanged gets a token on each change of the core state.
	coreChanged chan struct{}
}

func NewBridge(dial func() (*rpcConn, error), store *Store) *Bridge {
	b := &Bridge{dial: dial, store: store, downMsg: errNotConnected.Error(), coreChanged: make(chan struct{}, 1)}
	b.core.Store("")
	return b
}

func (b *Bridge) CoreName() string { return b.core.Load().(string) }

func (b *Bridge) CoreChanged() <-chan struct{} { return b.coreChanged }

func (b *Bridge) Sessions() []Session { return b.store.Sessions() }

func (b *Bridge) SessionsChanged() <-chan struct{} { return b.store.changed }

// CoreState reports whether the Store is live; msg says why not.
func (b *Bridge) CoreState() (up bool, msg string) {
	b.upMu.Lock()
	defer b.upMu.Unlock()
	return b.up, b.downMsg
}

func (b *Bridge) setCore(up bool, msg string) {
	b.upMu.Lock()
	b.up, b.downMsg = up, msg
	b.upMu.Unlock()
	select {
	case b.coreChanged <- struct{}{}:
	default:
	}
}

func (b *Bridge) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := b.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		b.setCore(false, plainErr(err))
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		log.Printf("herdr-core: %v; restart in %s", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

type helloResult struct {
	Core struct {
		Name string `json:"name"`
	} `json:"core"`
}

type snapshot struct {
	Seq       uint64           `json:"seq"`
	Terminals []map[string]any `json:"terminals"`
}

type event struct {
	Seq      uint64         `json:"seq"`
	Terminal string         `json:"terminal"`
	Type     string         `json:"type"`
	Data     map[string]any `json:"data"`
}

// patchFields lists the Terminal fields that each event type sets; a turn event also has `state`, but that is the status word.
var patchFields = map[string][]string{
	"status": {"status", "records", "reported", "status_ms"},
	"turn":   {"turn"},
	"title":  {"title"},
	"labels": {"labels"},
	"size":   {"cols", "rows"},
	"keep":   {"keep"},
}

// patchOf returns the Terminal fields in an event; an empty result means the Store needs a fresh list.
func patchOf(ev event) map[string]any {
	out := map[string]any{}
	for _, k := range patchFields[ev.Type] {
		if v, ok := ev.Data[k]; ok {
			out[k] = v
		}
	}
	return out
}

func callT(ctx context.Context, c *rpcConn, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.Call(ctx, method, params, out)
}

func (b *Bridge) runOnce(ctx context.Context) error {
	// A plain-mode connection carries only notifications after events.subscribe, so requests use a second one.
	rpc, err := b.dial()
	if err != nil {
		return err
	}
	defer rpc.Close()
	sub, err := b.dial()
	if err != nil {
		return err
	}
	defer sub.Close()

	var hr helloResult
	if err := callT(ctx, rpc, "hello", map[string]any{}, &hr); err != nil {
		return err
	}
	b.core.Store(hr.Core.Name)
	if err := callT(ctx, sub, "hello", map[string]any{}, nil); err != nil {
		return err
	}
	var snap snapshot
	if err := callT(ctx, sub, "events.subscribe", map[string]any{}, &snap); err != nil {
		return err
	}
	b.store.Replace(snap.Terminals)
	minSeq := snap.Seq
	b.rpc.Store(rpc)
	defer b.rpc.Store(nil)
	b.setCore(true, "")
	log.Printf("herdr-core %q: %d terminals", hr.Core.Name, len(snap.Terminals))

	relist := func() {
		var lr snapshot
		if err := callT(ctx, rpc, "terminal.list", map[string]any{}, &lr); err != nil {
			log.Printf("terminal.list: %v", err)
			return
		}
		b.store.Replace(lr.Terminals)
	}
	tick := time.NewTicker(relistEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-rpc.Done():
			return rpc.Err()
		case <-sub.Done():
			return sub.Err()
		case <-tick.C:
			relist()
		case n := <-sub.notes:
			if sub.overflow.Swap(false) {
				// Buffered events are older than the dropped ones; drop them too so the fresh list wins.
				for len(sub.notes) > 0 {
					<-sub.notes
				}
				relist()
				continue
			}
			switch n.Method {
			case "heartbeat":
			case "event":
				var ev event
				if json.Unmarshal(n.Params, &ev) != nil || ev.Seq <= minSeq {
					continue
				}
				if ev.Type == "doc" {
					continue
				}
				if p := patchOf(ev); len(p) == 0 || !b.store.Patch(ev.Terminal, p) {
					relist()
				}
			case "missed":
				var ms snapshot
				if json.Unmarshal(n.Params, &ms) == nil && ms.Terminals != nil {
					b.store.Replace(ms.Terminals)
					minSeq = ms.Seq
				} else {
					relist()
				}
			default:
				relist()
			}
		}
	}
}

const sendTimeout = 90 * time.Second

var errNotConnected = errors.New("herdr-core is not connected")

type sendResult struct {
	Turn    uint64  `json:"turn"`
	Status  *string `json:"status"`
	Started *bool   `json:"started"`
}

// Send pastes text into a terminal and presses Enter; herdr-core may hold it up to ~60 s while a person types.
func (b *Bridge) Send(ctx context.Context, addr, text string) (sendResult, error) {
	var r sendResult
	c := b.rpc.Load()
	if c == nil {
		return r, errNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	err := c.Call(ctx, "terminal.send", map[string]any{"terminal": addr, "text": text}, &r)
	return r, err
}

const keyTimeout = 20 * time.Second

// Keys presses named keys in a terminal through terminal.keys.
func (b *Bridge) Keys(ctx context.Context, addr string, keys []string) error {
	c := b.rpc.Load()
	if c == nil {
		return errNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, keyTimeout)
	defer cancel()
	var r json.RawMessage
	return c.Call(ctx, "terminal.keys", map[string]any{"terminal": addr, "keys": keys}, &r)
}

const putTimeout = 30 * time.Second

type putResult struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// Put writes data beside the terminal through terminal.put, which runs no shell and takes no path.
func (b *Bridge) Put(ctx context.Context, addr, name string, data []byte) (string, error) {
	c := b.rpc.Load()
	if c == nil {
		return "", errNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, putTimeout)
	defer cancel()
	var r putResult
	params := map[string]any{"terminal": addr, "name": name, "data": base64.StdEncoding.EncodeToString(data)}
	if err := c.Call(ctx, "terminal.put", params, &r); err != nil {
		return "", err
	}
	// The schema does not say how bytes counts, so only a short write is refused.
	if r.Bytes < int64(len(data)) {
		return "", fmt.Errorf("herdr-core stored %d of %d bytes", r.Bytes, len(data))
	}
	return r.Path, nil
}

type readResult struct {
	Text string `json:"text"`
}

// Read returns the last lines of a terminal, trailing blank lines removed.
func (b *Bridge) Read(ctx context.Context, addr string) (string, error) {
	c := b.rpc.Load()
	if c == nil {
		return "", errNotConnected
	}
	var rr readResult
	if err := callT(ctx, c, "terminal.read", map[string]any{"terminal": addr, "lines": maxScreenLines}, &rr); err != nil {
		return "", err
	}
	cols := b.store.Cols(addr)
	if cols == 0 {
		var g struct {
			Cols int `json:"cols"`
		}
		if callT(ctx, c, "terminal.get", map[string]any{"terminal": addr}, &g) == nil {
			cols = g.Cols
		}
	}
	return lastLines(unwrap(rr.Text, cols), maxScreenLines), nil
}

// unwrap joins lines the program wrapped at the terminal width, so the tablet can wrap them at its own.
func unwrap(text string, cols int) string {
	if cols < 40 {
		return text
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if n := len(out); n > 0 && isContinuation(out[n-1], l, cols) {
			out[n-1] = strings.TrimRight(out[n-1], " ") + " " + strings.TrimLeft(l, " ")
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func isContinuation(prev, next string, cols int) bool {
	p := strings.TrimRight(prev, " ")
	if utf8.RuneCountInString(p) < cols-24 || strings.ContainsRune(p, '─') {
		return false
	}
	t := strings.TrimLeft(next, " ")
	if t == "" || len(t) == len(next) {
		return false
	}
	for _, b := range []string{"- ", "* ", "• ", "● ", "⎿", "│", "─"} {
		if strings.HasPrefix(t, b) {
			return false
		}
	}
	return true
}

const maxScreenLines = 60

func lastLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
