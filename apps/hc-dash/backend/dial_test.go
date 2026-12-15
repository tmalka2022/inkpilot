package main

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadDialConf(t *testing.T) {
	if c := loadDialConf("/nonexistent"); c.addr != bridgeAddr || c.socks != "" {
		t.Fatalf("default = %+v", c)
	}
	p := filepath.Join(t.TempDir(), "bridge.conf")
	os.WriteFile(p, []byte("# tailnet\naddr = 100.64.0.5:8765\nsocks=127.0.0.1:1055\n"), 0o600)
	if c := loadDialConf(p); c.addr != "100.64.0.5:8765" || c.socks != "127.0.0.1:1055" {
		t.Fatalf("parsed = %+v", c)
	}
}

// fakeSocks accepts one CONNECT, checks the request, then echoes.
func fakeSocks(t *testing.T, wantReq []byte) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 3)
		io.ReadFull(c, buf)
		c.Write([]byte{5, 0})
		req := make([]byte, len(wantReq))
		io.ReadFull(c, req)
		if string(req) != string(wantReq) {
			c.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
			return
		}
		c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0x22, 0x3d})
		io.Copy(c, c)
	}()
	return ln.Addr().String()
}

func TestSocksDialIPv4(t *testing.T) {
	want := []byte{5, 1, 0, 1, 100, 64, 0, 5, 0x22, 0x3d}
	c := dialConf{addr: "100.64.0.5:8765", socks: fakeSocks(t, want)}
	conn, err := c.dial(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("ping\n"))
	got := make([]byte, 5)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping\n" {
		t.Fatalf("echo = %q, %v", got, err)
	}
}

func TestSocksDialHostname(t *testing.T) {
	host := "mac.tail1234.ts.net"
	want := append(append([]byte{5, 1, 0, 3, byte(len(host))}, host...), 0x22, 0x3d)
	c := dialConf{addr: host + ":8765", socks: fakeSocks(t, want)}
	conn, err := c.dial(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestSocksConnectRefused(t *testing.T) {
	c := dialConf{addr: "100.64.0.5:8765", socks: fakeSocks(t, []byte{9, 9, 9, 9, 9, 9, 9, 9, 9, 9})}
	if _, err := c.dial(2 * time.Second); err == nil {
		t.Fatal("expected an error for a refused CONNECT")
	}
}

func closedPort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func TestDialRefusesDirectAddrWithoutSocks(t *testing.T) {
	usb := dialConf{addr: closedPort(t)}
	// 192.0.2.1 is TEST-NET-1; a dial to it would hang until the timeout.
	start := time.Now()
	_, _, err := dialVia(usb, dialConf{addr: "192.0.2.1:8765"})
	if err == nil || linkErrText(err) != "bridge.conf: addr needs socks" {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("the backend dialed the address")
	}
	if _, _, err := dialVia(usb, dialConf{addr: "mac.tail1234.ts.net:8765"}); err == nil || linkErrText(err) != "bridge.conf: addr needs socks" {
		t.Fatalf("host name: err = %v", err)
	}
}

func TestDialRefusesSocksOnAnotherHost(t *testing.T) {
	usb := dialConf{addr: closedPort(t)}
	start := time.Now()
	_, _, err := dialVia(usb, dialConf{addr: "100.64.0.5:8765", socks: "192.0.2.1:1055"})
	if err == nil || linkErrText(err) != "bridge.conf: socks must be a local address" {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("the backend dialed the proxy")
	}
}

func TestDialVia(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	local := ln.Addr().String()

	conn, via, err := dialVia(dialConf{addr: local}, dialConf{addr: "192.0.2.1:8765"})
	if err != nil || via != "usb" {
		t.Fatalf("usb: via = %q, err = %v", via, err)
	}
	conn.Close()

	// A direct loopback address is a local tunnel, not the tailnet.
	usb := dialConf{addr: closedPort(t)}
	conn, via, err = dialVia(usb, dialConf{addr: local})
	if err != nil || via != "usb" {
		t.Fatalf("loopback: via = %q, err = %v", via, err)
	}
	conn.Close()

	want := []byte{5, 1, 0, 1, 100, 64, 0, 5, 0x22, 0x3d}
	conn, via, err = dialVia(usb, dialConf{addr: "100.64.0.5:8765", socks: fakeSocks(t, want)})
	if err != nil || via != "tailscale" {
		t.Fatalf("socks: via = %q, err = %v", via, err)
	}
	conn.Close()

	if _, _, err := dialVia(usb, usb); err == nil || linkErrText(err) != "bridge unreachable (is the USB tunnel up?)" {
		t.Fatalf("no conf: err = %v", err)
	}
	if _, _, err := dialVia(usb, dialConf{addr: "100.64.0.5:8765", socks: closedPort(t)}); err == nil || linkErrText(err) != "bridge unreachable over USB and Tailscale" {
		t.Fatalf("socks down: err = %v", err)
	}
}

func TestLoopback(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8765": true, "127.0.0.2:1": true, "[::1]:8765": true, "localhost:8765": true,
		"100.64.0.5:8765": false, "192.168.1.5:8765": false, "mac.ts.net:8765": false, "nonsense": false, "": false,
	} {
		if got := loopback(addr); got != want {
			t.Errorf("loopback(%q) = %v", addr, got)
		}
	}
}
