package main

import (
	"errors"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type harness struct {
	ui, bridge []string
	online     bool
}

func newHarness() (*harness, *relay) {
	h := &harness{}
	r := newRelay(
		func(s string) { h.ui = append(h.ui, s) },
		func(s string) bool {
			if !h.online {
				return false
			}
			h.bridge = append(h.bridge, s)
			return true
		})
	return h, r
}

func (h *harness) take() (ui, bridge []string) {
	ui, bridge = h.ui, h.bridge
	h.ui, h.bridge = nil, nil
	return
}

func expect(t *testing.T, name string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %q, want %q", name, got, want)
	}
}

func TestRelayFlow(t *testing.T) {
	h, r := newHarness()

	r.Offline("bridge unreachable")
	ui, _ := h.take()
	expect(t, "ui", ui, []string{`{"msg":"bridge unreachable","state":"offline","t":"link","via":""}`})

	// Page opened while offline: remembered, not sent.
	r.FromUI(`{"t":"open","addr":"w1/t1"}`)
	_, br := h.take()
	expect(t, "bridge", br, nil)

	h.online = true
	r.Connecting("authenticating")
	r.FromBridge(`{"t":"hello_ok","proto":1,"core":"x"}`)
	ui, br = h.take()
	expect(t, "ui", ui, []string{
		`{"msg":"authenticating","state":"connecting","t":"link","via":""}`,
		`{"msg":"","state":"online","t":"link","via":""}`,
		`{"t":"hello_ok","proto":1,"core":"x"}`,
	})
	expect(t, "bridge", br, []string{`{"addr":"w1/t1","t":"open"}`})

	sess := `{"t":"sessions","items":[],"seq":3}`
	r.FromBridge(sess)
	r.FromBridge(`{"t":"pong"}`)
	r.FromBridge(`not json`)
	ui, _ = h.take()
	expect(t, "ui", ui, []string{sess})

	// Same link state twice emits once.
	r.Offline("x")
	r.Offline("x")
	ui, _ = h.take()
	if len(ui) != 1 {
		t.Fatalf("duplicate link messages: %q", ui)
	}

	// A new frontend gets the current link state and the last sessions.
	r.NewFrontend()
	ui, _ = h.take()
	expect(t, "ui", ui, []string{`{"msg":"x","state":"offline","t":"link","via":""}`, sess})

	r.FromUI(`{"t":"close"}`)
	_, br = h.take()
	expect(t, "bridge", br, []string{`{"t":"close"}`})

	// After close, a reconnect does not re-open.
	r.FromBridge(`{"t":"hello_ok","proto":1}`)
	_, br = h.take()
	expect(t, "bridge", br, nil)
}

func TestNoFrontendsClosesPage(t *testing.T) {
	h, r := newHarness()
	h.online = true
	r.NoFrontends()
	_, br := h.take()
	expect(t, "bridge", br, nil)

	r.FromUI(`{"t":"open","addr":"a"}`)
	r.NoFrontends()
	_, br = h.take()
	expect(t, "bridge", br, []string{`{"addr":"a","t":"open"}`, `{"t":"close"}`})
	if r.openAddr != "" {
		t.Fatal("openAddr kept")
	}
}

func TestBadUIMessages(t *testing.T) {
	h, r := newHarness()
	h.online = true
	r.FromUI(`garbage`)
	r.FromUI(`{"t":"open"}`)
	r.FromUI(`{"addr":"a"}`)
	_, br := h.take()
	expect(t, "bridge", br, nil)
}

func TestFromUIPassesUnknownTypes(t *testing.T) {
	var sent, ui []string
	r := newRelay(func(s string) { ui = append(ui, s) }, func(s string) bool { sent = append(sent, s); return true })
	body := `{"t":"ink","addr":"t1","id":"a","w":10,"h":10,"strokes":[[1,2,3,4]]}`
	r.FromUI(body)
	if len(sent) != 1 || sent[0] != body {
		t.Fatalf("ink not passed through: %v", sent)
	}
	r2 := newRelay(func(s string) { ui = append(ui, s) }, func(string) bool { return false })
	r2.FromUI(`{"t":"send","addr":"t1","id":"a","text":"x"}`)
	if len(ui) == 0 || !strings.Contains(ui[len(ui)-1], "not connected") {
		t.Fatalf("expected an error to the UI, got %v", ui)
	}
}

