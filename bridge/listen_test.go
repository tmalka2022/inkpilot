package main

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestPeerLock(t *testing.T) {
	accepts := func(allowed map[string]bool) bool {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		locked := peerLocked{ln, allowed}
		defer locked.Close()
		got := make(chan net.Conn, 1)
		go func() {
			if c, err := locked.Accept(); err == nil {
				got <- c
			}
		}()
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		select {
		case a := <-got:
			a.Close()
			return true
		case <-time.After(300 * time.Millisecond):
			return false
		}
	}
	// The test dials from 127.0.0.1.
	if accepts(map[string]bool{"100.64.0.9": true}) {
		t.Fatal("the locked listener accepted a peer that is not allowed")
	}
	if accepts(nil) {
		t.Fatal("a lock with no peers accepted a connection")
	}
	if !accepts(map[string]bool{"100.64.0.9": true, "127.0.0.1": true}) {
		t.Fatal("the locked listener refused an allowed peer")
	}
}

func TestParsePeers(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"100.64.0.9", []string{"100.64.0.9"}},
		{" 100.101.2.3 , fd7a:115c:a1e0::1,", []string{"100.101.2.3", "fd7a:115c:a1e0::1"}},
		{"100.127.255.255", []string{"100.127.255.255"}},
		{"", nil},
		{" , ", nil},
		{"bogus", nil},
		{"192.168.1.5", nil},
		{"10.0.0.1", nil},
		{"127.0.0.1", nil},
		{"100.128.0.1", nil},
		{"100.63.255.255", nil},
		{"fd7a:115c:a1e1::1", nil},
		{"100.64.0.9,192.168.1.5", nil},
		{"100.64.0.0/10", nil},
	} {
		got, err := parsePeers(c.in)
		if (err == nil) != (c.want != nil) || len(got) != len(c.want) {
			t.Errorf("parsePeers(%q) = %v, %v; want %v", c.in, got, err, c.want)
			continue
		}
		for _, ip := range c.want {
			if !got[ip] {
				t.Errorf("parsePeers(%q) = %v; want %s in it", c.in, got, ip)
			}
		}
	}
}

func TestListenAddrChecks(t *testing.T) {
	for _, c := range []struct {
		addr              string
		loopback, tailnet bool
	}{
		{"127.0.0.1:8765", true, false},
		{"[::1]:8765", true, false},
		{"localhost:8765", true, false},
		{"0.0.0.0:8765", false, false},
		{":8765", false, false},
		{"[::]:8765", false, false},
		{"192.168.1.2:8765", false, false},
		{"127.0.0.1", false, false},
		{"100.64.0.50:8765", false, true},
		{"[fd7a:115c:a1e0::1]:8765", false, true},
		{"100.64.0.50", false, false},
		{"mac.tailnet.ts.net:8765", false, false},
	} {
		if got := checkLoopback(c.addr) == nil; got != c.loopback {
			t.Errorf("checkLoopback(%q) ok=%v, want %v", c.addr, got, c.loopback)
		}
		if got := checkTailnet(c.addr) == nil; got != c.tailnet {
			t.Errorf("checkTailnet(%q) ok=%v, want %v", c.addr, got, c.tailnet)
		}
	}
	// The tailnet listener must not open on a LAN address or with no peer lock.
	peers := map[string]bool{"100.64.0.9": true}
	for _, addr := range []string{"127.0.0.1:0", "0.0.0.0:0", "192.168.1.2:0"} {
		if ln, err := listenTailnet(addr, peers); err == nil {
			ln.Close()
			t.Errorf("listenTailnet(%q) opened a listener", addr)
		}
	}
	if ln, err := listenTailnet("100.64.0.1:0", nil); err == nil {
		ln.Close()
		t.Error("listenTailnet opened a listener with no allowed peers")
	}
}

func TestServeRetry(t *testing.T) {
	oldMin, oldMax := listenRetryMin, listenRetryMax
	listenRetryMin, listenRetryMax = 10*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { listenRetryMin, listenRetryMax = oldMin, oldMax })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f := &fakeHC{}
	f.set(fakeTerms, "")
	store := NewStore()
	b := NewBridge(f.dial, store)
	go b.Run(ctx)
	srv := NewServer("secret", b, 50*time.Millisecond)
	srv.Start(ctx)

	// The first two tries fail, as when Tailscale is not up yet.
	var tries atomic.Int32
	lns := make(chan net.Listener, 4)
	go srv.serveRetry(ctx, "test", func() (net.Listener, error) {
		if tries.Add(1) <= 2 {
			return nil, errors.New("cannot assign requested address")
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			lns <- ln
		}
		return ln, err
	})
	next := func() net.Listener {
		t.Helper()
		select {
		case ln := <-lns:
			return ln
		case <-time.After(3 * time.Second):
			t.Fatal("no listener")
			return nil
		}
	}
	first := next()
	helloClient(t, first.Addr().String())
	// A listener that fails is replaced by a new one.
	first.Close()
	helloClient(t, next().Addr().String())
}
