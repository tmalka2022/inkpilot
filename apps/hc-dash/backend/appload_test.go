package main

import (
	"bytes"
	"io"
	"testing"
)

// fakeRecords mimics SOCK_SEQPACKET: each write is one record, each read dequeues one record.
type fakeRecords struct {
	in  [][]byte
	out [][]byte
}

func (f *fakeRecords) ReadRecord(buf []byte) (int, error) {
	if len(f.in) == 0 {
		return 0, nil
	}
	rec := f.in[0]
	f.in = f.in[1:]
	return copy(buf, rec), nil
}

func (f *fakeRecords) WriteRecord(rec []byte) error {
	f.out = append(f.out, append([]byte(nil), rec...))
	return nil
}

func (f *fakeRecords) Close() error { return nil }

func TestHeaderLayout(t *testing.T) {
	got := encodeHeader(-1, 5)
	want := []byte{0xff, 0xff, 0xff, 0xff, 5, 0, 0, 0}
	if !bytes.Equal(got, want) {
		t.Fatalf("header = %v, want %v", got, want)
	}
	typ, n, err := decodeHeader(got)
	if err != nil || typ != -1 || n != 5 {
		t.Fatalf("decode = %d %d %v", typ, n, err)
	}
	if _, _, err := decodeHeader(got[:7]); err == nil {
		t.Fatal("short header accepted")
	}
}

func TestWriteSeparateRecords(t *testing.T) {
	f := &fakeRecords{}
	c := newApploadConn(f)
	if err := c.Write(1, `{"t":"x"}`); err != nil {
		t.Fatal(err)
	}
	if err := c.Write(1, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.out) != 3 {
		t.Fatalf("records = %d, want 3 (header, body, header with no body)", len(f.out))
	}
	if !bytes.Equal(f.out[0], encodeHeader(1, 9)) || string(f.out[1]) != `{"t":"x"}` || !bytes.Equal(f.out[2], encodeHeader(1, 0)) {
		t.Fatalf("records = %q", f.out)
	}
}

func TestReadMessages(t *testing.T) {
	f := &fakeRecords{in: [][]byte{
		encodeHeader(-2, 1), []byte("1"),
		encodeHeader(1, 0), {},
		encodeHeader(1, 13), []byte(`{"t":"close"}`),
		encodeHeader(-1, 5), []byte("close"),
	}}
	c := newApploadConn(f)
	want := []message{{-2, "1"}, {1, ""}, {1, `{"t":"close"}`}, {-1, "close"}}
	for i, w := range want {
		m, err := c.Read()
		if err != nil || m != w {
			t.Fatalf("msg %d = %+v %v, want %+v", i, m, err, w)
		}
	}
	if _, err := c.Read(); err != io.EOF {
		t.Fatalf("after close err = %v, want EOF", err)
	}
}

func TestReadRejectsBadLength(t *testing.T) {
	f := &fakeRecords{in: [][]byte{encodeHeader(1, maxMessageLength+1)}}
	if _, err := newApploadConn(f).Read(); err == nil {
		t.Fatal("oversize length accepted")
	}
	f = &fakeRecords{in: [][]byte{encodeHeader(1, 4), []byte("ab")}}
	if _, err := newApploadConn(f).Read(); err == nil {
		t.Fatal("short body accepted")
	}
}

func TestWriteOversizeSendsNothing(t *testing.T) {
	f := &fakeRecords{}
	c := newApploadConn(f)
	c.maxBody = 4
	if err := c.Write(1, "12345"); err == nil {
		t.Fatal("oversize body accepted")
	}
	if len(f.out) != 0 {
		t.Fatalf("records written: %q", f.out)
	}
}

func TestReadRecoversLostBody(t *testing.T) {
	f := &fakeRecords{in: [][]byte{
		encodeHeader(1, 200000),
		encodeHeader(1, 13), []byte(`{"t":"close"}`),
	}}
	c := newApploadConn(f)
	if _, err := c.Read(); err == nil {
		t.Fatal("lost body accepted without a Dropped hook")
	}
	f.in = [][]byte{encodeHeader(1, 200000), encodeHeader(1, 13), []byte(`{"t":"close"}`)}
	var lost int
	c.Dropped = func(_ int32, n int) { lost = n }
	m, err := c.Read()
	if err != nil || m != (message{1, `{"t":"close"}`}) || lost != 200000 {
		t.Fatalf("msg = %+v %v, lost = %d", m, err, lost)
	}
}