func TestOfflineErrorIsTagged(t *testing.T) {
	h, r := newHarness()
	r.FromUI(`{"t":"ink","addr":"t1","id":"7-1","strokes":[[1,2]]}`)
	ui, _ := h.take()
	expect(t, "ui", ui, []string{`{"addr":"t1","id":"7-1","msg":"not connected to the bridge","t":"error"}`})
}

func TestSyncClosesTheOldPageAndReplays(t *testing.T) {
	h, r := newHarness()
	h.online = true
	extra := 0
	r.onSync = func() { extra++ }
	sess := `{"t":"sessions","items":[],"seq":1}`
	r.FromBridge(sess)
	r.FromUI(`{"t":"open","addr":"a"}`)
	h.take()

	// A hot-reloaded Dash starts with no open page.
	r.FromUI(`{"t":"sync"}`)
	ui, br := h.take()
	expect(t, "bridge", br, []string{`{"t":"close"}`})
	expect(t, "ui", ui, []string{`{"msg":"","state":"connecting","t":"link","via":""}`, sess})
	if r.openAddr != "" || extra != 1 {
		t.Fatalf("openAddr = %q, onSync calls = %d", r.openAddr, extra)
	}
}

func TestNoFrontendGetsNoWrites(t *testing.T) {
	h, r := newHarness()
	h.online = true
	r.NoFrontends()
	sess := `{"t":"sessions","items":[],"seq":9}`
	r.FromBridge(`{"t":"hello_ok","proto":1}`)
	r.FromBridge(sess)
	r.FromBridge(`{"t":"screen","addr":"a","text":"x"}`)
	r.Offline("x")
	r.UI(`{"t":"reload"}`)
	ui, _ := h.take()
	expect(t, "ui", ui, nil)

	// The link state and the sessions were kept for the next UI.
	r.FromUI(`{"t":"sync"}`)
	ui, _ = h.take()
	expect(t, "ui", ui, []string{`{"msg":"x","state":"offline","t":"link","via":""}`, sess})
	if !r.frontend {
		t.Fatal("frontend not set by sync")
	}
}

func TestMessageWithoutSyncAttachesTheFrontend(t *testing.T) {
	h, r := newHarness()
	h.online = true
	r.NoFrontends()
	r.FromUI(`{"t":"close"}`)
	if r.frontend {
		t.Fatal("a late close attached a frontend")
	}
	r.FromUI(`{"t":"open","addr":"a"}`)
	ui, br := h.take()
	expect(t, "ui", ui, []string{`{"msg":"","state":"connecting","t":"link","via":""}`})
	expect(t, "bridge", br, []string{`{"t":"close"}`, `{"addr":"a","t":"open"}`})
	if !r.frontend || r.openAddr != "a" {
		t.Fatalf("frontend = %v, openAddr = %q", r.frontend, r.openAddr)
	}
}

func TestLocalTypesStayOnTheTablet(t *testing.T) {
	h, r := newHarness()
	h.online = true
	var local []string
	r.onLocal = func(typ string) bool {
		if typ != "ts_up" {
			return false
		}
		local = append(local, typ)
		return true
	}
	r.FromUI(`{"t":"ts_up"}`)
	r.FromUI(`{"t":"key","addr":"a","key":"enter"}`)
	_, br := h.take()
	expect(t, "bridge", br, []string{`{"t":"key","addr":"a","key":"enter"}`})
	expect(t, "local", local, []string{"ts_up"})
}

func TestHelloTimeoutSkipsUSB(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(helloTimeout + 2*time.Second)
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan bridgeEvent, 8)
	start := time.Now()
	authed, err := runSession(c, "usb", "secret", ch)
	if authed || !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) > helloTimeout+time.Second {
		t.Fatalf("authed=%v err=%v after %s", authed, err, time.Since(start))
	}
}
