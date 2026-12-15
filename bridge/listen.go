package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"strings"
)

// peerLocked accepts only connections whose remote IP is allowed; Tailscale authenticates those IPs with WireGuard.
type peerLocked struct {
	net.Listener
	allowed map[string]bool
}

// Only these ranges get their source IP authenticated by WireGuard: Tailscale CGNAT and ULA.
var tailnetPrefixes = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

func isTailnetIP(s string) bool {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, p := range tailnetPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func parsePeers(list string) (map[string]bool, error) {
	allowed := map[string]bool{}
	for _, p := range strings.Split(list, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !isTailnetIP(p) {
			return nil, fmt.Errorf("peer %q is not a Tailscale IP (100.64.0.0/10 or fd7a:115c:a1e0::/48)", p)
		}
		allowed[net.ParseIP(p).String()] = true
	}
	if len(allowed) == 0 {
		return nil, errors.New("no allowed peers")
	}
	return allowed, nil
}

// checkLoopback refuses a -listen address that other machines can reach: the token would cross the LAN in clear text.
func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("%q is not a loopback address; use -listen-tailnet with -allow-peer, or ssh -L", addr)
	}
	return nil
}

func checkTailnet(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !isTailnetIP(host) {
		return fmt.Errorf("%q is not a Tailscale IP (100.64.0.0/10 or fd7a:115c:a1e0::/48)", addr)
	}
	return nil
}

// listenTailnet is the only way to open the tailnet listener, so it is never served without the peer lock.
func listenTailnet(addr string, allowed map[string]bool) (net.Listener, error) {
	if len(allowed) == 0 {
		return nil, errors.New("no allowed peers")
	}
	if err := checkTailnet(addr); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return peerLocked{ln, allowed}, nil
}

func (l peerLocked) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		host, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		if ip := net.ParseIP(host); ip != nil && l.allowed[ip.String()] {
			return c, nil
		}
		log.Printf("refused %s: not an allowed peer", c.RemoteAddr())
		c.Close()
	}
}
