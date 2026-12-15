package main

import (
	"context"
	"time"
)

// Source gives the server its sessions and screens, and takes send and key: herdr-core (Bridge) or Demo.
type Source interface {
	CoreName() string
	CoreState() (up bool, msg string)
	CoreChanged() <-chan struct{}
	Sessions() []Session
	SessionsChanged() <-chan struct{}
	Read(ctx context.Context, addr string) (string, error)
	Send(ctx context.Context, addr, text string) (sendResult, error)
	Keys(ctx context.Context, addr string, keys []string) error
	// Put writes a file beside the terminal on its machine and returns where it landed; it types nothing.
	Put(ctx context.Context, addr, name string, data []byte) (string, error)
}

var (
	_ Source = (*Bridge)(nil)
	_ Source = (*Demo)(nil)
)

// newSource starts the demo, or the herdr-core bridge that uses dial; the demo never calls dial.
func newSource(ctx context.Context, demo bool, dial func() (*rpcConn, error)) Source {
	if demo {
		d := NewDemo(time.Now)
		go d.Run(ctx)
		return d
	}
	b := NewBridge(dial, NewStore())
	go b.Run(ctx)
	return b
}
