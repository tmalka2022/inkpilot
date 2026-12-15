package main

import (
	"syscall"
	"time"
)

// Raw fd: net.UnixConn reports zero-length SEQPACKET records as io.EOF.
type seqpacket struct{ fd int }

func dialSeqpacket(path string) (*seqpacket, error) {
	var err error
	// AppLoad starts its listener thread just before our process, so allow a short race.
	for i := 0; i < 20; i++ {
		var fd int
		fd, err = syscall.Socket(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
		if err != nil {
			return nil, err
		}
		if err = syscall.Connect(fd, &syscall.SockaddrUnix{Name: path}); err == nil {
			return &seqpacket{fd: fd}, nil
		}
		syscall.Close(fd)
		time.Sleep(100 * time.Millisecond)
	}
	return nil, err
}

func (s *seqpacket) ReadRecord(buf []byte) (int, error) {
	for {
		// recv, not read: Linux read() with a zero-length buffer returns 0 without dequeuing the record.
		n, _, err := syscall.Recvfrom(s.fd, buf, 0)
		if err == syscall.EINTR {
			continue
		}
		return n, err
	}
}

func (s *seqpacket) WriteRecord(rec []byte) error {
	for {
		_, err := syscall.Write(s.fd, rec)
		if err == syscall.EINTR {
			continue
		}
		return err
	}
}

// soSndbufForce is Linux SO_SNDBUFFORCE; as root it lifts the wmem_max cap.
const soSndbufForce = 32

// maxRecord raises the send buffer and returns the largest record the kernel accepts (sk_sndbuf - 32).
func (s *seqpacket) maxRecord() int {
	syscall.SetsockoptInt(s.fd, syscall.SOL_SOCKET, soSndbufForce, 4<<20)
	n, err := syscall.GetsockoptInt(s.fd, syscall.SOL_SOCKET, syscall.SO_SNDBUF)
	if err != nil || n <= 32 {
		return 64 << 10
	}
	return min(n-32, maxMessageLength)
}

func (s *seqpacket) Close() error { return syscall.Close(s.fd) }
