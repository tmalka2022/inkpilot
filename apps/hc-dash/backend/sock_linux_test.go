package main

import (
	"syscall"
	"testing"
)

// Real SOCK_SEQPACKET pair: AppLoad sends an empty body as its own zero-length record.
func TestSeqpacketZeroLengthBody(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	server, client := &seqpacket{fds[0]}, &seqpacket{fds[1]}
	defer server.Close()
	server.WriteRecord(encodeHeader(1, 0))
	syscall.Write(fds[0], nil)
	server.WriteRecord(encodeHeader(-2, 1))
	server.WriteRecord([]byte("1"))
	c := newApploadConn(client)
	for _, w := range []message{{1, ""}, {-2, "1"}} {
		m, err := c.Read()
		if err != nil || m != w {
			t.Fatalf("got %+v %v, want %+v", m, err, w)
		}
	}
	if err := c.Write(1, "hi"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	if n, _ := server.ReadRecord(buf); n != 8 {
		t.Fatalf("header record %d bytes", n)
	}
	if n, _ := server.ReadRecord(buf); string(buf[:n]) != "hi" {
		t.Fatalf("body %q", buf[:n])
	}
	client.Close()
	if n, err := server.ReadRecord(buf); n != 0 || err != nil {
		t.Fatalf("eof read = %d %v", n, err)
	}
}

func TestSeqpacketMaxRecord(t *testing.T) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, b := &seqpacket{fds[0]}, &seqpacket{fds[1]}
	defer a.Close()
	defer b.Close()
	n := a.maxRecord()
	go func() {
		buf := make([]byte, n)
		b.ReadRecord(buf)
	}()
	if err := a.WriteRecord(make([]byte, n)); err != nil {
		t.Fatalf("record of maxRecord %d bytes: %v", n, err)
	}
}
