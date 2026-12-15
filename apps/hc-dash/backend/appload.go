package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"sync"
)

// AppLoad system message types (src/protocol.h at v0.5.3).
const (
	msgTerminate       = -1
	msgNewCoordinator  = -2
	msgLostCoordinator = -3
	msgJSON            = 1
	maxMessageLength   = 10485760
	headerSize         = 8
)

// recordConn moves whole SOCK_SEQPACKET records; a zero-length record is valid data, not EOF.
type recordConn interface {
	ReadRecord(buf []byte) (int, error)
	WriteRecord(rec []byte) error
	Close() error
}

type message struct {
	Type int32
	Body string
}

// encodeHeader builds struct PacketHeader {int type; int messageLength;} in host order (armv7 is little-endian).
func encodeHeader(typ int32, n int) []byte {
	h := make([]byte, headerSize)
	binary.LittleEndian.PutUint32(h[0:], uint32(typ))
	binary.LittleEndian.PutUint32(h[4:], uint32(n))
	return h
}

func decodeHeader(h []byte) (typ int32, n int32, err error) {
	if len(h) != headerSize {
		return 0, 0, fmt.Errorf("bad header record: %d bytes", len(h))
	}
	return int32(binary.LittleEndian.Uint32(h[0:])), int32(binary.LittleEndian.Uint32(h[4:])), nil
}

type apploadConn struct {
	rc      recordConn
	wmu     sync.Mutex
	buf     []byte
	maxBody int
	Dropped func(typ int32, length int) // called when a body was lost; nil makes that an error
}

func newApploadConn(rc recordConn) *apploadConn {
	return &apploadConn{rc: rc, buf: make([]byte, maxMessageLength), maxBody: maxMessageLength}
}

// Read returns io.EOF when the peer closed the socket.
func (c *apploadConn) Read() (message, error) {
	var hdr [headerSize]byte
	n, err := c.rc.ReadRecord(hdr[:])
	if err != nil {
		return message{}, err
	}
	if n == 0 {
		return message{}, io.EOF
	}
	for {
		typ, length, err := decodeHeader(hdr[:n])
		if err != nil {
			return message{}, err
		}
		if length < 0 || length > maxMessageLength {
			return message{}, fmt.Errorf("bad message length %d", length)
		}
		// AppLoad always sends the body as its own record, even when it is empty.
		n, err = c.rc.ReadRecord(c.buf[:length])
		if err != nil {
			return message{}, err
		}
		if n == int(length) {
			return message{Type: typ, Body: string(c.buf[:n])}, nil
		}
		// AppLoad sends the header and body with two send() calls, and EMSGSIZE can drop the body alone.
		if n != headerSize || c.Dropped == nil {
			return message{}, fmt.Errorf("body record %d bytes, header says %d", n, length)
		}
		c.Dropped(typ, int(length))
		copy(hdr[:], c.buf[:n])
	}
}

// Write sends the header record, then the body record only if it is not empty (AppLoad reads no body for length 0).
func (c *apploadConn) Write(typ int32, body string) error {
	// Reject before the header: a header without its body desyncs AppLoad's reader for good.
	if len(body) > c.maxBody {
		return fmt.Errorf("message too long: %d > %d", len(body), c.maxBody)
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := c.rc.WriteRecord(encodeHeader(typ, len(body))); err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	return c.rc.WriteRecord([]byte(body))
}
