package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const bridgeConfPath = "/home/root/.config/hc-dash/bridge.conf"

// dialConf says where the bridge is; socks is empty for a direct dial (the USB ssh -R tunnel).
type dialConf struct {
	addr    string
	socks   string
	inbound bool // shields=off in bridge.conf lets tailnet peers connect in (e.g. for SSH)
}

func loadDialConf(path string) dialConf {
	c := dialConf{addr: bridgeAddr}
	f, err := os.Open(path)
	if err != nil {
		return c
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		switch strings.TrimSpace(k) {
		case "addr":
			c.addr = strings.TrimSpace(v)
		case "socks":
			c.socks = strings.TrimSpace(v)
		case "shields":
			c.inbound = strings.TrimSpace(v) == "off"
		}
	}
	return c
}

func (c dialConf) dial(timeout time.Duration) (net.Conn, error) {
	if c.socks == "" {
		return net.DialTimeout("tcp", c.addr, timeout)
	}
	conn, err := net.DialTimeout("tcp", c.socks, timeout)
	if err != nil {
		return nil, fmt.Errorf("socks %s: %w", c.socks, err)
	}
	conn.SetDeadline(time.Now().Add(timeout))
	if err := socks5Connect(conn, c.addr); err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}

// socks5Connect does a no-auth SOCKS5 CONNECT (RFC 1928), as tailscaled's userspace proxy offers.
func socks5Connect(rw io.ReadWriter, addr string) error {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("bad port in %q", addr)
	}
	if _, err := rw.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	var hello [2]byte
	if _, err := io.ReadFull(rw, hello[:]); err != nil {
		return err
	}
	if hello[0] != 5 || hello[1] != 0 {
		return errors.New("socks: no-auth method refused")
	}
	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		req = append(append(req, 1), ip.To4()...)
	} else if ip != nil {
		req = append(append(req, 4), ip.To16()...)
	} else {
		if len(host) > 255 {
			return errors.New("socks: host name too long")
		}
		req = append(append(req, 3, byte(len(host))), host...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	if _, err := rw.Write(req); err != nil {
		return err
	}
	var head [4]byte
	if _, err := io.ReadFull(rw, head[:]); err != nil {
		return err
	}
	if head[1] != 0 {
		return fmt.Errorf("socks: connect failed (code %d)", head[1])
	}
	var skip int
	switch head[3] {
	case 1:
		skip = 4
	case 4:
		skip = 16
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(rw, n[:]); err != nil {
			return err
		}
		skip = int(n[0])
	default:
		return errors.New("socks: bad address type in reply")
	}
	_, err = io.ReadFull(rw, make([]byte, skip+2))
	return err
}

// loopback reports whether addr is on this device, where no other host can read the token.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// dialBridge prefers the USB ssh -R tunnel, then the tailnet route from bridge.conf.
func dialBridge() (net.Conn, string, error) {
	return dialVia(dialConf{addr: bridgeAddr}, loadDialConf(bridgeConfPath))
}

var skipUSBUntil atomic.Int64

func dialVia(usb, dc dialConf) (net.Conn, string, error) {
	uerr := errors.New("skipped after a USB link that did not answer")
	if time.Now().UnixNano() >= skipUSBUntil.Load() {
		var conn net.Conn
		if conn, uerr = usb.dial(1500 * time.Millisecond); uerr == nil {
			return conn, "usb", nil
		}
	}
	if dc.socks == "" && dc.addr == usb.addr {
		logf("dial %s: %v", usb.addr, uerr)
		return nil, "", sayErr("bridge unreachable (is the USB tunnel up?)")
	}
	// A direct dial to another host would send the token in clear text, outside the tailnet.
	if dc.socks == "" && !loopback(dc.addr) {
		logf("dial usb: %v; bridge.conf has addr %s and no socks", uerr, dc.addr)
		return nil, "", sayErr("bridge.conf: addr needs socks")
	}
	// A proxy on another host would get the token in clear text too.
	if dc.socks != "" && !loopback(dc.socks) {
		logf("dial usb: %v; bridge.conf has socks %s, which is not on the tablet", uerr, dc.socks)
		return nil, "", sayErr("bridge.conf: socks must be a local address")
	}
	conn, terr := dc.dial(8 * time.Second)
	if terr != nil {
		logf("dial usb: %v; dial %s (socks %q): %v", uerr, dc.addr, dc.socks, terr)
		if dc.socks == "" {
			return nil, "", sayErr("bridge unreachable (is the USB tunnel up?)")
		}
		return nil, "", sayErr("bridge unreachable over USB and Tailscale")
	}
	if dc.socks == "" {
		return conn, "usb", nil
	}
	return conn, "tailscale", nil
}
